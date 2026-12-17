// run -gcflags=-d=nogcstack

// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import "testing"

//go:noinline
func scratch(n int) byte {
	b := make([]byte, 0, n&2047)
	data := b[:cap(b)]
	var sum byte
	for i, v := range data {
		sum |= v
		data[i] = 0xff
	}
	return sum
}

func main() {
	allocs := testing.AllocsPerRun(100, func() {
		if scratch(1500) != 0 {
			panic("scratch buffer contains stale bytes")
		}
	})
	if allocs != 0 {
		panic("bounded local slice allocated on heap")
	}
}
