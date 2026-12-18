// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

type Packet struct {
	id      uint32
	payload []byte
	valid   bool
	count   int
}

func makePacket(id uint32, size int, valid bool) Packet {
	p := make([]byte, size)
	p[1] = 9
	return Packet{payload: p[1:2], valid: valid, id: id, count: 5}
}

//go:noinline
func check(size int) {
	p := makePacket(17, size, true)
	for i := range 160000 {
		p.payload = append(p.payload, byte(i))
		p.count++
	}
	if !p.valid || p.id != 17 || p.count != 160005 || p.payload[0] != 9 {
		panic("metadata")
	}
	for i := range 160000 {
		if p.payload[i+1] != byte(i) {
			panic("payload")
		}
	}
	println(p.id, p.count, len(p.payload))
}
func main() { check(2); check(65537) }
