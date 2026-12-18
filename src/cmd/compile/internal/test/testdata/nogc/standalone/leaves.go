// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/binary"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

//go:noinline
func check(x float64, text string, packet []byte) {
	f := math.Float64frombits(math.Float64bits(x))
	if !math.Signbit(f) || math.IsInf(f, 0) || math.IsNaN(f) || math.Abs(f) != 4 {
		panic("math")
	}
	if !utf8.RuneStart(packet[0]) || utf8.RuneLen('€') != 3 || utf8.ValidRune(0xd800) {
		panic("rune")
	}
	t, ok := strings.CutPrefix(text, "[")
	t, end := strings.CutSuffix(t, "]")
	if !ok || !end || !strings.HasPrefix(t, "a") || !strings.HasSuffix(t, "b") {
		panic("text")
	}
	first, last := [...]byte{'['}, [...]byte{']'}
	body, ok := bytes.CutPrefix(packet, first[:])
	body, end = bytes.CutSuffix(body, last[:])
	if !ok || !end || !bytes.HasPrefix(packet, first[:]) || !bytes.HasSuffix(packet, last[:]) || !bytes.Equal(body, packet[1:3]) {
		panic("packet")
	}
	var b [8]byte
	be, le := binary.BigEndian, binary.LittleEndian
	be.PutUint64(b[:], 0x0123456789abcdef)
	if le.Uint64(b[:]) != 0xefcdab8967452301 || be.Uint32(b[:]) != 0x01234567 || le.Uint16(b[:]) != 0x2301 {
		panic("big")
	}
	le.PutUint64(b[:], 0x1122334455667788)
	be.PutUint16(b[:], 0x0102)
	le.PutUint16(b[2:], 0x0304)
	if be.Uint64(b[:]) != 0x0102040344332211 || be.Uint16(b[:]) != 0x0102 {
		panic("little")
	}
	le.PutUint32(b[:], 0x10203040)
	be.PutUint32(b[4:], 0x11223344)
	print(strconv.FormatBool(le.Uint32(b[:]) == 0x10203040 && be.Uint32(b[4:]) == 0x11223344))
}

func main() {
	data := [...]byte{'[', 'a', 'b', ']'}
	check(-4, "[ab]", data[:])
}
