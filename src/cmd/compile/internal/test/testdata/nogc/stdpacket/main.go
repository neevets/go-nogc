// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command stdpacket decodes a framed request, checks a signed sensor
// reading and returns a little-endian response plus a JSON boolean.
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
func process(packet []byte, reply []byte) string {
	magic := [...]byte{'N', 'G'}
	body, ok := bytes.CutPrefix(packet, magic[:])
	if !ok || len(body) != 8 {
		return strconv.FormatBool(false)
	}
	tag := rune(binary.BigEndian.Uint32(body))
	value := int32(binary.BigEndian.Uint32(body[4:]))
	valid := utf8.ValidRune(tag) && math.Abs(float64(value)) <= 100
	binary.LittleEndian.PutUint32(reply, uint32(tag))
	return strconv.FormatBool(valid)
}

func main() {
	request := [...]byte{'N', 'G', 0, 0, 0x20, 0xac, 0xff, 0xff, 0xff, 0x9c}
	var response [4]byte
	ok := process(request[:], response[:])
	if !strings.HasPrefix(ok, "true") || binary.LittleEndian.Uint32(response[:]) != 0x20ac {
		panic("reply")
	}
	request[9]-- // -101, past the limit
	over := process(request[:], response[:])
	short := process(request[:3], response[:])
	// Only the transport uses the diagnostic stream. All three values
	// are already formatted by strconv.
	print("{\"accepted\":", ok, ",\"overLimit\":", over, ",\"truncated\":", short, "}\n")
}
