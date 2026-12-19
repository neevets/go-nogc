// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build (!goexperiment.processheap && !goexperiment.hybridgc) || !linux || !amd64

package http

const useRequestArena = false

type requestArena struct{}

func (*requestArena) begin()                   {}
func (*requestArena) end(*response)            {}
func (*requestArena) snapshot(h Header) Header { return h.Clone() }
