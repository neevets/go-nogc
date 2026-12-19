// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build (goexperiment.processheap || goexperiment.hybridgc) && linux && amd64 && !processheapstats

package runtime

import "internal/runtime/atomic"

const requestStats = false

var requestLoans, requestSpills atomic.Uint64

func recordRequest(bool) {}
