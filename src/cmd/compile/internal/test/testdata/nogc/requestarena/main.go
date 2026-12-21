// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command requestarena checks ownership across HTTP/1.x handler boundaries.
// Build as application code so the compiler can select region sites.
package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"sync"
	"time"
)

type retained struct {
	request *http.Request
	header  http.Header
	payload []byte
	text    string
}

var saved retained
var handoff = make(chan retained, 1)

//go:noinline
func scratch(n int, tag byte) {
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
}

//go:noinline
func overflowing(n int) {
	b := make([]byte, n)
	if b[0] != 0 || b[n-1] != 0 {
		panic("stale spill")
	}
	b[0], b[n-1] = 42, 99
	runtime.Gosched()
	if b[0] != 42 || b[n-1] != 99 {
		panic("spill overwritten")
	}
}

// Exercise the connection-level defer with a live loan in a user defer.
// These probes run after the 10,000-request accounting checkpoint.
var unwound = make(chan bool, 1)

//go:noinline
func abort(w http.ResponseWriter, mode int) {
	b := make([]byte, 4096-mode)
	b[0] = 77
	defer func() { unwound <- b[0] == 77 }()
	switch mode {
	case -1:
		panic(http.ErrAbortHandler)
	case -2:
		runtime.Goexit()
	case -3:
		c, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			panic(err)
		}
		c.Close()
	}
}

func handler(w http.ResponseWriter, r *http.Request) {
	i, err := strconv.Atoi(r.URL.Path[1:])
	if err != nil {
		panic(err)
	}
	if i < 0 {
		abort(w, i)
		return
	}
	n := 4096 + i%32
	scratch(n, byte(i))
	overflowing(65537 + i%32)
	h := w.Header()
	h["X-Arena"] = []string{strconv.Itoa(i), "second"}
	h["X-Nil"] = nil
	w.WriteHeader(200)
	h["X-Arena"][0] = "after"
	if i == 0 || i == 1 {
		b := make([]byte, n)
		b[0] = byte(i + 10)
		x := retained{r, h, b, string(b)}
		if i == 0 {
			saved = x
		} else {
			handoff <- x
		}
	}
	io.WriteString(w, "ok")
}

func main() {
	s := httptest.NewServer(http.HandlerFunc(handler))
	c := s.Client()
	c.Timeout = 10 * time.Second
	var group sync.WaitGroup
	for worker := range 16 {
		group.Go(func() {
			for i := worker; i < 10000; i += 16 {
				id := strconv.Itoa(i)
				r, err := c.Get(s.URL + "/" + id)
				if err != nil {
					panic(err)
				}
				v := r.Header.Values("X-Arena")
				b, err := io.ReadAll(r.Body)
				r.Body.Close()
				if err != nil || r.StatusCode != 200 || string(b) != "ok" || len(v) != 2 || v[0] != id || v[1] != "second" {
					panic("bad snapshot")
				}
			}
		})
	}
	group.Wait()
	// Reading the last response can finish before the server ends its
	// arena and prints the 10,000-request counters. Wait for all serving
	// goroutines before the abort probes take any more loans.
	s.Close()
	s = httptest.NewServer(http.HandlerFunc(handler))
	c = s.Client()
	c.Timeout = 10 * time.Second
	for _, path := range []string{"/-1", "/-2", "/-3"} {
		c.CloseIdleConnections()
		r, err := c.Get(s.URL + path)
		if r != nil || !errors.Is(err, io.EOF) {
			panic("expected connection close")
		}
		if !<-unwound {
			panic("loan released before handler defer")
		}
	}
	c.CloseIdleConnections()
	s.Close()
	for i, v := range []retained{saved, <-handoff} {
		if v.request.URL.Path != "/"+strconv.Itoa(i) || v.header.Get("X-Arena") != "after" || v.payload[0] != byte(i+10) || v.text[0] != byte(i+10) {
			panic("escaped storage recycled")
		}
	}
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	fmt.Printf("retention=ok requests=10000 gc=%d\n", m.NumGC)
}
