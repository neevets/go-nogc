// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

var mode = "normal"

//go:noinline
func recurse(i int) int {
	var pad [1024]byte
	pad[i%1024] = 1
	if i == 0 {
		return 0
	}
	return recurse(i-1) + int(pad[(i+2)%1024])
}

func worker(q chan []byte) {
	count := 0
	for b := range q {
		if mode == "stack" {
			println(recurse(100000))
		}
		if count%2 == 0 {
			if len(b) != 131073 || b[len(b)-1] != byte(count) {
				panic("large")
			}
		} else if len(b) != 0 || cap(b) != 0 {
			panic("empty")
		}
		count++
	}
	println(count)
}

func main() {
	q := make(chan []byte, 3)
	go worker(q)
	for i := range 300 {
		size := 0
		if i%2 == 0 {
			size = 131073
		}
		b := make([]byte, size)
		if len(b) > 0 {
			b[len(b)-1] = byte(i)
		}
		q <- b
	}
	close(q)
}
