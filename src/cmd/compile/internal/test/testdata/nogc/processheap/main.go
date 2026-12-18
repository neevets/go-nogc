// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command processheap drives a finite net/http workload on the ordinary
// Go scheduler. It deliberately discards heap objects before forcing GC.
package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"runtime"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"
)

var sink []byte

func main() {
	if debug.SetGCPercent(1) != -1 || debug.SetMemoryLimit(2<<20) != 1<<63-1 {
		panic("unexpected processheap settings")
	}
	for i := range 16 {
		sink = make([]byte, 1<<20)
		sink[0] = byte(i)
	}
	sink = nil
	runtime.GC()
	debug.FreeOSMemory()

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	var calls atomic.Int64
	mux := http.NewServeMux()
	mux.HandleFunc("GET /items/{id}", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprintf(w, "item %s\n", r.PathValue("id"))
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	client := &http.Client{Timeout: 5 * time.Second}
	var group sync.WaitGroup
	const workers, requests = 8, 125
	for w := range workers {
		group.Go(func() {
			for i := range requests {
				id := w*requests + i
				url := fmt.Sprintf("http://%s/items/%d", ln.Addr(), id)
				res, err := client.Get(url)
				if err != nil {
					panic(err)
				}
				body, err := io.ReadAll(res.Body)
				res.Body.Close()
				if err != nil || res.StatusCode != 200 || string(body) != fmt.Sprintf("item %d\n", id) {
					panic("unexpected response")
				}
			}
		})
	}
	group.Wait()
	client.CloseIdleConnections()
	if srv.Close() != nil || <-done != http.ErrServerClosed || calls.Load() != workers*requests {
		panic("server did not stop cleanly")
	}
	runtime.GC()
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	if stats.NumGC != 0 || stats.NumForcedGC != 0 || stats.HeapAlloc < 16<<20 {
		panic("unexpected collection or accounting")
	}
	fmt.Printf("net/http requests=%d gc=%d forced=%d heap=%d\n", calls.Load(), stats.NumGC, stats.NumForcedGC, stats.HeapAlloc)
}
