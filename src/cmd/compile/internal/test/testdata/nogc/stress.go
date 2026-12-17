// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command stress checks for stale bytes and reports process-wide memory
// counters for ten batches of one million scratch buffers each.
package main

import (
	"flag"
	"fmt"
	"runtime"
)

//go:noinline
func scratch(n int) {
	touch(make([]byte, 0, n&2047))
}

//go:noinline
func dynamicScratch(n int) {
	touch(make([]byte, 0, n))
}

func touch(b []byte) {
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
	dynamic := flag.Bool("dynamic", false, "pass the capacity across a function boundary without a static bound")
	flag.Parse()
	check := scratch
	if *dynamic {
		check = dynamicScratch
	}
	var stats [11]runtime.MemStats
	for i := range 10000 {
		check(i & 2047)
	}
	runtime.GC() // Stabilize the baseline before measuring.
	runtime.ReadMemStats(&stats[0])
	for k := 1; k < len(stats); k++ {
		for i := range 1000000 {
			check(i & 2047)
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
