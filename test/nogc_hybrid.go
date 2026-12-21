// errorcheck -0 -l -d=nogcreport

//go:build linux && amd64 && goexperiment.hybridgc

// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// With no explicit stack or region flags, hybridgc must distinguish a
// local dynamic buffer from a bounded one and from an escaping result.
package nogc

func dynamic(n int) byte {
	b := make([]byte, n) // ERROR "nogc: dynamic: .*local byte region candidate" "nogc: dynamic: possible OS mapping via runtime.nogcRegionSliceOS"
	return b[0]          // ERROR "nogc: dynamic: unresolved indirect call"
}

func bounded(n int) byte {
	b := make([]byte, n&2047) // ERROR "nogc: bounded: .*local byte region candidate" "nogc: bounded: bounded stack buffer: 2047 bytes"
	return b[0]
}

func returned(n int) []byte {
	return make([]byte, n) // ERROR "nogc: returned: make.*: escapes" "possible heap fallback: backing array escapes" "nogc: returned: possible allocation via runtime.makeslice"
}
