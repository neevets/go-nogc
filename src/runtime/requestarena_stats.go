// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build (goexperiment.processheap || goexperiment.hybridgc) && linux && amd64 && processheapstats

package runtime

import (
	"internal/goexperiment"
	"internal/runtime/atomic"
)

const requestStats = true

var requestEnds, requestSnapshots, requestLoans, requestSpills atomic.Uint64

func recordRequest(snapshot bool) {
	if snapshot {
		requestSnapshots.Add(1)
	}
	if n := requestEnds.Add(1); n%10000 == 0 {
		var m MemStats
		ReadMemStats(&m)
		profile := "processheap"
		if goexperiment.HybridGC {
			profile = "hybridgc"
		}
		print(profile, " requests=", n, " snapshots=", requestSnapshots.Load(), " loans=", requestLoans.Load(), " spills=", requestSpills.Load(), " mallocs=", m.Mallocs, " heap=", m.HeapAlloc, " gc=", m.NumGC, "\n")
	}
}
