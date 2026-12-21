// errorcheck -goexperiment nohybridgc,noprocessheap -l -d=nogcstack,nogcregion,nogcstrict

// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Check the fixed pool's exhaustion diagnostics without OS-backed regions.
package nogc

func fixed(n int) byte {
	b := make([]byte, n, 64)
	return b[0]
}

func bounded(n int) byte {
	b := make([]byte, n&2047)
	return b[0]
}

func dynamic(n int) byte {
	b := make([]byte, n) // ERROR "nogcstrict: dynamic: .*capacity may exceed 65536 bytes or region pool may be exhausted or contended"
	return b[0]
}

func limited(n int) byte {
	b := make([]byte, n&8191) // ERROR "nogcstrict: limited: .*region pool exhaustion or contention"
	return b[0]
}

func returned(n int) []byte {
	b := make([]byte, n) // ERROR "nogcstrict: returned: .*backing array escapes"
	return b[1:]
}

func escapesConstant() []byte {
	return make([]byte, 16) // ERROR "nogcstrict: escapesConstant: .*backing array escapes"
}

func oversized() byte {
	b := make([]byte, 1<<20) // ERROR "nogcstrict: oversized: .*too large for stack"
	return b[0]
}
