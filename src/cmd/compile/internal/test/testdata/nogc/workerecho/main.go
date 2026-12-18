// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command workerecho serves four concurrent loopback streams on one
// thread. Each stack owns a regional buffer across every I/O suspension.
package main

import "nogcio"

var mode = "serve"

func check(n int) int {
	if n < 0 {
		panic("descriptor")
	}
	return n
}

//go:noinline
func writeAll(b []byte) bool {
	for len(b) != 0 {
		n := nogcio.Reply(b)
		if n <= 0 {
			return false
		}
		b = b[n:]
	}
	return true
}

//go:noinline
func echo(size int) {
	b := make([]byte, size)
	if b[0] != 0 || b[len(b)-1] != 0 {
		panic("uncleared buffer")
	}
	for {
		n := nogcio.Receive(b)
		if n <= 0 {
			return
		}
		// Finite test modes exercise backpressure and cancellation.
		if mode == "panic" && b[0] == '!' {
			panic("handler")
		}
		if mode == "audit" && b[0] == '!' {
			for i := range b {
				b[i] = 'x'
			}
			for range 128 {
				if !writeAll(b[:65536]) {
					panic("short response")
				}
			}
			return
		}
		if !writeAll(b[:n]) {
			return
		}
	}
}

func handle() { echo(65537) }

func main() {
	fd := check(nogcio.SocketNonblock())
	defer nogcio.Close(fd)
	check(nogcio.Bind(fd, 0))
	check(nogcio.Listen(fd, 16))
	println(check(nogcio.Port(fd)))
	if mode == "serve" {
		check(nogcio.Serve(fd, 4, 0, 30000, handle))
		return
	}
	if mode == "expiry" {
		if nogcio.Serve(fd, 4, 5, 1000, handle) != 5 {
			panic("expiry")
		}
		return
	}
	if mode == "panic" {
		nogcio.Serve(fd, 4, 4, 5000, handle)
		panic("missing cancellation")
	}
	// The listener is borrowed. Reuse it with another worker count.
	if nogcio.Serve(fd, 4, 12, 15000, handle) != 12 || nogcio.Serve(fd, 1, 1, 5000, handle) != 1 {
		panic("count")
	}
}
