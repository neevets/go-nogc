// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import "nogcio"

func main() {
	ep := nogcio.PollOpen()
	if ep < 0 {
		panic("epoll")
	}
	defer nogcio.Close(ep)
	fd := nogcio.SocketNonblock()
	if fd < 0 {
		panic("socket")
	}
	defer nogcio.Close(fd)
	if nogcio.Bind(fd, 0) != 0 || nogcio.Listen(fd, 1) != 0 || nogcio.AcceptNonblock(fd) != nogcio.Again {
		panic("empty accept queue")
	}
	if nogcio.PollCtl(ep, nogcio.PollAdd, fd, nogcio.Readable, 42) != 0 {
		panic("add")
	}
	if nogcio.PollCtl(ep, nogcio.PollAdd, fd, nogcio.Readable, 43) >= 0 {
		panic("duplicate")
	}
	if nogcio.PollCtl(ep, nogcio.PollMod, fd, 0, 44) >= 0 ||
		nogcio.PollCtl(ep, nogcio.PollMod, fd, nogcio.Hangup, 45) >= 0 ||
		nogcio.PollCtl(ep, nogcio.PollDel, fd, nogcio.Readable, 0) >= 0 ||
		nogcio.PollCtl(ep, 99, fd, nogcio.Readable, 0) >= 0 {
		panic("invalid interests")
	}
	start := nogcio.MonotonicMillis()
	if tag, events := nogcio.PollWait(ep, 0); tag != 0 || events != 0 {
		panic("poll")
	}
	if _, events := nogcio.PollWait(ep, -2); events >= 0 {
		panic("negative time")
	}
	if _, events := nogcio.PollWait(ep, 1<<31); events >= 0 {
		panic("truncated time")
	}
	if nogcio.MonotonicMillis() < start || start < 0 {
		panic("clock")
	}
	if nogcio.PollCtl(ep, nogcio.PollDel, fd, 0, 0) != 0 {
		panic("delete")
	}
	if nogcio.PollCtl(ep, nogcio.PollMod, fd, nogcio.Readable, 0) >= 0 {
		panic("removed fd")
	}
}
