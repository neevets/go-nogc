// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.nogc

package nogcio

import (
	"internal/runtime/syscall/linux"
	_ "unsafe"
)

// TimedOut is returned when the absolute connection deadline expires.
const TimedOut = -110

// Nonblocking reports whether fd has O_NONBLOCK set.
//
//go:noinline
func Nonblocking(fd int) bool {
	const getfl = 3
	flags, _, e := linux.Syscall6(linux.SYS_FCNTL, uintptr(fd), getfl, 0, 0, 0, 0)
	return e == 0 && flags&nonblock != 0
}

// Serve borrows a nonblocking listening socket. It runs a named handler
// once per connection on one of 1..4 cooperative stacks. The handler uses
// Receive and Reply, and the scheduler closes the client on return.
// limit is the number of connections to serve, or zero to run indefinitely.
// timeoutMS bounds I/O from acceptance. Serve returns a count or -errno.
// Only direct calls are lowered by the standalone compiler.
//
//go:linkname Serve
func Serve(listener, workers, limit, timeoutMS int, handler func()) int

// Receive reads from the active connection, parking only this handler on
// EAGAIN. Zero is EOF for nonempty buffers. Errors are negative errno.
//
//go:noescape
//go:linkname Receive runtime.nogcReceive
func Receive(b []byte) int

// Reply sends to the active connection with MSG_NOSIGNAL. A successful
// write may be short. Like Receive, it does not retain b.
//
//go:noescape
//go:linkname Reply runtime.nogcReply
func Reply(b []byte) int
