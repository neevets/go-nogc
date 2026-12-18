// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

var mode = "return"
var count int

func crearBuffer(n int) []byte {
	b := make([]byte, n)
	b[0] = 7
	return b[:4]
}

//go:noinline
func window(n int) []byte {
	b := make([]byte, n)
	b[2] = 11
	return b[2:6:9]
}

func whole(n int) []byte {
	return make([]byte, n)
}

func direct(n int) []byte {
	b := make([]byte, n)
	b[0] = 19
	return b
}

//go:noinline
func next(n int) int {
	count++
	return n
}

//go:noinline
func use(n int) {
	var a []byte
	defer func() {
		if a[0] != 23 {
			panic("premature release")
		}
		println("observed", a[0])
	}()
	a = crearBuffer(next(n))
	b := crearBuffer(n)
	c := window(n)
	d := direct(n)
	if a[0] != 7 || b[0] != 7 || c[0] != 11 || d[0] != 19 {
		panic("wrong view")
	}
	a[0] = 23
	if b[0] != 7 || c[0] != 11 || d[0] != 19 {
		panic("overlapping backing")
	}
	println(len(a), cap(a), len(c), cap(c), len(d), cap(d))
	if mode == "panic" {
		panic("outer panic")
	}
}

func main() {
	if mode == "bounds" {
		crearBuffer(2)
		return
	}
	if mode == "negative" {
		whole(-1)
		return
	}
	use(32)
	use(1500)
	use(65536)
	use(65537)
	use(131073)
	v := whole(131073)
	empty := whole(0)
	if count != 5 || empty == nil || v[131072] != 0 {
		panic("wrong length or evaluation count")
	}
	println(count, len(v), len(empty))
}
