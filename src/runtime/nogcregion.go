// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package runtime

import (
	"internal/cpu"
	"internal/runtime/atomic"
	"unsafe"
)

// These pointer-free buffers are linked only if a package calls
// nogcRegionSlice. A busy slot belongs to a single make site in a
// single activation. Its one-based index lives on that activation's
// stack, so recursion and goroutine migration require no special cases.
const (
	nogcRegionCount = 16
	nogcRegionBytes = 64 << 10
)

// Keep independent ownership flags off the same cache line.
var nogcRegionBusy [nogcRegionCount]struct {
	busy atomic.Uint32
	_    cpu.CacheLinePad
}

var nogcRegionData [nogcRegionCount][nogcRegionBytes / 8]uint64

// nogcRegionSlice replaces only the slow path of a non-escaping make
// of byte slices. The compiler must establish that an earlier result of
// the same site is dead before this site can run again, just as for its
// stack temporary. Neither helper retains the address of the stack token.
func nogcRegionSlice(et *_type, length, capacity int, token *int) unsafe.Pointer {
	// Leave argument validation and panic selection to makeslice. Never
	// wait for another activation to release a slot, even in recursion.
	if length < 0 || length > capacity || capacity <= 0 || capacity > nogcRegionBytes {
		return makeslice(et, length, capacity)
	}
	if *token == 0 {
		// Spread the first probe across slots. The ID is only a hint.
		// Ownership always requires a successful compare-and-swap.
		start := int(getg().goid % nogcRegionCount)
		for offset := range nogcRegionBusy {
			i := (start + offset) % nogcRegionCount
			lock := &nogcRegionBusy[i].busy
			if lock.Load() == 0 && lock.CompareAndSwap(0, 1) {
				if raceenabled {
					raceacquire(unsafe.Pointer(lock))
				}
				*token = i + 1
				break
			}
		}
		if *token == 0 {
			return makeslice(et, length, capacity)
		}
	}
	p := unsafe.Pointer(&nogcRegionData[*token-1][0])
	// A later reslice may expose the bytes beyond length.
	memclrNoHeapPointers(p, uintptr(capacity))
	return p
}

// The compiler registers this before any user defer, including those
// which may observe an alias on a panic or Goexit path.
func nogcRegionRelease(token *int) {
	if *token == 0 {
		return
	}
	lock := &nogcRegionBusy[*token-1].busy
	*token = 0
	if raceenabled {
		racerelease(unsafe.Pointer(lock))
	}
	lock.Store(0)
}
