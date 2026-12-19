// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"strconv"
	"strings"
)

type frame struct {
	id    uint32
	head  []byte
	tail  []byte
	final bool
}

func packet(id uint32, n, m int, final bool) frame {
	return frame{id, make([]byte, n), make([]byte, m), final}
}

func label(n int, a, b byte) string {
	data := make([]byte, n)
	data[0] = a
	data[1] = b
	return string(data[:2])
}

//go:noinline
func owners(n int) {
	f := packet(37, n, 70001, true)
	f.head[0] = 11
	f.tail[0] = 27
	s := label(n, 'o', 'k')
	if f.head[0] != 11 || f.tail[0] != 27 || len(f.head) != n || len(f.tail) != 70001 || s != "ok" || f.id != 37 || !f.final {
		panic("owners")
	}
	println(f.id, len(f.head), len(f.tail), s)
}

//go:noinline
func table() {
	m := make(map[string]int64)
	m[""] = 7
	m["a\x00b"] = 19
	m["π"] = 31
	m["0123456789012345678901234567890123456789012345678901234567890123"] = 37
	for i := range 1024 {
		m[strconv.Itoa(i)] = int64(i)
	}
	var sum int64
	for i := range 100000 {
		j := i % 1024
		key := strconv.Itoa(j)
		v, ok := m[key]
		if !ok || v != int64(j) {
			panic("missing key")
		}
		sum += v
		delete(m, key)
		if _, ok := m[key]; ok {
			panic("deleted")
		}
		m[key] += v + 1
		m[key]--
	}
	if m[""] != 7 || m["a\x00b"] != 19 || m["π"] != 31 || len(m) != 1028 {
		panic("table")
	}
	println(len(m), sum)
}

//go:noinline
func write() {
	var a strings.Builder
	a.WriteString(strconv.Itoa(-123))
	a.WriteByte(':')
	a.WriteString(strconv.FormatInt(-9223372036854775808, 16))
	s := a.String()
	a.Reset()
	a.WriteString("changed")
	var b bytes.Buffer
	n, err := b.WriteString(s)
	if n != len(s) || err != nil {
		panic("write")
	}
	var suffix [2]byte
	suffix[0] = '!'
	suffix[1] = '?'
	b.Write(suffix[:])
	if a.Len() != 7 || s != "-123:-8000000000000000" {
		panic("snapshot")
	}
	println(s, b.Len(), b.String())
}

//go:noinline
func radix() {
	for base := 2; base <= 36; base++ {
		println(strconv.FormatInt(-9223372036854775808, base), strconv.FormatInt(9223372036854775807, base), strconv.Itoa(0))
	}
}
func main() { owners(128); owners(70000); table(); write(); radix() }
