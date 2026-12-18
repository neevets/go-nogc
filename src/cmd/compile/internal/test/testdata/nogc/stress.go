// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command stress checks for stale bytes and reports process-wide memory
// counters for ten batches. Use -overflow for recursive pool exhaustion.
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

//go:noinline
func nested(n, depth int) {
	b := make([]byte, n)
	if b[0] != 0 || b[n-1] != 0 {
		panic("dirty buffer")
	}
	b[0], b[n-1] = byte(depth), byte(depth>>8)
	if depth > 1 {
		nested(n, depth-1)
	}
	if b[0] != byte(depth) || b[n-1] != byte(depth>>8) {
		panic("overlapping allocations")
	}
}

func overflowScratch(int) {
	nested(1500, 513)
	nested(65536, 17)
	nested(65537, 5)
	dynamicScratch(131073)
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
	overflow := flag.Bool("overflow", false, "run 100 recursive overflow sequences per batch")
	flag.Parse()
	check := scratch
	warmup, iterations := 10000, 1000000
	if *dynamic {
		check = dynamicScratch
	}
	if *overflow {
		check, warmup, iterations = overflowScratch, 4, 100
	}
	var stats [11]runtime.MemStats
	for i := range warmup {
		check(i & 2047)
	}
	runtime.GC() // Stabilize the baseline before measuring.
	check(1500)  // Grow any stacks that the baseline GC shrank.
	runtime.ReadMemStats(&stats[0])
	for k := 1; k < len(stats); k++ {
		for i := range iterations {
			check(i & 2047)
		}
		runtime.ReadMemStats(&stats[k])
	}

	// Print only after sampling so formatting stays out of the counters.
	fmt.Println("batch allocated_bytes mallocs gc_cycles heap_bytes stack_inuse_bytes other_sys_bytes")
	for i := 1; i < len(stats); i++ {
		a, b := &stats[i-1], &stats[i]
		fmt.Println(i, b.TotalAlloc-a.TotalAlloc, b.Mallocs-a.Mallocs, b.NumGC-a.NumGC, b.HeapAlloc, b.StackInuse, b.OtherSys)
	}
}
