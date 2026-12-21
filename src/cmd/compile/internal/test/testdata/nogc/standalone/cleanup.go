// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

var mode = "return"

//go:noinline
func nested(size, depth int) {
	b := make([]byte, size)
	if b[0] != 0 || b[size-1] != 0 {
		panic("stale")
	}
	b[0], b[size-1] = byte(depth), byte(depth>>8)
	if depth > 1 {
		nested(size, depth-1)
	}
	if b[0] != byte(depth) || b[size-1] != byte(depth>>8) {
		panic("alias")
	}
}

// Invalid sizes must still unwind user defers when the compiler
// replaces the heap fallback with a direct standalone panic.
//
//go:noinline
func bounded(length, capacity int) {
	b := make([]byte, length, min(capacity, 1500))
	println(len(b), cap(b))
}

//go:noinline
func observe(n int) {
	var b []byte
	defer func() {
		if b[n-1] != 23 {
			panic("early release")
		}
		println("first")
	}()
	b = make([]byte, n)
	b[n-1] = 23
	defer func() {
		println("second")
		if mode == "repanic" {
			panic("second panic")
		}
	}()
	if mode == "negative" {
		nested(-1, 1)
	}
	if mode == "negativecap" {
		bounded(0, -1)
	}
	if mode == "shortcap" {
		bounded(1501, n)
	}
	if mode == "panic" || mode == "repanic" {
		panic("unwind")
	}
	if mode == "bounds" {
		println(b[n])
	}
}

func main() {
	defer println("outer")
	if mode == "oom" {
		nested(1<<28, 1)
		return
	}
	// The audit caps address space at 16 MiB. Leaking the overflow
	// mappings from even a few of these batches would exhaust it.
	for range 128 {
		nested(1500, 513)
		nested(65536, 17)
		nested(65537, 9)
		nested(131073, 2)
	}
	observe(70000)
	println("returned")
}
