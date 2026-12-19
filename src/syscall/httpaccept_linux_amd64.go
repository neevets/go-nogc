// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.processheap || goexperiment.hybridgc || (race && httpownershiptest)

package syscall

import "unsafe"

// httpAccept4 returns addresses by value for a native IPv4 HTTP listener.
// The caller holds the listener's poll read lock and handles retries.
// As in netFD.accept, a missing local address is not an accept failure.
//
//go:linkname httpAccept4
func httpAccept4(s int) (fd int, peer, local RawSockaddrInet4, err error) {
	var raw RawSockaddrAny
	n := _Socklen(SizeofSockaddrAny)
	fd, err = accept4(s, &raw, &n, SOCK_NONBLOCK|SOCK_CLOEXEC)
	if err != nil {
		return
	}
	if n != SizeofSockaddrInet4 || raw.Addr.Family != AF_INET {
		Close(fd)
		fd, err = -1, EAFNOSUPPORT
		return
	}
	peer = *(*RawSockaddrInet4)(unsafe.Pointer(&raw))
	n = SizeofSockaddrAny
	if getsockname(fd, &raw, &n) == nil && n == SizeofSockaddrInet4 && raw.Addr.Family == AF_INET {
		local = *(*RawSockaddrInet4)(unsafe.Pointer(&raw))
	}
	return
}
