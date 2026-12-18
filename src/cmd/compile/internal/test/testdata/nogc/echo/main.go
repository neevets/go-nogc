// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command echo serves one TCP stream on loopback. The first two bytes
// written to stdout contain the listening port in network byte order.
package main

import (
	"encoding/binary"
	"nogcio"
)

type Packet struct {
	id      uint32
	payload []byte
	total   uint64
}

func packet(id uint32, n int) Packet {
	return Packet{id: id, payload: make([]byte, n)}
}

//go:noinline
func echo(fd, size int) {
	defer nogcio.Close(fd)
	p := packet(42, size)
	for {
		n := nogcio.Read(fd, p.payload)
		if n < 0 {
			panic("read")
		}
		if n == 0 {
			break
		}
		for off := 0; off < n; {
			sent := nogcio.Send(fd, p.payload[off:n])
			if sent <= 0 {
				panic("send")
			}
			off += sent
		}
		p.total += uint64(n)
	}
	if p.id != 42 {
		panic("id")
	}
	var count [8]byte
	binary.BigEndian.PutUint64(count[:], p.total)
	writeAll(count[:])
}

func writeAll(p []byte) {
	for len(p) > 0 {
		n := nogcio.Write(1, p)
		if n <= 0 {
			panic("write")
		}
		p = p[n:]
	}
}

func main() {
	fd := nogcio.Socket()
	if fd < 0 {
		panic("socket")
	}
	defer nogcio.Close(fd)
	if nogcio.Bind(fd, 0) != 0 || nogcio.Listen(fd, 1) != 0 {
		panic("listen")
	}
	port := nogcio.Port(fd)
	if port <= 0 {
		panic("port")
	}
	var header [2]byte
	binary.BigEndian.PutUint16(header[:], uint16(port))
	writeAll(header[:])
	client := nogcio.Accept(fd)
	if client < 0 {
		panic("accept")
	}
	echo(client, 65537)
}
