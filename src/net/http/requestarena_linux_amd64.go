// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build (goexperiment.processheap || goexperiment.hybridgc) && linux && amd64

package http

import (
	"sync"
	_ "unsafe" // for go:linkname
)

const useRequestArena = true

//go:linkname processHeapBeginRequest runtime.processHeapBeginRequest
func processHeapBeginRequest()

//go:linkname processHeapEndRequest runtime.processHeapEndRequest
func processHeapEndRequest(bool)

// Keep pointer-bearing scratch in typed storage, separate from the
// runtime's pointer-free byte region. No handler can observe this copy.
type requestArena struct {
	active  bool
	headers *headerSnapshot
}

type headerSnapshot struct {
	h      Header
	values [16]string
}

var requestHeaders = sync.Pool{
	New: func() any { return &headerSnapshot{h: make(Header, 8)} },
}

func (a *requestArena) begin() {
	processHeapBeginRequest()
	a.active = true
}

// This pool only owns the private copy made by chunkWriter. The
// separate request slot needs a compiler proof to reuse handler state.
// Limit both dimensions so an unusual response cannot grow the pool.
func (a *requestArena) snapshot(h Header) Header {
	if !a.active || a.headers != nil || h == nil || len(h) > 8 {
		return h.Clone()
	}
	n := 0
	for _, v := range h {
		if len(v) > len(headerSnapshot{}.values)-n {
			return h.Clone()
		}
		n += len(v)
	}
	s := requestHeaders.Get().(*headerSnapshot)
	a.headers = s
	return h.cloneInto(s.h, s.values[:])
}

func (a *requestArena) end(w *response) {
	if !a.active {
		return
	}
	a.active = false
	s := a.headers
	if s != nil {
		w.cw.header = nil
		a.headers = nil
		clear(s.h)
		clear(s.values[:])
		requestHeaders.Put(s)
	}
	processHeapEndRequest(s != nil)
}
