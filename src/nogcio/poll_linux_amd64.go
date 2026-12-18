// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.nogc

package nogcio

import (
	"internal/runtime/syscall/linux"
	"unsafe"
)

const (
	nonblock = 0x800 // SOCK_NONBLOCK on Linux/amd64

	// Nonblocking operations return negative errno values.
	Again       = -11
	Interrupted = -eintr
	Aborted     = -103

	PollAdd = linux.EPOLL_CTL_ADD
	PollMod = linux.EPOLL_CTL_MOD
	PollDel = linux.EPOLL_CTL_DEL

	// PollCtl accepts level-triggered read and write interest only.
	// PollWait can also report errors and hangups without registration.
	Readable  = linux.EPOLLIN
	Writable  = linux.EPOLLOUT
	Hangup    = linux.EPOLLHUP
	PollError = linux.EPOLLERR
)

// SocketNonblock opens a nonblocking, close-on-exec IPv4 TCP socket.
//
//go:noinline
func SocketNonblock() int {
	fd, _, e := linux.Syscall6(socket, afInet, stream|cloexec|nonblock, 0, 0, 0, 0)
	if e != 0 {
		return -int(e)
	}
	return int(fd)
}

// AcceptNonblock returns a nonblocking client. The listener must itself
// be nonblocking to return Again when the accept queue is empty.
//
//go:noinline
func AcceptNonblock(fd int) int {
	for {
		client, _, e := linux.Syscall6(accept4, uintptr(fd), 0, 0, cloexec|nonblock, 0, 0)
		if e == 0 {
			return int(client)
		}
		if e != eintr {
			return -int(e)
		}
	}
}

// PollOpen creates an epoll descriptor. Release it with Close.
//
//go:noinline
func PollOpen() int {
	fd, _, e := linux.Syscall6(linux.SYS_EPOLL_CREATE1, linux.EPOLL_CLOEXEC, 0, 0, 0, 0, 0)
	if e != 0 {
		return -int(e)
	}
	return int(fd)
}

// PollCtl adds, updates or removes an interest. The kernel copies the
// tag by value. Use a generation in the tag when recycling client slots.
// PollDel requires zero events and ignores tag.
//
//go:noinline
func PollCtl(epfd, op, fd, events int, tag uint64) int {
	switch op {
	case PollAdd, PollMod:
		if events == 0 || events & ^(Readable|Writable) != 0 {
			return -einval
		}
	case PollDel:
		if events != 0 {
			return -einval
		}
	default:
		return -einval
	}
	var ev linux.EpollEvent
	ev.Events = uint32(events)
	// Linux/amd64 packs the 64-bit data field at byte offset four.
	for i := range ev.Data {
		ev.Data[i] = byte(tag >> (8 * i))
	}
	_, _, e := linux.Syscall6(linux.SYS_EPOLL_CTL, uintptr(epfd), uintptr(op), uintptr(fd), uintptr(unsafe.Pointer(&ev)), 0, 0)
	return -int(e)
}

// PollWait returns one tag and its event mask. Zero events indicates a
// timeout. A negative result is an errno, including Interrupted. Returning
// EINTR lets callers decide how much of a finite timeout remains.
// Specify -1 to wait indefinitely or 0 to poll without waiting.
//
//go:noinline
func PollWait(epfd, timeoutMS int) (tag uint64, events int) {
	if timeoutMS < -1 || timeoutMS > 1<<31-1 {
		return 0, -einval
	}
	var ev linux.EpollEvent
	n, _, e := linux.Syscall6(linux.SYS_EPOLL_PWAIT, uintptr(epfd), uintptr(unsafe.Pointer(&ev)), 1, uintptr(timeoutMS), 0, 0)
	if e != 0 {
		return 0, -int(e)
	}
	if n == 0 {
		return 0, 0
	}
	for i, b := range ev.Data {
		tag |= uint64(b) << (8 * i)
	}
	return tag, int(ev.Events)
}

// MonotonicMillis returns milliseconds on the Linux monotonic clock.
// Use differences for deadlines. A negative result is an errno.
//
//go:noinline
func MonotonicMillis() int {
	const (
		clockGettime = 228 // SYS_CLOCK_GETTIME on Linux/amd64
		monotonic    = 1
	)
	var ts [2]int64
	_, _, e := linux.Syscall6(clockGettime, monotonic, uintptr(unsafe.Pointer(&ts)), 0, 0, 0, 0)
	if e != 0 {
		return -int(e)
	}
	return int(ts[0]*1000 + ts[1]/1000000)
}
