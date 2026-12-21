// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package rpc

import (
	"internal/goexperiment"
	_ "unsafe" // for go:linkname
)

// useScope reports whether each call runs as one unit of work. Only the
// hybridgc and processheap toolchains have a goroutine-local arena.
const useScope = goexperiment.HybridGC || goexperiment.ProcessHeap

//go:linkname scopeBegin runtime.scopeBegin
func scopeBegin() bool

//go:linkname scopeEnd runtime.scopeEnd
func scopeEnd()

// runScoped is the net/rpc copy of scope.Run. It must stay out of line
// and hold no buffer of its own, so that every loan taken by f is dropped
// before the unit of work ends.
//
//go:noinline
func runScoped(f func()) {
	if scopeBegin() {
		defer scopeEnd()
	}
	f()
}
