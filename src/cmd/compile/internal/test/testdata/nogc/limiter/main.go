// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command limiter counts all attempts, including denied ones, in an exact
// sliding time window. The trace has one request per logical tick.
package main

type BufferHolder struct {
	datos []byte
}

func newBuffer(n int) BufferHolder {
	return BufferHolder{datos: make([]byte, n)}
}

//go:noinline
func run(requests int) {
	const window = 4096
	const limit = 3
	var recent [window]uint64
	attempts := make(map[uint64]int64)
	out := newBuffer(1)
	out.datos = out.datos[:0]
	allowed := 0
	var digest uint64
	for tick := range requests {
		pos := tick % window
		if tick >= window {
			expired := recent[pos]
			attempts[expired]--
			if attempts[expired] == 0 {
				delete(attempts, expired)
			}
		}
		// Mix a rotating population with short bursts from one client.
		id := uint64(tick%8192 + 1)
		if tick%50 < 8 {
			id = uint64(tick/50%128) + 8193
		}
		recent[pos] = id
		attempts[id]++
		count, present := attempts[id]
		if !present || count < 1 {
			panic("lost request")
		}
		var decision byte
		if count <= limit {
			decision = 1
			allowed++
		}
		out.datos = append(out.datos, decision)
		// Consume one batch before reusing its backing store.
		if len(out.datos) == 100000 || tick+1 == requests {
			for i := range len(out.datos) {
				digest = digest*31 + uint64(out.datos[i])
			}
			out.datos = out.datos[:0]
		}
	}
	println(requests, allowed, requests-allowed, len(attempts), digest)
}

func main() { run(1000000) }
