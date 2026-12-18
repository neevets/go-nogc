// run -gcflags=-d=nogcregion=2,nogcstrict

//go:build linux && amd64

// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"runtime"
	"testing"
)

//go:noinline
func recurse(n, depth int) {
	b := make([]byte, n)
	if b[0] != 0 || b[n-1] != 0 {
		panic("stale pooled byte")
	}
	b[0], b[n-1] = byte(depth), byte(depth>>8)
	if depth > 1 {
		recurse(n, depth-1)
	}
	if b[0] != byte(depth) || b[n-1] != byte(depth>>8) {
		panic("live buffers overlapped")
	}
}

//go:noinline
func cycle(sizes []int) {
	for _, n := range sizes {
		b := make([]byte, 0, n)
		if b == nil || cap(b) != n {
			panic("bad slice")
		}
		all := b[:cap(b)]
		for i, x := range all {
			if x != 0 {
				panic("stale tail after reslice")
			}
			all[i] = 0xff
		}
	}
}

//go:noinline
func unwind(n int, exit bool) {
	var b []byte
	defer func() {
		if b[n-1] != 73 {
			panic("released before user defer")
		}
		if !exit && recover() != 42 {
			panic("wrong panic")
		}
	}()
	b = make([]byte, n)
	b[n-1] = 73
	if exit {
		runtime.Goexit()
	}
	panic(42)
}

//go:noinline
func invalid(n, c int) (reason string) {
	defer func() {
		if e := recover(); e != nil {
			reason = e.(runtime.Error).Error()
		}
	}()
	b := make([]byte, n, c)
	if cap(b) != c {
		panic("wrong capacity")
	}
	return
}

func main() {
	for _, c := range []struct{ n, depth int }{{1500, 513}, {65536, 17}, {65537, 9}, {131073, 2}} {
		// Measure a whole batch to detect even one unexpected allocation.
		if testing.AllocsPerRun(1, func() {
			for range 10 {
				recurse(c.n, c.depth)
			}
		}) != 0 {
			panic("heap fallback")
		}
	}
	sizes := []int{0, 32, 33, 64, 65, 2048, 2049, 65536, 65537, 131072, 131073, 4096, 1 << 20, 1500}
	if testing.AllocsPerRun(1, func() {
		for range 25 {
			cycle(sizes)
		}
	}) != 0 {
		panic("heap allocation on growth")
	}
	for range 24 {
		unwind(70000, false)
		done := make(chan struct{})
		go func() { defer close(done); unwind(70000, true) }()
		<-done
		cycle(sizes)
	}
	for _, c := range []struct {
		n, c int
		want string
	}{
		{-1, 100000, "runtime error: makeslice: len out of range"},
		{65538, 65537, "runtime error: makeslice: cap out of range"},
		{4, -1, "runtime error: makeslice: cap out of range"},
		{1 << 60, 1 << 60, "runtime error: makeslice: len out of range"},
		{1, 1 << 60, "runtime error: makeslice: cap out of range"},
	} {
		if got := invalid(c.n, c.c); got != c.want {
			panic(got)
		}
	}
}
