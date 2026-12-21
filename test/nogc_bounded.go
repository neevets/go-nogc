// run -goexperiment nogc

//go:build linux && amd64 && !goexperiment.hybridgc && !goexperiment.processheap

// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// A signed min bounds every valid capacity. Its negative case must not
// leave an otherwise unreachable makeslice call in the standalone binary.
package main

//go:noinline
func check(n int) {
	want := min(n, 1500)
	for range 3 {
		a := make([]byte, min(n, 1500))
		b := make([]byte, want/2, min(n, 1500))
		if a == nil || b == nil || len(a) != want || cap(a) != want || len(b) != want/2 || cap(b) != want {
			panic("wrong slice header")
		}
		all := b[:cap(b)]
		for i := range a {
			if a[i] != 0 || all[i] != 0 {
				panic("stale byte")
			}
			a[i] = 1
			all[i] = 2
			if a[i] != 1 {
				panic("overlapping buffers")
			}
		}
	}
}

func main() {
	for n := 0; n <= 1501; n++ {
		check(n)
	}
	check(1 << 60)
}
