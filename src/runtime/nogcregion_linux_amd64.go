// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package runtime

import (
	"internal/goexperiment"
	"internal/runtime/atomic"
	"unsafe"
)

// These four-entry free lists hold only raw addresses returned by sysAlloc.
// Each entry owns one complete mapping. Larger mappings are never cached.
// No Go pointer is stored in either a mapping or its metadata.
var nogcRegionFree [3][4]atomic.Uintptr

// The standalone backend does not initialize memstats or the GC pacer.
func nogcMappingStat() *sysMemStat {
	if goexperiment.NoGC {
		return nil
	}
	return &memstats.other_sys
}

func nogcMappingSize(capacity int) (uintptr, int) {
	switch {
	case capacity <= 4096:
		return 4096, 0
	case capacity <= nogcRegionBytes:
		return nogcRegionBytes, 1
	case capacity <= 2*nogcRegionBytes:
		return 2 * nogcRegionBytes, 2
	}
	return alignUp(uintptr(capacity), physPageSize), -1
}

// state is a compiler-generated, zeroed stack array. Word 0 is the
// static slot token. Words 1 and 2 hold an OS mapping's base and size.
// Only one representation can be active. A site may run again in a loop
// after the previous slice has died.
func nogcRegionSliceOS(length, capacity int, state *[3]int) unsafe.Pointer {
	// Match makeslice for elements of exactly one byte, including the
	// distinction between a length panic and a capacity panic.
	if uintptr(length) > maxAlloc {
		panicmakeslicelen()
	}
	if uintptr(capacity) > maxAlloc || length > capacity {
		panicmakeslicecap()
	}
	if capacity == 0 {
		return unsafe.Pointer(&zerobase)
	}

	if state[2] != 0 {
		if capacity <= state[2] {
			p := unsafe.Pointer(uintptr(state[1]))
			memclrNoHeapPointers(p, uintptr(capacity))
			return p
		}
		nogcRegionReleaseOS(state)
	}
	if capacity <= nogcRegionBytes {
		if p := nogcRegionStatic(capacity, &state[0]); p != nil {
			return p
		}
	} else if state[0] != 0 {
		nogcRegionRelease(&state[0])
	}

	size, class := nogcMappingSize(capacity)
	if class >= 0 {
		for i := range nogcRegionFree[class] {
			slot := &nogcRegionFree[class][i]
			if slot.Load() == 0 {
				continue
			}
			if addr := slot.Swap(0); addr != 0 {
				state[1], state[2] = int(addr), int(size)
				p := unsafe.Pointer(addr)
				memclrNoHeapPointers(p, uintptr(capacity))
				return p
			}
		}
	}
	// sysAlloc returns zeroed pages. Do not silently use mallocgc on failure.
	p := sysAlloc(size, nogcMappingStat(), "nogc byte buffers")
	if p == nil {
		throw("out of memory allocating nogc byte buffer")
	}
	state[1], state[2] = int(uintptr(p)), int(size)
	return p
}

func nogcRegionReleaseOS(state *[3]int) {
	if state[2] == 0 {
		nogcRegionRelease(&state[0])
		return
	}
	addr, size := uintptr(state[1]), uintptr(state[2])
	state[1], state[2] = 0, 0
	if _, class := nogcMappingSize(int(size)); class >= 0 {
		for i := range nogcRegionFree[class] {
			if nogcRegionFree[class][i].CompareAndSwap(0, addr) {
				return
			}
		}
	}
	sysFree(unsafe.Pointer(addr), size, nogcMappingStat())
}
