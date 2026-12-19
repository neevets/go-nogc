// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build (goexperiment.processheap || goexperiment.hybridgc || (race && httpownershiptest)) && linux && amd64

package runtime

import (
	"internal/abi"
	"unsafe"
)

// Match the actual handler entry, never its package, name, or route.
// A wrapper without its own proof must fail closed.
//
//go:linkname httpPrivateHandler
func httpPrivateHandler(pc uintptr) (private, text bool) {
	f := findfunc(pc)
	if !f.valid() || f.entry() != pc || f.flag&abi.FuncFlagHTTPPrivate == 0 {
		return false, false
	}
	return true, f.flag&abi.FuncFlagHTTPText != 0
}

// This root belongs only to the goroutine executing the proven handler.
// It is restored on every return, panic or Goexit. Never expose the slot
// to a goroutine started by the handler.
type httpPrivateState struct {
	slot unsafe.Pointer
}

//go:linkname httpSetPrivateSlot
func httpSetPrivateSlot(p unsafe.Pointer) unsafe.Pointer {
	s := &getg().httpPrivate
	old := s.slot
	s.slot = p
	return old
}

//go:linkname httpPrivateSlot
func httpPrivateSlot() unsafe.Pointer { return getg().httpPrivate.slot }
