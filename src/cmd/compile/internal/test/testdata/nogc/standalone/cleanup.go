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
	defer println("second")
	if mode == "panic" {
		panic("unwind")
	}
	if mode == "bounds" {
		println(b[n])
	}
}

func main() {
	defer println("outer")
	for range 4 {
		nested(1500, 513)
		nested(65537, 9)
		nested(131073, 2)
	}
	observe(70000)
	println("returned")
}
