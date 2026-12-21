// run -goexperiment nohybridgc,noprocessheap -gcflags=-d=nogcregion

// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Exercise the fixed pool and its heap fallback, without OS-backed regions.
package main

import (
	"runtime"
	"testing"
)

//go:noinline
func scratch(n int) {
	b := make([]byte, 0, n)
	if b == nil || cap(b) != n || len(b) != 0 {
		panic("bad slice header")
	}
	all := b[:cap(b)]
	for i, v := range all {
		if v != 0 {
			panic("stale byte")
		}
		all[i] = 0xff
	}
}

//go:noinline
func nested(n, depth int) {
	b := make([]byte, n)
	b[0], b[n-1] = byte(depth), byte(depth>>8)
	if depth > 1 {
		nested(n, depth-1)
	}
	if b[0] != byte(depth) || b[n-1] != byte(depth>>8) {
		panic("nested activations aliased")
	}
}

//go:noinline
func unwind(n int, fail bool) (ok bool) {
	var b []byte
	// This defer is registered before make and reads an alias after a
	// second call. Releasing the region at the make site is too early.
	defer func() {
		v := recover()
		scratch(n)
		ok = (fail && v == 42 || !fail && v == nil) && b[0] == 7
	}()
	b = make([]byte, n)
	b[0] = 7
	if fail {
		panic(42)
	}
	return false
}

//go:noinline
func leave(n int) {
	b := make([]byte, n)
	b[0] = 1
	runtime.Goexit()
}

//go:noinline
func grow(n int) byte {
	b := make([]byte, n)
	b = append(b, 23)
	return b[n]
}

//go:noinline
func retained(n int) []byte {
	b := make([]byte, n)
	b[0] = 13
	return b[:1]
}

//go:noinline
func mixed(n, depth int) {
	b := make([]byte, n)
	b[0] = byte(depth)
	if depth > 1 {
		mixed(n, depth-1)
	} else {
		nested(65536, 8)
	}
	if b[0] != byte(depth) {
		panic("small and large regions overlapped")
	}
}

func checkSlots() {
	// Occupy every small chunk, then every whole block at the same time.
	// Count the whole batch as one run so integer averaging cannot
	// hide a single unexpected allocation.
	if testing.AllocsPerRun(1, func() {
		for range 25 {
			mixed(1500, 256)
		}
	}) != 0 {
		panic("small buffers fragmented whole blocks")
	}
	// All slots must be reusable after each group of tests. Exhaustion
	// must immediately use makeslice without waiting for another caller.
	for _, c := range []struct{ size, slots int }{{1500, 256}, {2048, 256}, {2049, 8}, {65536, 8}} {
		if testing.AllocsPerRun(10, func() { nested(c.size, c.slots) }) != 0 {
			panic("lost a region")
		}
		if testing.AllocsPerRun(10, func() { nested(c.size, c.slots+1) }) != 1 {
			panic("missing exhaustion fallback")
		}
	}
}

func main() {
	keep := retained(1500)
	for _, n := range []int{0, 1, 32, 33, 63, 64, 65, 1500, 2048, 2049, 65536, 65537} {
		want := 0.0
		if n > 65536 {
			want = 1
		}
		if testing.AllocsPerRun(10, func() { scratch(n) }) != want {
			panic("unexpected allocation count")
		}
	}
	checkSlots()
	for i := range 40 {
		if !unwind(1500, i%2 == 0) || grow(1500) != 23 {
			panic("defer or append")
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			leave(1500)
		}()
		<-done
	}
	if keep[0] != 13 {
		panic("returned slice was recycled")
	}
	checkSlots()
}
