// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.nogc

package runtime

import (
	"nogcio"
	_ "unsafe"
)

// The dispatcher owns accepted sockets. Handlers borrow only the current
// connection and never receive the descriptor or an epoll address.
type nogcConnection struct {
	tag                    uint64
	fd, deadline, interest int
	finished, expired      bool
}

var nogcNet nogcNetwork

type nogcNetwork struct {
	handler                                        func()
	ep                                             int
	clients                                        [4]nogcConnection
	accepted, active, peak, reads, writes, expired int
}

// nogcServe is the compiler target for a direct nogcio.Serve call. As in
// the channel scheduler, only g0 dispatches and only one stack is running.
func nogcServe(listener, workers, limit, timeoutMS int, handler func()) int {
	if getg() != &g0 || nogcPipe.worker != nil {
		return -16 // EBUSY
	}
	if workers < 1 || workers > len(nogcNet.clients) || limit < 0 ||
		timeoutMS <= 0 || timeoutMS > 1<<31-1 || !nogcio.Nonblocking(listener) {
		return -22 // EINVAL
	}
	ep := nogcio.PollOpen()
	if ep < 0 {
		return ep
	}
	s := &nogcNet
	s.ep = ep
	s.handler = handler
	defer nogcNetStop()
	nogcPipe.network = true
	nogcLaunch(1, workers, nogcNetWorker)
	listening := false
	for {
		now := nogcio.MonotonicMillis()
		if now < 0 {
			return now
		}
		wait := -1
		for i := range workers {
			c := &s.clients[i]
			if c.tag == 0 {
				continue
			}
			left := c.deadline - now
			if left <= 0 {
				c.expired = true
				nogcNetDispatch(i)
				// Resumption can take time. Recompute the other deadlines.
				wait = 0
			} else if wait < 0 || left < wait {
				wait = left
			}
		}
		more := limit == 0 || s.accepted < limit
		if !more && s.active == 0 {
			return s.accepted
		}
		want := more && s.active < workers
		if want != listening {
			op, events := nogcio.PollDel, 0
			if want {
				op, events = nogcio.PollAdd, nogcio.Readable
			}
			if err := nogcio.PollCtl(ep, op, listener, events, 0); err < 0 {
				return err
			}
			listening = want
		}
		tag, events := nogcio.PollWait(ep, wait)
		if events == 0 || events == nogcio.Interrupted {
			continue
		}
		if events < 0 {
			return events
		}
		if tag != 0 {
			// A stale readiness event must not resume a new owner after
			// close and reuse of a descriptor or a worker stack.
			i := int(tag&7) - 1
			if uint(i) < uint(workers) && s.clients[i].tag == tag {
				nogcNetDispatch(i)
			}
			continue
		}
		if events&(nogcio.Hangup|nogcio.PollError) != 0 {
			return -5 // EIO
		}
		fd := nogcio.AcceptNonblock(listener)
		if fd == nogcio.Again || fd == nogcio.Aborted {
			continue
		}
		if fd < 0 {
			return fd
		}
		i := 0
		for s.clients[i].tag != 0 {
			i++
		}
		s.accepted++
		s.active++
		s.peak = max(s.peak, s.active)
		s.clients[i] = nogcConnection{tag: uint64(s.accepted)<<3 | uint64(i+1), fd: fd}
		now = nogcio.MonotonicMillis()
		if now < 0 {
			return now
		}
		s.clients[i].deadline = now + timeoutMS
		nogcNetDispatch(i)
	}
}

// A handler can suspend inside an ordinary nested function. Do not
// reclaim its stack or its regional buffers until its defers have run.
func nogcNetDispatch(i int) {
	p, s := &nogcPipe, &nogcNet
	w, c := &p.workers[i], &s.clients[i]
	p.current = i
	w.waiting = false
	nogcSwitch(&w.gp)
	if !w.waiting {
		// The trampoline switched back while unwinding a panic.
		nogcPanic()
	}
	if c.finished {
		if c.expired {
			s.expired++
		}
		nogcio.Close(c.fd)
		c.tag = 0
		s.active--
	}
}

// The indirect call is limited to the compiler-checked handler.
// An idle stack can be reused only after the previous invocation returned.
func nogcNetWorker(_ chan []byte) {
	p := &nogcPipe
	for !p.cancel {
		nogcNet.handler()
		nogcNet.clients[p.current].finished = true
		p.workers[p.current].waiting = true
		nogcSwitch(&g0)
	}
}

//go:linkname nogcReceive
func nogcReceive(b []byte) int { return nogcSocketIO(b, nogcio.Readable) }

//go:linkname nogcReply
func nogcReply(b []byte) int { return nogcSocketIO(b, nogcio.Writable) }

func nogcSocketIO(b []byte, interest int) int {
	p, s := &nogcPipe, &nogcNet
	w, c := &p.workers[p.current], &s.clients[p.current]
	if getg() != &w.gp || c.tag == 0 || p.cancel {
		return -107 // ENOTCONN
	}
	for {
		now := nogcio.MonotonicMillis()
		if now < 0 {
			return now
		}
		if c.expired || now >= c.deadline {
			c.expired = true
			return nogcio.TimedOut
		}
		var n int
		if interest == nogcio.Readable {
			n = nogcio.Read(c.fd, b)
		} else {
			n = nogcio.Send(c.fd, b)
		}
		if n != nogcio.Again {
			return n
		}
		if c.interest != interest {
			op := nogcio.PollMod
			if c.interest == 0 {
				op = nogcio.PollAdd
			}
			if err := nogcio.PollCtl(s.ep, op, c.fd, interest, c.tag); err < 0 {
				return err
			}
			c.interest = interest
		}
		if nogcStatsEnabled {
			if interest == nogcio.Readable {
				s.reads++
			} else {
				s.writes++
			}
		}
		w.waiting = true
		nogcSwitch(&g0)
		if p.cancel {
			nogcPanic()
		}
	}
}

// Unwind parked handlers on their own stacks before releasing sockets.
// The listener is borrowed and remains the caller's responsibility.
func nogcNetStop() {
	s := &nogcNet
	nogcStop()
	for i := range s.clients {
		if c := &s.clients[i]; c.tag != 0 {
			nogcio.Close(c.fd)
		}
	}
	nogcio.Close(s.ep)
	if nogcStatsEnabled {
		print("net accepted=", s.accepted, " peak=", s.peak, " reads=", s.reads, " writes=", s.writes, " expired=", s.expired, "\n")
	}
	nogcNet = nogcNetwork{}
	nogcPipe = nogcPipeline{}
}
