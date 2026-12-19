// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build (goexperiment.processheap || goexperiment.hybridgc || (race && httpownershiptest)) && linux && amd64 && !processheapstats && !httpownershiptest

package http

import "sync/atomic"

const slotStats = false

var slotReuses, slotFallbacks, slotText, slotHandoffs, connHandoffs, connFallbacks atomic.Uint64

func recordPrivateSlot() {}
