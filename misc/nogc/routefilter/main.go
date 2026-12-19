// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command routefilter classifies newline-delimited event topics over TCP.
// It listens only on loopback. Each response is one byte plus newline.
package main

import (
	"github.com/tidwall/match"
	"nogcio"
)

func check(n int) int {
	if n < 0 {
		panic("socket")
	}
	return n
}

//go:noinline
func classify(b []byte) byte {
	s := string(b)
	if ok, _ := match.MatchLimit(s, "events/*/priority/?", 32); ok {
		return 'P'
	}
	if ok, _ := match.MatchLimit(s, "events/*/archive/*", 32); ok {
		return 'A'
	}
	return '-'
}

func reply(b []byte) bool {
	for len(b) != 0 {
		n := nogcio.Reply(b)
		if n <= 0 {
			return false
		}
		b = b[n:]
	}
	return true
}

//go:noinline
func stream(size int) {
	in := make([]byte, size)
	out := make([]byte, size*2)
	used := 0
	for {
		n := nogcio.Receive(in[used:])
		if n <= 0 {
			return
		}
		used += n
		start, written := 0, 0
		for i := range used {
			if in[i] == '\n' {
				out[written], out[written+1] = classify(in[start:i]), '\n'
				start = i + 1
				written += 2
			}
		}
		if !reply(out[:written]) {
			return
		}
		if start == 0 && used == len(in) {
			return // reject overlong records without growing the buffer
		}
		used = copy(in, in[start:used])
	}
}

func handle() { stream(8192) }

// The default serves until terminated. Select a finite connection count
// with -ldflags=-X=main.limit=64 to record normal-exit diagnostics.
var limit = "0"

func main() {
	count := 0
	for i := range len(limit) {
		c := limit[i]
		if c < '0' || c > '9' || count > 1000000 {
			panic("invalid limit")
		}
		count = count*10 + int(c-'0')
	}
	fd := check(nogcio.SocketNonblock())
	defer nogcio.Close(fd)
	check(nogcio.Bind(fd, 0))
	check(nogcio.Listen(fd, 128))
	println(check(nogcio.Port(fd)))
	check(nogcio.Serve(fd, 4, count, 120000, handle))
}
