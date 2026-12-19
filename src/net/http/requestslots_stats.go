// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build (goexperiment.processheap || goexperiment.hybridgc || (race && httpownershiptest)) && linux && amd64 && (processheapstats || httpownershiptest)

package http

import "sync/atomic"

const slotStats = true

var slotReuses, slotFallbacks, slotPrivate, slotText, slotHandoffs, connHandoffs, connFallbacks atomic.Uint64

func recordPrivateSlot() {
	if n := slotPrivate.Add(1); n%100000 == 0 {
		print("http private=", n, " reused=", slotReuses.Load(), " fallback=", slotFallbacks.Load(), " text=", slotText.Load(), " handoffs=", slotHandoffs.Load(), " tcp=", connHandoffs.Load(), " promoted=", connFallbacks.Load(), "\n")
	}
}
