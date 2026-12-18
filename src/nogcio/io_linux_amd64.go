// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.nogc

// Package nogcio provides descriptor I/O for standalone Linux/amd64.
// Failures return a negative Linux errno. Calls neither retain Go pointers
// nor enter a scheduler. Keep the system call sites visible to the linker.
package nogcio

import (
	"internal/runtime/syscall/linux"
	"unsafe"
)

// Linux amd64 syscall numbers and socket flags.
const (
	read        = 0
	write       = 1
	closeFD     = 3
	socket      = 41
	sendto      = 44
	bind        = 49
	listen      = 50
	getsockname = 51
	accept4     = 288
	afInet      = 2
	stream      = 1
	cloexec     = 0x80000
	noSignal    = 0x4000
	eintr       = 4
	einval      = 22
)

// Read reads at most len(p) bytes. Zero denotes EOF for a nonempty buffer.
//
//go:noinline
func Read(fd int, p []byte) int {
	for {
		n, _, e := linux.Syscall6(read, uintptr(fd), uintptr(unsafe.Pointer(unsafe.SliceData(p))), uintptr(len(p)), 0, 0, 0)
		if e == 0 {
			return int(n)
		}
		if e != eintr {
			return -int(e)
		}
	}
}

// Write performs one potentially short write. Use Send on TCP sockets.
//
//go:noinline
func Write(fd int, p []byte) int {
	for {
		n, _, e := linux.Syscall6(write, uintptr(fd), uintptr(unsafe.Pointer(unsafe.SliceData(p))), uintptr(len(p)), 0, 0, 0)
		if e == 0 {
			return int(n)
		}
		if e != eintr {
			return -int(e)
		}
	}
}

// Send writes to a connected socket without raising SIGPIPE.
//
//go:noinline
func Send(fd int, p []byte) int {
	for {
		n, _, e := linux.Syscall6(sendto, uintptr(fd), uintptr(unsafe.Pointer(unsafe.SliceData(p))), uintptr(len(p)), noSignal, 0, 0)
		if e == 0 {
			return int(n)
		}
		if e != eintr {
			return -int(e)
		}
	}
}

// Socket opens a blocking close-on-exec IPv4 TCP socket.
//
//go:noinline
func Socket() int {
	fd, _, e := linux.Syscall6(socket, afInet, stream|cloexec, 0, 0, 0, 0)
	if e != 0 {
		return -int(e)
	}
	return int(fd)
}

// Bind binds to 127.0.0.1. Port zero requests an ephemeral port.
//
//go:noinline
func Bind(fd, port int) int {
	if uint(port) > 65535 {
		return -einval
	}
	// sockaddr_in uses native byte order for the family and network
	// byte order for the port and IPv4 address.
	addr := [16]byte{afInet, 0, byte(port >> 8), byte(port), 127, 0, 0, 1}
	_, _, e := linux.Syscall6(bind, uintptr(fd), uintptr(unsafe.Pointer(&addr)), unsafe.Sizeof(addr), 0, 0, 0)
	return -int(e)
}

// Port returns the IPv4 socket's local port.
//
//go:noinline
func Port(fd int) int {
	var addr [16]byte
	size := uint32(len(addr))
	_, _, e := linux.Syscall6(getsockname, uintptr(fd), uintptr(unsafe.Pointer(&addr)), uintptr(unsafe.Pointer(&size)), 0, 0, 0)
	if e != 0 {
		return -int(e)
	}
	if size != 16 || addr[0] != afInet || addr[1] != 0 {
		return -einval
	}
	return int(addr[2])<<8 | int(addr[3])
}

// Listen starts accepting connections with the requested backlog.
//
//go:noinline
func Listen(fd, backlog int) int {
	if uint(backlog) > 1<<31-1 {
		return -einval
	}
	_, _, e := linux.Syscall6(listen, uintptr(fd), uintptr(backlog), 0, 0, 0, 0)
	return -int(e)
}

// Accept returns a blocking close-on-exec client descriptor.
//
//go:noinline
func Accept(fd int) int {
	for {
		client, _, e := linux.Syscall6(accept4, uintptr(fd), 0, 0, cloexec, 0, 0)
		if e == 0 {
			return int(client)
		}
		if e != eintr {
			return -int(e)
		}
	}
}

// Close closes a descriptor once. Never retry close after EINTR on Linux.
//
//go:noinline
func Close(fd int) int {
	_, _, e := linux.Syscall6(closeFD, uintptr(fd), 0, 0, 0, 0, 0)
	return -int(e)
}
