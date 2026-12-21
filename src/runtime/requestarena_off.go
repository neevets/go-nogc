// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build (!goexperiment.processheap && !goexperiment.hybridgc) || !linux || !amd64

package runtime

import "unsafe"

type processHeapArena struct{}

func (*processHeapArena) borrow(int, *[3]int) unsafe.Pointer { return nil }
func (*processHeapArena) drop()                              {}

// Without a request arena a unit of work runs on the ordinary paths.

//go:linkname scopeBegin
func scopeBegin() bool { return false }

//go:linkname scopeEnd
func scopeEnd() {}

//go:linkname scopeActive
func scopeActive() bool { return false }

//go:linkname scopeUsed
func scopeUsed() int { return 0 }
