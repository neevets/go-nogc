// errorcheck -goexperiment nohybridgc,noprocessheap -0 -l -d=nogcstack,nogcreport

// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Test stack bounds alone, without automatic region selection.
package nogc

// Unexpected diagnostics fail errorcheck. In particular, the first three
// functions must not retain an allocation call after SSA optimization.
func mask(size int) byte {
	n := size & 2047
	b := make([]byte, n) // ERROR "nogc: mask: .*local byte region candidate" "nogc: mask: bounded stack buffer: 2047 bytes"
	b[0] = 7
	return b[n-1]
}

func unsigned(n uint8) byte {
	b := make([]byte, n) // ERROR "nogc: unsigned: .*local byte region candidate" "nogc: unsigned: bounded stack buffer: 255 bytes"
	return b[0]
}

func sized(n, m int) byte {
	b := make([]byte, n, m&1023) // ERROR "nogc: sized: .*local byte region candidate" "nogc: sized: bounded stack buffer: 1023 bytes"
	return b[n-1]
}

func escape(n int) []byte {
	return make([]byte, n&2047) // ERROR "nogc: escape: make.*: escapes" "nogc: escape: possible allocation via runtime.makeslice" "possible heap fallback: backing array escapes"
}

func unbounded(n int) byte {
	b := make([]byte, n) // ERROR "nogc: unbounded: .*local byte region candidate" "nogc: unbounded: possible allocation via runtime.makeslice" "possible heap fallback: capacity not proven within 32 stack bytes"
	return b[0]
}

func reassigned(n, m int) byte {
	size := n & 255
	if m > 0 {
		size = m
	}
	b := make([]byte, size) // ERROR "nogc: reassigned: .*local byte region candidate" "nogc: reassigned: possible allocation via runtime.makeslice" "possible heap fallback: capacity not proven within 32 stack bytes"
	return b[0]
}

func over(n int) byte {
	b := make([]byte, n&8191) // ERROR "nogc: over: .*local byte region candidate" "nogc: over: possible allocation via runtime.makeslice" "possible heap fallback: capacity not proven within 32 stack bytes"
	return b[0]
}

func budget(n, m, v int) byte {
	a := make([]byte, n&2047) // ERROR "nogc: budget: .*local byte region candidate" "nogc: budget: bounded stack buffer: 2047 bytes"
	b := make([]byte, m&2047) // ERROR "nogc: budget: .*local byte region candidate" "nogc: budget: bounded stack buffer: 2047 bytes"
	c := make([]byte, v&255)  // ERROR "nogc: budget: .*local byte region candidate" "nogc: budget: possible allocation via runtime.makeslice" "possible heap fallback: capacity not proven within 32 stack bytes"
	return a[0] + b[0] + c[0]
}

func notBytes(n int) int {
	b := make([]int, n&255) // ERROR "nogc: notBytes: .*dynamic non-byte slice" "nogc: notBytes: possible allocation via runtime.makeslice"
	return b[0]
}

//go:nosplit
func noSplit(n int) byte {
	b := make([]byte, n&2047) // ERROR "nogc: noSplit: .*local byte region candidate" "nogc: noSplit: possible allocation via runtime.makeslice" "possible heap fallback: capacity not proven within 32 stack bytes"
	return b[0]
}
