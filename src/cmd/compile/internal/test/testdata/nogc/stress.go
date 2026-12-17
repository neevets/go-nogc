// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command stress checks for stale bytes and reports process-wide memory
// counters for ten batches of one million bounded scratch buffers each.
package main

import (
	"fmt"
	"runtime"
)

//go:noinline
func scratch(n int) {
	b := make([]byte, 0, n&2047)
	data := b[:cap(b)]
	var sum byte
	for i, v := range data {
		sum |= v
		data[i] = 0xff
	}
	if sum != 0 {
		panic("scratch buffer contains stale bytes")
	}
}

func main() {
	var stats [11]runtime.MemStats
	for i := range 10000 {
		scratch(i)
	}
	runtime.GC() // Stabilize the baseline before measuring.
	runtime.ReadMemStats(&stats[0])
	for k := 1; k < len(stats); k++ {
		for i := range 1000000 {
			scratch(i)
		}
		runtime.ReadMemStats(&stats[k])
	}

	// Print only after sampling so formatting stays out of the counters.
	fmt.Println("batch allocated_bytes mallocs gc_cycles heap_bytes stack_inuse_bytes")
	for i := 1; i < len(stats); i++ {
		a, b := &stats[i-1], &stats[i]
		fmt.Println(i, b.TotalAlloc-a.TotalAlloc, b.Mallocs-a.Mallocs, b.NumGC-a.NumGC, b.HeapAlloc, b.StackInuse)
	}
}
