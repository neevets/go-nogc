// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

var mode = "return"

//go:noinline
func exercise(n int) {
	m := make(map[uint64]int64, 16)
	b := make([]byte, 0, 0)
	for i := range n {
		m[uint64(i)] = int64(i)
		b = append(b, byte(i))
	}
	for i := range n {
		k := uint64(i)
		v, ok := m[k]
		if !ok || v != int64(i) || b[i] != byte(i) {
			panic("lookup")
		}
		delete(m, k)
		delete(m, k)
		if v, ok := m[k]; ok || v != 0 {
			panic("deleted")
		}
		m[^k] += 12
		m[^k] -= 2
		if m[^k] != 10 {
			panic("reused entry")
		}
	}
	b = append(b, "ok"...)
	println(len(m), len(b), b[n], b[n+1])
	if mode == "panic" {
		panic("cleanup")
	}
}

func main() { exercise(20000) }
