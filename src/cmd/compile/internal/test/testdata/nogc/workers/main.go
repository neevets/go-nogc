// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command workers exercises round-robin delivery and independent worker
// stacks across a channel capacity that does not divide the worker count.
package main

const workers = 4

var mode = "normal"

//go:noinline
func scratchSize() int { return 65537 }

func consume(q chan []byte) {
	// Keep a second, private mapping alive across every yield. A panic
	// in a different worker must unwind this worker's defer list too.
	local := make([]byte, scratchSize())
	count, first := 0, -1
	var sum uint64
	for b := range q {
		i := int(b[0]) | int(b[1])<<8 | int(b[2])<<16
		if count == 0 {
			first = i
			local[0] = byte(first + 1)
		}
		if i != first+workers*count || local[0] != byte(first+1) || b[len(b)-1] != byte(i*7) {
			panic("delivery")
		}
		if mode == "consumer" && i == 997 {
			panic("consumer")
		}
		b[3] = 0xff
		sum += uint64(i)
		count++
	}
	println(first, count, sum)
}

func main() {
	n := 100000
	if mode == "empty" {
		n = 0
	}
	if mode == "partial" {
		n = 2
	}
	q := make(chan []byte, 7)
	for range workers {
		go consume(q)
	}
	for i := range n {
		size := 1500
		if i%997 == 0 {
			size = 65537
		}
		b := make([]byte, size)
		if b[3] != 0 {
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
