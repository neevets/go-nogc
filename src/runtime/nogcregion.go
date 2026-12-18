// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package runtime

import (
	"internal/cpu"
	"internal/runtime/atomic"
	"internal/runtime/sys"
	"unsafe"
)

// These pointer-free buffers are linked only if a package calls
// nogcRegionSlice. Half the blocks serve 2 KiB chunks and
// half serve whole blocks. Small requests cannot fragment large storage.
const (
	nogcRegionPerClass = 8
	nogcRegionCount    = 2 * nogcRegionPerClass
	nogcRegionBytes    = 64 << 10
	nogcRegionChunks   = 32
	nogcChunkBytes     = nogcRegionBytes / nogcRegionChunks
)

// Keep independent ownership masks off the same cache line.
var nogcRegionBusy [nogcRegionCount]struct {
	mask atomic.Uint32
	_    cpu.CacheLinePad
}

var nogcRegionData [nogcRegionCount * nogcRegionBytes / 8]uint64

// A token is local to one make site in one invocation. Zero means no
// storage. A positive token is a one-based chunk index. A negative token
// denotes a whole block starting at the corresponding chunk.
func nogcRegionAcquire(small bool) int {
	// Spread the first probe across blocks. Ownership always requires
	// a successful compare-and-swap. Never wait for another caller.
	start := int(getg().goid % nogcRegionPerClass)
	for offset := range nogcRegionPerClass {
		i := (start + offset) % nogcRegionPerClass
		if !small {
			i += nogcRegionPerClass
		}
		mask := &nogcRegionBusy[i].mask
		used := mask.Load()
		if !small {
			if used == 0 && mask.CompareAndSwap(0, ^uint32(0)) {
				return -(i*nogcRegionChunks + 1)
			}
			continue
		}
		if used == ^uint32(0) {
			continue
		}
		// Isolate the lowest free bit.
		free := ^used
		bit := free & -free
		if mask.CompareAndSwap(used, used|bit) {
			return i*nogcRegionChunks + sys.TrailingZeros32(bit) + 1
		}
	}
	return 0
}

// nogcRegionSlice replaces only the slow path of a non-escaping make
// of byte slices. The compiler must establish that an earlier result of
// the same site is dead before this site can run again, just as for its
// stack temporary. Neither helper retains the address of the stack token.
func nogcRegionSlice(et *_type, length, capacity int, token *int) unsafe.Pointer {
	// Leave argument validation and panic selection to makeslice.
	if length < 0 || length > capacity || capacity <= 0 || capacity > nogcRegionBytes {
		return makeslice(et, length, capacity)
	}
	if p := nogcRegionStatic(capacity, token); p != nil {
		return p
	}
	return makeslice(et, length, capacity)
}

// The caller has validated the slice and the static storage size.
func nogcRegionStatic(capacity int, token *int) unsafe.Pointer {
	small := capacity <= nogcChunkBytes
	if *token != 0 && (*token > 0) != small {
		// A loop may switch size classes. Return the previous slot first.
		nogcRegionRelease(token)
	}
	if *token == 0 {
		*token = nogcRegionAcquire(small)
		if *token == 0 {
			return nil
		}
		if raceenabled {
			nogcRegionRace(*token, true)
		}
	}
	idx := *token
	if idx < 0 {
		idx = -idx
	}
	p := unsafe.Pointer(&nogcRegionData[(idx-1)*(nogcChunkBytes/8)])
	// A later reslice may expose the bytes beyond length.
	memclrNoHeapPointers(p, uintptr(capacity))
	return p
}

// The compiler registers this before any user defer, including those
// which may observe an alias on a panic or Goexit path.
func nogcRegionRelease(token *int) {
	t := *token
	if t == 0 {
		return
	}
	*token = 0
	if raceenabled {
		nogcRegionRace(t, false)
	}
	if t < 0 {
		nogcRegionBusy[(-t-1)/nogcRegionChunks].mask.Store(0)
		return
	}
	chunk := t - 1
	nogcRegionBusy[chunk/nogcRegionChunks].mask.And(^(uint32(1) << (chunk % nogcRegionChunks)))
}

// Each chunk or whole block has a distinct synchronization address.
var nogcRegionSync [nogcRegionCount * nogcRegionChunks]uint64

func nogcRegionRace(t int, acquire bool) {
	if t < 0 {
		t = -t
	}
	addr := unsafe.Pointer(&nogcRegionSync[t-1])
	if acquire {
		raceacquire(addr)
	} else {
		racerelease(addr)
	}
}
