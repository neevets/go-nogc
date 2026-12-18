// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command packet is an import-free target for inspecting runtime reachability.
package main

// Override with -ldflags=-X=main.size=65537. Parsing at run time keeps
// the length unknown to the compiler without linking an argument parser.
var size = "1500"

//go:noinline
func packet(n int) uint64 {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i)
	}
	var sum uint64
	for _, v := range b {
		sum += uint64(v)
	}
	return sum
}

func main() {
	if len(size) == 0 {
		panic("missing length")
	}
	n := 0
	for i := 0; i < len(size); i++ {
		c := size[i]
		if c < '0' || c > '9' {
			panic("invalid length")
		}
		n = n*10 + int(c-'0')
		if n > 1<<20 {
			panic("length exceeds 1 MiB")
		}
	}
	sum := packet(n)
	tail := n % 256
	if sum != uint64(n/256*32640+tail*(tail-1)/2) {
		panic("incorrect checksum")
	}
	println(sum)
}
