// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command scope checks units of work outside net/http. It runs a message
// loop shaped like a WebSocket reader or a queue consumer, then a net/rpc
// server. Build as application code so the compiler can select region
// sites, with GOEXPERIMENT=hybridgc or processheap on linux/amd64.
package main

import (
	"fmt"
	"net"
	"net/rpc"
	"runtime"
	"scope"
	"strconv"
	"sync"
	_ "unsafe" // for go:linkname
)

//go:linkname scopeUsed runtime.scopeUsed
func scopeUsed() int

const units = 10000

// scratch takes a private buffer of a size known only at run time and a
// private string snapshot of it, checks that both start clean, and checks
// at exit that neither was released or aliased early. It reports how
// many bytes the current unit of work had lent while both were alive.
//
//go:noinline
func scratch(n int, tag byte) (lent int) {
	b := make([]byte, n)
	if b[0] != 0 || b[n-1] != 0 {
		panic("stale loan")
	}
	b[0], b[n-1] = tag, 23
	s := string(b)
	b[0]++
	defer func() {
		if b[0] != tag+1 || s[0] != tag || s[n-1] != 23 {
			panic("early release or alias")
		}
	}()
	runtime.Gosched()
	return scopeUsed()
}

// kept holds results that leave their unit of work. They must survive
// every later unit of work and every collection.
var kept []string

// message handles one message the way a reader loop would.
func message(i int) {
	n := 1000 + i%3000
	if lent := scratch(n, byte(i)); lent < n {
		panic("message " + strconv.Itoa(i) + " did not borrow from the arena")
	}
	if i%1000 == 0 {
		kept = append(kept, "message-"+strconv.Itoa(i))
	}
}

type Worker struct{}

// Do is an RPC method. net/rpc runs each call as one unit of work.
func (Worker) Do(i int, reply *string) error {
	n := 1000 + i%3000
	if lent := scratch(n, byte(i)); lent < n {
		return fmt.Errorf("call %d did not borrow from the arena", i)
	}
	*reply = "call-" + strconv.Itoa(i)
	return nil
}

func main() {
	// A loop that reads one message at a time.
	for i := range units {
		scope.Run(func() { message(i) })
	}
	if scope.Active() || scopeUsed() != 0 {
		panic("the message loop left a unit of work open")
	}

	// Nesting joins the outer unit of work. A panic ends it cleanly.
	scope.Run(func() {
		scope.Run(func() { message(1) })
		if !scope.Active() {
			panic("an inner Run ended the outer unit of work")
		}
	})
	func() {
		defer func() { recover() }()
		scope.Run(func() {
			scratch(2000, 'p')
			panic("boom")
		})
	}()
	if scope.Active() || scopeUsed() != 0 {
		panic("a panic left a unit of work open")
	}

	// Goroutines started inside a unit of work run on their own.
	var inherited bool
	scope.Run(func() {
		var wg sync.WaitGroup
		wg.Go(func() { inherited = scope.Active() })
		wg.Wait()
	})
	if inherited {
		panic("a goroutine inherited the unit of work")
	}

	// An RPC server, one unit of work per call.
	server := rpc.NewServer()
	if err := server.Register(Worker{}); err != nil {
		panic(err)
	}
	cli, srv := net.Pipe()
	go server.ServeConn(srv)
	client := rpc.NewClient(cli)
	var group sync.WaitGroup
	replies := make([]string, units)
	for worker := range 8 {
		group.Go(func() {
			for i := worker; i < units; i += 8 {
				if err := client.Call("Worker.Do", i, &replies[i]); err != nil {
					panic(err)
				}
			}
		})
	}
	group.Wait()
	client.Close()
	for i, r := range replies {
		if r != "call-"+strconv.Itoa(i) {
			panic("bad reply " + strconv.Itoa(i))
		}
	}

	runtime.GC()
	for i, s := range kept {
		if s != "message-"+strconv.Itoa(i*1000) {
			panic("escaped storage recycled")
		}
	}
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	fmt.Printf("scope=ok messages=%d calls=%d gc=%d\n", units, units, m.NumGC)
}
