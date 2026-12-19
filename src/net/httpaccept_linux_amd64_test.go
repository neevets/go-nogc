// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build httpownershiptest && (goexperiment.processheap || goexperiment.hybridgc || race)

package net

import (
	"errors"
	"io"
	"os"
	"syscall"
	"testing"
	"time"
)

func TestHTTPAcceptTCP(t *testing.T) {
	for _, network := range []string{"tcp4", "tcp6"} {
		t.Run(network, func(t *testing.T) {
			addr := "127.0.0.1:0"
			if network == "tcp6" {
				if !supportsIPv6() {
					t.Skip("IPv6 unavailable")
				}
				addr = "[::1]:0"
			}
			l, err := Listen(network, addr)
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			ln := l.(*TCPListener)
			var spare *TCPConn
			for i := range 32 {
				client, err := DialTimeout(network, l.Addr().String(), 5*time.Second)
				if err != nil {
					t.Fatal(err)
				}
				if err := ln.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
					t.Fatal(err)
				}
				c, err := httpAcceptTCP(ln, spare)
				if err != nil {
					client.Close()
					t.Fatal(err)
				}
				if spare != nil && c != spare {
					t.Fatal("no TCP storage reuse")
				}
				if c.RemoteAddr().String() != client.LocalAddr().String() || c.LocalAddr().String() != client.RemoteAddr().String() {
					t.Fatalf("wrong addresses at accept %d", i)
				}
				fd := uintptr(c.fd.pfd.Sysfd)
				flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, fd, syscall.F_GETFL, 0)
				if errno != 0 || flags&syscall.O_NONBLOCK == 0 {
					t.Fatal("missing O_NONBLOCK")
				}
				flags, _, errno = syscall.Syscall(syscall.SYS_FCNTL, fd, syscall.F_GETFD, 0)
				if errno != 0 || flags&syscall.FD_CLOEXEC == 0 {
					t.Fatal("missing FD_CLOEXEC")
				}
				if _, err := client.Write([]byte{byte(i)}); err != nil {
					t.Fatal(err)
				}
				client.Close()
				var b [1]byte
				if _, err := io.ReadFull(c, b[:]); err != nil || b[0] != byte(i) {
					t.Fatalf("stale deadline or wrong data at accept %d, got %d err=%v", i, b[0], err)
				}
				if err := c.SetDeadline(time.Now().Add(-time.Second)); err != nil {
					t.Fatal(err)
				}
				if err := c.Close(); err != nil {
					t.Fatal(err)
				}
				if c.fd.pfd.Sysfd != -1 {
					t.Fatal("accepted descriptor still open")
				}
				spare = c
			}
			if err := ln.SetDeadline(time.Now().Add(10 * time.Millisecond)); err != nil {
				t.Fatal(err)
			}
			if c, err := httpAcceptTCP(ln, spare); c != nil || !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("expected listener deadline, got %v", err)
			}
			if err := ln.Close(); err != nil {
				t.Fatal(err)
			}
			if c, err := httpAcceptTCP(ln, spare); c != nil || !errors.Is(err, ErrClosed) {
				t.Fatalf("expected closed listener, got %v", err)
			}
		})
	}
}
