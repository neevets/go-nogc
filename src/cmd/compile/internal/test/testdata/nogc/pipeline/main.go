// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command pipeline transfers complete byte buffers through a bounded
// channel. A sequence number at the front detects reordering or reuse.
package main

var mode = "normal"

func size(i int) int {
	if i%997 == 0 {
		return 65537
	}
	if i%97 == 0 {
		return 4096
	}
	return 1500
}

func consume(q chan []byte) {
	count := 0
	var digest uint64
	for b := range q {
		i := int(b[0]) | int(b[1])<<8 | int(b[2])<<16
		if i != count || len(b) != size(i) || b[len(b)-1] != byte(i*7) {
			panic("delivery")
		}
		if mode == "consumer" && i == 997 {
			panic("consumer")
		}
		digest = digest*31 + uint64(i) + uint64(len(b))
		b[3] = 0xff
		count++
	}
	println(count, digest)
}

func main() {
	n := 100000
	if mode == "empty" {
		n = 0
	}
	if mode == "partial" {
		n = 13
	}
	q := make(chan []byte, 8)
	go consume(q)
	for i := range n {
		b := make([]byte, size(i))
		if b[3] != 0 || b[len(b)-1] != 0 {
			panic("uncleared")
		}
		b[0] = byte(i)
		b[1] = byte(i >> 8)
		b[2] = byte(i >> 16)
		b[len(b)-1] = byte(i * 7)
		if mode == "producer" && i == 997 {
			panic("producer")
		}
		q <- b
	}
	close(q)
}
