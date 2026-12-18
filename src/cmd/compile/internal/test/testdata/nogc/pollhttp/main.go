// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command pollhttp is a loopback-only HTTP/1.1 experiment. It accepts a
// single header block per connection. No request bodies or keep-alive.
// Audit modes announce the port as a big-endian uint16 on stdout.
package main

import (
	"encoding/binary"
	"net/http"
	"nogcio"
)

const (
	slots        = 16
	block        = 8192
	auditClients = 40
	largeBytes   = 8 << 20
)

var mode = "serve"

type client struct {
	tag       uint64 // zero means free
	fd        int
	deadline  int
	used      int
	sent      int
	remaining int
	writing   bool
}

func check(n int) int {
	if n < 0 {
		panic("descriptor operation")
	}
	return n
}

// The probe accepts only a GET request line, one nonempty Host field
// and optional ordinary header fields. Reject explicit body framing.
func fieldEqual(key []byte, lower string) bool {
	if len(key) != len(lower) {
		return false
	}
	for i := range len(key) {
		c := key[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lower[i] {
			return false
		}
	}
	return true
}

func request(header []byte) (int, bool) {
	end := 0
	for end < len(header) && header[end] != '\r' {
		end++
	}
	if end < 12 || end+1 >= len(header) || header[end+1] != '\n' ||
		string(header[end-9:end]) != " HTTP/1.1" {
		return http.StatusBadRequest, false
	}
	sp := 0
	for sp < end-9 && header[sp] != ' ' {
		sp++
	}
	if sp == 0 || sp+1 >= end-9 || header[sp+1] != '/' {
		return http.StatusBadRequest, false
	}
	for i := range end - 9 {
		if i != sp && (header[i] <= 32 || header[i] >= 127) {
			return http.StatusBadRequest, false
		}
	}
	target := header[sp+1 : end-9]
	host := false
	for pos := end + 2; pos < len(header)-2; {
		first := pos
		for pos < len(header) && header[pos] != ':' {
			if header[pos] <= 32 || header[pos] >= 127 {
				return http.StatusBadRequest, false
			}
			pos++
		}
		if pos == first || pos == len(header) {
			return http.StatusBadRequest, false
		}
		key := header[first:pos]
		pos++
		nonempty := false
		for pos < len(header) && header[pos] != '\r' {
			if header[pos] < 32 || header[pos] >= 127 {
				return http.StatusBadRequest, false
			}
			if header[pos] != ' ' {
				nonempty = true
			}
			pos++
		}
		if pos+1 >= len(header) || header[pos+1] != '\n' {
			return http.StatusBadRequest, false
		}
		pos += 2
		if fieldEqual(key, "host") {
			if host || !nonempty {
				return http.StatusBadRequest, false
			}
			host = true
		}
		if fieldEqual(key, "transfer-encoding") || fieldEqual(key, "content-length") {
			return http.StatusBadRequest, false
		}
	}
	if !host {
		return http.StatusBadRequest, false
	}
	if string(header[:sp]) != http.MethodGet {
		return http.StatusMethodNotAllowed, false
	}
	if string(target) == "/" || string(target) == "/health" {
		return http.StatusOK, false
	}
	if mode == "audit" && string(target) == "/large" {
		return http.StatusOK, true
	}
	return http.StatusNotFound, false
}

func decimal(dst []byte, n int) int {
	var digits [20]byte
	i := len(digits)
	for {
		i--
		digits[i] = byte(n%10) + '0'
		n /= 10
		if n == 0 {
			return copy(dst, digits[i:])
		}
	}
}

// Use the actual net/http status table. Reuse the input block only
// after parsing has finished and no views of the request are needed.
func (c *client) response(buf []byte, code int, large bool) {
	reason := http.StatusText(code)
	n := copy(buf, "HTTP/1.1 ")
	n += decimal(buf[n:], code)
	buf[n] = ' '
	n++
	n += copy(buf[n:], reason)
	if code == http.StatusMethodNotAllowed {
		n += copy(buf[n:], "\r\nAllow: GET")
	}
	n += copy(buf[n:], "\r\nConnection: close\r\nContent-Type: text/plain\r\nContent-Length: ")
	length := len(reason) + 1
	if large {
		length = largeBytes
	}
	n += decimal(buf[n:], length)
	n += copy(buf[n:], "\r\n\r\n")
	if large {
		c.remaining = length
	} else {
		n += copy(buf[n:], reason)
		buf[n] = '\n'
		n++
	}
	c.used = n
	c.writing = true
}

// One bounded operation per ready descriptor. Keep partial writes and
// unread data in the client's own block until the next level trigger.
func (c *client) step(ep int, buf []byte, events int) bool {
	if events&nogcio.PollError != 0 {
		return false
	}
	if c.writing {
		if events&nogcio.Hangup != 0 {
			return false
		}
		w := nogcio.Send(c.fd, buf[c.sent:c.used])
		if w == nogcio.Again {
			return true
		}
		if w <= 0 {
			return false
		}
		c.sent += w
		if c.sent != c.used {
			return true
		}
		if c.remaining == 0 {
			return false
		}
		// The large response exists only in audit mode to fill the send
		// queue. Fill the entire block before transmitting any of it.
		if c.remaining == largeBytes {
			for i := range buf {
				buf[i] = 'x'
			}
		}
		c.sent = 0
		c.used = min(len(buf), c.remaining)
		c.remaining -= c.used
		return true
	}

	n := nogcio.Read(c.fd, buf[c.used:])
	if n == nogcio.Again {
		return events&nogcio.Hangup == 0
	}
	if n <= 0 {
		return false
	}
	start := c.used
	c.used += n
	for i := max(3, start); i < c.used; i++ {
		if buf[i] == '\n' && buf[i-1] == '\r' && buf[i-2] == '\n' && buf[i-3] == '\r' {
			code, large := request(buf[:i+1])
			c.response(buf, code, large)
			break
		}
	}
	if !c.writing && c.used == len(buf) {
		c.response(buf, http.StatusRequestHeaderFieldsTooLarge, false)
	}
	if c.writing {
		check(nogcio.PollCtl(ep, nogcio.PollMod, c.fd, nogcio.Writable, c.tag))
	}
	return true
}

func cleanup(peers *[slots]client) {
	for i := range peers {
		if peers[i].tag != 0 {
			nogcio.Close(peers[i].fd)
		}
	}
}

//go:noinline
func serve(ep, listener, size int) {
	var peers [slots]client
	defer cleanup(&peers)
	storage := make([]byte, size)
	active, peak := 0, 0
	limit, phaseMS := uint64(0), 30000
	switch mode {
	case "audit":
		limit = auditClients
	case "expiry":
		limit = slots + 1
		phaseMS = 1000
	}
	expired := 0
	var accepted uint64
	listening := false
	for {
		// Absolute deadlines bound both incomplete headers and slow writes.
		// New input cannot continually extend the header deadline.
		now := check(nogcio.MonotonicMillis())
		wait := -1
		for i := range peers {
			c := &peers[i]
			if c.tag == 0 {
				continue
			}
			left := c.deadline - now
			if left <= 0 {
				nogcio.Close(c.fd)
				c.tag = 0
				active--
				expired++
			} else if wait < 0 || left < wait {
				wait = left
			}
		}
		more := limit == 0 || accepted < limit
		if !more && active == 0 {
			break
		}
		want := more && active < slots
		if want != listening {
			if want {
				check(nogcio.PollCtl(ep, nogcio.PollAdd, listener, nogcio.Readable, 0))
			} else {
				check(nogcio.PollCtl(ep, nogcio.PollDel, listener, 0, 0))
			}
			listening = want
		}
		tag, events := nogcio.PollWait(ep, wait)
		if events == 0 || events == nogcio.Interrupted {
			continue
		}
		check(events)
		now = check(nogcio.MonotonicMillis())
		if tag == 0 {
			if events&(nogcio.Hangup|nogcio.PollError) != 0 {
				panic("listener")
			}
			fd := nogcio.AcceptNonblock(listener)
			if fd == nogcio.Again || fd == nogcio.Aborted {
				continue
			}
			check(fd)
			i := 0
			for peers[i].tag != 0 {
				i++
			}
			accepted++
			// A tag is a generation and one-based slot index, never a
			// pointer. A late notification cannot name a new connection.
			id := uint64(1)<<63 | accepted<<8 | uint64(i+1)
			peers[i] = client{tag: id, fd: fd, deadline: now + phaseMS}
			check(nogcio.PollCtl(ep, nogcio.PollAdd, fd, nogcio.Readable, id))
			active++
			peak = max(peak, active)
			continue
		}
		i := int(tag&255) - 1
		if uint(i) >= slots || peers[i].tag != tag {
			continue
		}
		c := &peers[i]
		end := (i + 1) * block
		if now >= c.deadline { // expire it at the top of the loop
			continue
		}
		writing := c.writing
		if !c.step(ep, storage[i*block:end:end], events) {
			nogcio.Close(c.fd)
			c.tag = 0
			active--
		} else if !writing && c.writing {
			c.deadline = now + phaseMS
		}
	}
	println("clients", accepted, "peak", peak, "expired", expired)
}

func main() {
	ep := check(nogcio.PollOpen())
	defer nogcio.Close(ep)
	fd := check(nogcio.SocketNonblock())
	defer nogcio.Close(fd)
	check(nogcio.Bind(fd, 0))
	check(nogcio.Listen(fd, slots))
	port := check(nogcio.Port(fd))
	if mode == "serve" {
		print("http://127.0.0.1:", port, "/\n")
	} else {
		var header [2]byte
		binary.BigEndian.PutUint16(header[:], uint16(port))
		for off := 0; off < len(header); {
			n := nogcio.Write(1, header[off:])
			if n <= 0 {
				panic("port")
			}
			off += n
		}
	}
	serve(ep, fd, slots*block)
}
