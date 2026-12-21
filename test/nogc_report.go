// errorcheck -goexperiment nohybridgc,noprocessheap -0 -l -d=nogcreport

// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Check the baseline diagnostics before automatic stack and region selection.
package nogc

var global []byte

func packet(n int) byte {
	b := make([]byte, n) // ERROR "nogc: packet: .*local byte region candidate" "nogc: packet: possible allocation via runtime.makeslice" "possible heap fallback: capacity not proven within 32 stack bytes"
	header := b[:4]
	b[0] = 7
	return header[0]
}

func retained(n int) []byte {
	b := make([]byte, n) // ERROR "nogc: retained: make.*: escapes" "nogc: retained: possible allocation via runtime.makeslice" "possible heap fallback: backing array escapes"
	header := b[:4]
	return header
}

func interior(n int) *byte {
	b := make([]byte, n) // ERROR "nogc: interior: make.*: escapes" "nogc: interior: possible allocation via runtime.makeslice" "possible heap fallback: backing array escapes"
	return &b[1]
}

func publish(n int) {
	global = make([]byte, n) // ERROR "nogc: publish: make.*: escapes" "nogc: publish: possible allocation via runtime.makeslice" "possible heap fallback: backing array escapes"
}

func capture(n int) func() byte {
	b := make([]byte, n)               // ERROR "nogc: capture: make.*: escapes" "nogc: capture: possible allocation via runtime.makeslice" "possible heap fallback: backing array escapes"
	return func() byte { return b[0] } // ERROR "nogc: capture: possible allocation via runtime.(newobject|mallocgc)"
}

func channel(ch chan []byte, n int) {
	ch <- make([]byte, n) // ERROR "nogc: channel: make.*: escapes" "nogc: channel: possible allocation via runtime.makeslice" "possible heap fallback: backing array escapes"
}

func fixed(n int) byte {
	b := make([]byte, n, 64) // ERROR "nogc: fixed: .*stack eligible"
	return b[0]
}

func loop(n int) byte {
	var sum byte
	for i := 0; i < 10; i++ {
		b := make([]byte, n) // ERROR "nogc: loop: .*iteration lifetime unresolved" "nogc: loop: possible allocation via runtime.makeslice" "possible heap fallback: capacity not proven within 32 stack bytes"
		sum += b[i]
	}
	return sum
}

func pointers(n int) *int {
	b := make([]*int, n) // ERROR "nogc: pointers: .*dynamic non-byte slice" "nogc: pointers: possible allocation via runtime.makeslice"
	return b[0]
}

func indirect(f func([]byte), n int) {
	f(make([]byte, n)) // ERROR "nogc: indirect: make.*: escapes" "nogc: indirect: possible allocation via runtime.makeslice" "nogc: indirect: unresolved indirect call" "possible heap fallback: backing array escapes"
}

func grow(b []byte) []byte {
	return append(b, 1) // ERROR "nogc: grow: possible allocation via runtime.growslice"
}

func text(b []byte) string {
	return string(b) // ERROR "nogc: text: possible allocation via runtime.slicebytetostring"
}
