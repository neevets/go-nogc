// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.processheap || goexperiment.hybridgc || (race && httpownershiptest)

package net

import (
	"internal/poll"
	"math/bits"
	"syscall"
	_ "unsafe"
)

// httpAcceptTCP is private to net/http. Only a native TCP listener can
// supply a connection whose whole lifetime is controlled by the server.
// A spare is exclusively owned, closed and unregistered from the poller.
// Never recycle a numeric descriptor. Accept returns a new one each time.
//
//go:linkname httpAcceptTCP
func httpAcceptTCP(l *TCPListener, spare *TCPConn) (*TCPConn, error) {
	if spare == nil {
		return l.AcceptTCP()
	}
	fd := spare.fd
	if fd.pfd.Sysfd != -1 {
		panic("net: attempted to reuse a live HTTP socket")
	}
	localAddr, _ := fd.laddr.(*TCPAddr)
	peerAddr, _ := fd.raddr.(*TCPAddr)
	var d int
	var call string
	var err error
	var local, peer Addr
	if l.fd.family == syscall.AF_INET && localAddr != nil && peerAddr != nil &&
		len(localAddr.IP) == IPv4len && len(peerAddr.IP) == IPv4len {
		d, local, peer, call, err = l.acceptPrivate4(localAddr, peerAddr)
	} else {
		var sa syscall.Sockaddr
		d, sa, call, err = l.fd.pfd.Accept()
		if err == nil {
			la, _ := syscall.Getsockname(d)
			local, peer = sockaddrToTCP(la), sockaddrToTCP(sa)
		}
	}
	if err != nil {
		if call != "" {
			err = wrapSyscallError(call, err)
		}
		return nil, &OpError{Op: "accept", Net: l.fd.net, Addr: l.fd.laddr, Err: err}
	}
	*fd = netFD{
		pfd:    poll.FD{Sysfd: d, IsStream: true, ZeroReadIsEOF: true},
		family: l.fd.family, sotype: l.fd.sotype, net: l.fd.net,
	}
	if err := fd.init(); err != nil {
		fd.Close()
		return nil, &OpError{Op: "accept", Net: l.fd.net, Addr: l.fd.laddr, Err: err}
	}
	fd.setAddr(local, peer)
	spare.initTCP(l.lc.KeepAlive, l.lc.KeepAliveConfig, testPreHookSetKeepAlive, testHookSetKeepAlive)
	return spare, nil
}

//go:linkname httpAccept4 syscall.httpAccept4
func httpAccept4(int) (int, syscall.RawSockaddrInet4, syscall.RawSockaddrInet4, error)

// RawRead supplies the listener lock, poll preparation and EAGAIN
// wait used by poll.FD.Accept. Do not retry after accepting a socket.
func (l *TCPListener) acceptPrivate4(local, peer *TCPAddr) (int, Addr, Addr, string, error) {
	var d int
	var remote, here syscall.RawSockaddrInet4
	var acceptErr error
	err := l.fd.pfd.RawRead(func(s uintptr) bool {
		for {
			d, remote, here, acceptErr = httpAccept4(int(s))
			switch acceptErr {
			case syscall.EINTR, syscall.ECONNABORTED:
				continue
			case syscall.EAGAIN:
				return false
			}
			return true
		}
	})
	if err != nil {
		return -1, nil, nil, "", err
	}
	if acceptErr != nil {
		return -1, nil, nil, "accept4", acceptErr
	}
	setHTTPAddr4(peer, remote)
	if here.Family == 0 {
		return d, nil, peer, "", nil
	}
	setHTTPAddr4(local, here)
	return d, local, peer, "", nil
}

func setHTTPAddr4(dst *TCPAddr, src syscall.RawSockaddrInet4) {
	copy(dst.IP, src.Addr[:])
	dst.Port = int(bits.ReverseBytes16(src.Port))
	dst.Zone = ""
}
