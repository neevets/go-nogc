// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build linux && amd64 && goexperiment.nogc && nogcstats

package runtime

import "unsafe"

const nogcStatsEnabled = true

// Run after all returning or panicking frames have released their tokens.
// Compare accounting against the actual masks and drain the mapping cache
// so a live owner cannot be mistaken for an intentionally retained mapping.
func nogcFinish() {
	s := &nogcCounts
	for i := range nogcRegionBusy {
		if nogcRegionBusy[i].mask.Load() != 0 {
			exit(71)
		}
	}
	sizes := [3]uintptr{4096, nogcRegionBytes, 2 * nogcRegionBytes}
	for i, size := range sizes {
		for j := range nogcRegionFree[i] {
			if addr := nogcRegionFree[i][j].Swap(0); addr != 0 {
				sysFree(unsafe.Pointer(addr), size, nil)
				s.cached -= size
				s.unmaps++
			}
		}
	}
	if s.grows|s.deletes|s.reused|s.rehashes != 0 {
		print("collections grows=", s.grows, " deletes=", s.deletes, " reused=", s.reused, " rehashes=", s.rehashes, "\n")
	}
	print("nogcstats slots=", s.slots, " releases=", s.releases, " mmap=", s.maps,
		" hits=", s.hits, " returns=", s.returns, " munmap=", s.unmaps,
		" peak=", s.peak, " live=", s.live, " cached=", s.cached, "\n")
	if s.live != 0 || s.cached != 0 || s.slots != s.releases || s.maps != s.unmaps {
		exit(71)
	}
}
