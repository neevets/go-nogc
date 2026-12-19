// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build (goexperiment.processheap || goexperiment.hybridgc) && linux && amd64

package runtime

import "unsafe"

// Only the serving G can borrow from this arena. No child G inherits it.
// Hold a single lazy 64 KiB loan from the existing region allocator.
// The compiler continues to install independent per-site cleanup tokens.
type processHeapArena struct {
	active            bool
	backing           [3]int
	base              uintptr
	used, outstanding int
}

//go:linkname processHeapBeginRequest
func processHeapBeginRequest() {
	a := &getg().requestArena
	if a.active {
		throw("processheap: nested request")
	}
	a.active = true
}

func (a *processHeapArena) borrow(size int, state *[3]int) unsafe.Pointer {
	if !a.active || state == &a.backing {
		return nil
	}
	// The ordinary function-scoped region path handles oversized
	// loans. Never rewind while a caller may still have an alias.
	if size > nogcRegionBytes-a.used {
		if requestStats {
			requestSpills.Add(1)
		}
		return nil
	}
	if a.base == 0 {
		// All region backends return zeroed memory. The guard above
		// prevents the backing acquisition from borrowing from itself.
		a.base = uintptr(nogcRegionSliceOS(nogcRegionBytes, nogcRegionBytes, &a.backing))
	}
	p := a.base + uintptr(a.used)
	a.used += (size + 7) &^ 7
	a.outstanding++
	state[1], state[2] = int(p), -size
	if requestStats {
		requestLoans.Add(1)
	}
	return unsafe.Pointer(p)
}

func (a *processHeapArena) drop() {
	if !a.active || a.outstanding <= 0 {
		throw("processheap: unmatched request loan")
	}
	a.outstanding--
}

//go:linkname processHeapEndRequest
func processHeapEndRequest(snapshot bool) {
	a := &getg().requestArena
	if !a.active || a.outstanding != 0 {
		throw("processheap: request ended with outstanding loans")
	}
	if a.base != 0 {
		nogcRegionReleaseOS(&a.backing)
	}
	*a = processHeapArena{}
	if requestStats {
		recordRequest(snapshot)
	}
}
