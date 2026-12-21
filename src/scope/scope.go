// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.hybridgc || goexperiment.processheap

package scope

import _ "unsafe" // for go:linkname

//go:linkname runtimeBegin runtime.scopeBegin
func runtimeBegin() bool

//go:linkname runtimeEnd runtime.scopeEnd
func runtimeEnd()

//go:linkname runtimeActive runtime.scopeActive
func runtimeActive() bool

// Run calls f as one unit of work on the current goroutine.
//
// Short-lived byte buffers that f and its callees allocate can come from
// a goroutine-local arena, which is released when f returns or panics.
// Goroutines started by f do not share the unit of work. A call made
// while the goroutine is already inside one, including inside a net/http
// handler, joins the outer unit of work and simply calls f.
//
// Run must stay out of line. If it were inlined, a buffer allocated by f
// could belong to the caller's frame and outlive the unit of work.
//
//go:noinline
func Run(f func()) {
	if runtimeBegin() {
		defer runtimeEnd()
	}
	f()
}

// Active reports whether the current goroutine is inside a unit of work
// served by a goroutine-local arena, either from [Run] or from a net/http
// request.
func Active() bool {
	return runtimeActive()
}
