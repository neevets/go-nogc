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

// Only the single-thread target can enable these counters. live measures
// the full backing capacity on loan, including size-class rounding. cached
// counts bytes held by the free lists alone. Reuse by one token is not
// another acquisition. Constant guards remove all updates in normal builds.
var nogcCounts struct {
	grows, deletes, reused, rehashes             uint64
	slots, releases, maps, hits, returns, unmaps uint64
	live, peak, cached                           uintptr
}

func nogcBorrow(size uintptr) {
	nogcCounts.live += size
	nogcCounts.peak = max(nogcCounts.live, nogcCounts.peak)
}

func nogcSlotSize(token int) uintptr {
	if token < 0 {
		return nogcRegionBytes
	}
	return nogcChunkBytes
}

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
// A negative word 2 denotes a suballocation of the current HTTP arena.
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

	if goexperiment.ProcessHeap || goexperiment.HybridGC {
		if state[2] < 0 {
			if capacity <= -state[2] {
				p := unsafe.Pointer(uintptr(state[1]))
				memclrNoHeapPointers(p, uintptr(capacity))
				return p
			}
			nogcRegionReleaseOS(state)
		}
		if state[0] == 0 && state[2] == 0 {
			if p := getg().requestArena.borrow(capacity, state); p != nil {
				return p
			}
		}
	}
	if state[2] != 0 {
		if capacity <= state[2] {
			p := unsafe.Pointer(uintptr(state[1]))
			memclrNoHeapPointers(p, uintptr(capacity))
			return p
		}
		nogcRegionReleaseOS(state)
	}
	// In tracing builds account for a change of class here, before
	// nogcRegionStatic can return the previous token internally.
	if nogcStatsEnabled && state[0] != 0 && ((state[0] > 0) != (capacity <= nogcChunkBytes) || capacity > nogcRegionBytes) {
		nogcRegionReleaseOS(state)
	}
	if capacity <= nogcRegionBytes {
		fresh := state[0] == 0
		if p := nogcRegionStatic(capacity, &state[0]); p != nil {
			if nogcStatsEnabled && fresh {
				nogcCounts.slots++
				nogcBorrow(nogcSlotSize(state[0]))
			}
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
				if nogcStatsEnabled {
					nogcCounts.hits++
					nogcCounts.cached -= size
					nogcBorrow(size)
				}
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
	if nogcStatsEnabled {
		nogcCounts.maps++
		nogcBorrow(size)
	}
	state[1], state[2] = int(uintptr(p)), int(size)
	return p
}

func nogcRegionReleaseOS(state *[3]int) {
	if (goexperiment.ProcessHeap || goexperiment.HybridGC) && state[2] < 0 {
		getg().requestArena.drop()
		state[1], state[2] = 0, 0
		return
	}
	if state[2] == 0 {
		if nogcStatsEnabled && state[0] != 0 {
			nogcCounts.releases++
			nogcCounts.live -= nogcSlotSize(state[0])
		}
		nogcRegionRelease(&state[0])
		return
	}
	addr, size := uintptr(state[1]), uintptr(state[2])
	state[1], state[2] = 0, 0
	if nogcStatsEnabled {
		nogcCounts.live -= size
	}
	if _, class := nogcMappingSize(int(size)); class >= 0 {
		for i := range nogcRegionFree[class] {
			if nogcRegionFree[class][i].CompareAndSwap(0, addr) {
				if nogcStatsEnabled {
					nogcCounts.returns++
					nogcCounts.cached += size
				}
				return
			}
		}
	}
	sysFree(unsafe.Pointer(addr), size, nogcMappingStat())
	if nogcStatsEnabled {
		nogcCounts.unmaps++
	}
}

// nogcByteString copies into a separate loan owned by the conversion
// site. Escape analysis guarantees that the returned string dies before
// the site's next execution or the containing function's cleanup.
func nogcByteString(src *byte, length int, state *[3]int) string {
	if length == 0 {
		return ""
	}
	dst := nogcRegionSliceOS(length, length, state)
	memmove(dst, unsafe.Pointer(src), uintptr(length))
	s := stringStruct{str: dst, len: length}
	return *(*string)(unsafe.Pointer(&s))
}

// Keep Go's small snapshot on the caller's stack. Small IDs on a
// non-HTTP goroutine should not contend for a 2 KiB shared region.
// A previous larger iteration may still own a loan until function exit.
func hybridByteString(buf *tmpBuf, src *byte, length int, state *[3]int) string {
	if length <= len(buf) {
		return slicebytetostring(buf, src, length)
	}
	return nogcByteString(src, length, state)
}
