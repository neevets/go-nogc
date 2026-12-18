// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import "nogcio"

func handle() { panic("unexpected handler") }

func main() {
	var b [1]byte
	if nogcio.Receive(b[:]) != -107 || nogcio.Reply(b[:]) != -107 {
		panic("missing worker")
	}
	blocking := nogcio.Socket()
	defer nogcio.Close(blocking)
	fd := nogcio.SocketNonblock()
	defer nogcio.Close(fd)
	if blocking < 0 || fd < 0 || nogcio.Serve(blocking, 1, 1, 1, handle) != -22 ||
		nogcio.Serve(fd, 0, 1, 1, handle) != -22 || nogcio.Serve(fd, 5, 1, 1, handle) != -22 ||
		nogcio.Serve(fd, 1, -1, 1, handle) != -22 || nogcio.Serve(fd, 1, 1, 0, handle) != -22 ||
		nogcio.Serve(fd, 1, 1, 1<<31, handle) != -22 {
		panic("invalid server")
	}
}
