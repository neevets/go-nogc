// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.nogc

package runtime

import "unsafe"

// Only one stack executes at a time. A message owns the complete backing
// token, even though its slice header exposes just the requested length.
type nogcMessage struct {
	data  []byte
	token [3]int
}

type nogcPipeline struct {
	worker                        func(chan []byte)
	queue                         [64]nogcMessage
	out, in                       nogcMessage
	capacity, head, used          int
	closed, waiting, done, cancel bool
	sent, received, runs, high    uint64
}

var nogcPipe nogcPipeline
var nogcWorkerG g
var nogcWorkerStack [256 << 10]byte

//go:noescape
func nogcSwitch(to *g)

// nogcLaunch registers one statically checked function. The worker first
// runs when a batch fills or close requests a final drain. Neither stack
// can move and neither stack is visible to an ordinary Go scheduler.
func nogcLaunch(capacity int, worker func(chan []byte)) {
	p := &nogcPipe
	if p.worker != nil || capacity < 1 || capacity > len(p.queue) {
		panic("nogc: invalid pipeline")
	}
	p.worker = worker
	p.capacity = capacity
	gp := &nogcWorkerG
	gp.m = &m0
	gp.goid = 1
	gp.stack.lo = uintptr(unsafe.Pointer(&nogcWorkerStack[0]))
	gp.stack.hi = gp.stack.lo + uintptr(len(nogcWorkerStack))
	gp.stackguard0 = gp.stack.lo + 4096
	gp.stackguard1 = gp.stackguard0
}

// This is the only worker call. The compiler verifies the static target
// and erases the channel parameter's sole use before escape analysis.
func nogcRunWorker() {
	defer nogcWorkerExit()
	nogcPipe.worker(nil)
	nogcPipe.done = true
}

func nogcWorkerExit() {
	// This is the last stack defer on both normal and panic paths.
	// An unwound worker has neither set done nor parked at a receive.
	nogcSwitch(&g0)
	exit(73)
}

func nogcResume() {
	p := &nogcPipe
	p.waiting = false
	if nogcStatsEnabled {
		p.runs++
	}
	nogcSwitch(&nogcWorkerG)
	if !p.done && !p.waiting {
		nogcPanic()
	}
	if p.done && (!p.closed || p.used != 0) {
		panic("nogc: unfinished pipeline")
	}
}

// nogcProduce keeps the token with the sender until the send commits.
// A panic between allocation and send leaves it for nogcStop.
func nogcProduce(n int) []byte {
	p := &nogcPipe
	if p.closed || p.out.data != nil {
		panic("nogc: send state")
	}
	data := nogcRegionSliceOS(n, n, &p.out.token)
	s := slice{array: data, len: n, cap: n}
	p.out.data = *(*[]byte)(unsafe.Pointer(&s))
	return p.out.data
}

func nogcSend(b []byte) {
	p := &nogcPipe
	if p.closed || p.used >= p.capacity || b == nil || unsafe.SliceData(b) != unsafe.SliceData(p.out.data) ||
		len(b) != len(p.out.data) || cap(b) != cap(p.out.data) {
		panic("nogc: invalid move")
	}
	tail := p.head + p.used
	if tail >= p.capacity {
		tail -= p.capacity
	}
	p.queue[tail] = p.out
	p.out = nogcMessage{}
	p.used++
	if nogcStatsEnabled {
		p.sent++
		p.high = max(p.high, uint64(p.used))
	}
	if p.used == p.capacity {
		nogcResume()
	}
}

// Each range iteration ends before this call, including the last one.
// Clear the old owner before parking or moving the next queue entry.
func nogcNext() bool {
	if getg() != &nogcWorkerG {
		panic("nogc: invalid receiver")
	}
	p := &nogcPipe
	nogcRegionReleaseOS(&p.in.token)
	p.in.data = nil
	for p.used == 0 {
		if p.closed {
			return false
		}
		p.waiting = true
		nogcSwitch(&g0)
		if p.cancel {
			nogcPanic()
		}
	}
	p.in = p.queue[p.head]
	p.queue[p.head] = nogcMessage{}
	p.head++
	if p.head == p.capacity {
		p.head = 0
	}
	p.used--
	if nogcStatsEnabled {
		p.received++
	}
	return true
}

func nogcCurrent() []byte { return nogcPipe.in.data }

func nogcClose() {
	p := &nogcPipe
	p.closed = true
	nogcResume()
	if !p.done || p.used != 0 || p.in.data != nil || p.out.data != nil {
		panic("nogc: incomplete drain")
	}
}

// Installed before launch. A producer panic wakes a parked worker to
// unwind its own stack. A worker panic instead returns to nogcResume,
// which unwinds the producer. Release only tokens that still have owners.
func nogcStop() {
	p := &nogcPipe
	if p.waiting {
		p.cancel = true
		p.waiting = false
		nogcSwitch(&nogcWorkerG)
	}
	nogcRegionReleaseOS(&p.in.token)
	nogcRegionReleaseOS(&p.out.token)
	p.in.data = nil
	p.out.data = nil
	for i := range p.queue {
		nogcRegionReleaseOS(&p.queue[i].token)
		p.queue[i].data = nil
	}
	if nogcStatsEnabled {
		print("pipeline sent=", p.sent, " received=", p.received, " runs=", p.runs, " high=", p.high, "\n")
	}
}
