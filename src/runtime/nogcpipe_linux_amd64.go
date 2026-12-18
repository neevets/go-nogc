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

// Each worker has a separate g, stack, defer chain and receive token.
// Channel workers park between deliveries. Network workers can also
// park while their handler waits for a descriptor.
type nogcConsumer struct {
	gp            g
	in            nogcMessage
	stackToken    [3]int
	waiting, done bool
}

type nogcPipeline struct {
	worker                     func(chan []byte)
	workers                    [4]nogcConsumer
	count, current, next       int
	queue                      [64]nogcMessage
	out                        nogcMessage
	capacity, head, used       int
	closed, cancel, network    bool
	sent, received, runs, high uint64
}

var nogcPipe nogcPipeline
var nogcWorkerStack [256 << 10]byte

//go:noescape
func nogcSwitch(to *g)

// nogcLaunch registers a statically checked function. Keep the original
// static stack for the first worker. Extra stacks are uncached mappings
// and are released only after the producer has regained control.
func nogcLaunch(capacity, count int, worker func(chan []byte)) {
	p := &nogcPipe
	if p.worker != nil || capacity < 1 || capacity > len(p.queue) || count < 1 || count > len(p.workers) {
		panic("nogc: invalid pipeline")
	}
	p.worker = worker
	p.capacity = capacity
	p.count = count
	const size = len(nogcWorkerStack)
	for i := range count {
		w := &p.workers[i]
		stack := unsafe.Pointer(&nogcWorkerStack[0])
		if i != 0 {
			stack = nogcRegionSliceOS(size, size, &w.stackToken)
		}
		gp := &w.gp
		gp.m = &m0
		gp.goid = uint64(i + 1)
		gp.stack.lo = uintptr(stack)
		gp.stack.hi = gp.stack.lo + uintptr(size)
		gp.stackguard0 = gp.stack.lo + 4096
		gp.stackguard1 = gp.stackguard0
	}
}

// This is the only worker call. The compiler verifies the static target
// and erases the channel parameter's sole use before escape analysis.
func nogcRunWorker() {
	defer nogcWorkerExit()
	nogcPipe.worker(nil)
	nogcPipe.workers[nogcPipe.current].done = true
}

func nogcWorkerExit() {
	// This is the last stack defer on both normal and panic paths.
	// An unwound worker has neither set done nor parked at a receive.
	nogcSwitch(&g0)
	exit(73)
}

func nogcResume() {
	p := &nogcPipe
	p.current = p.next
	p.next++
	if p.next == p.count {
		p.next = 0
	}
	w := &p.workers[p.current]
	if w.done {
		panic("nogc: resumed completed worker")
	}
	w.waiting = false
	if nogcStatsEnabled {
		p.runs++
	}
	nogcSwitch(&w.gp)
	if !w.done && !w.waiting {
		nogcPanic()
	}
	if w.done && (!p.closed || p.used != 0) {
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
		for p.used != 0 {
			nogcResume()
		}
	}
}

// Each range iteration ends before this call, including the last one.
// Clear the old owner before parking or moving the next queue entry.
func nogcNext() bool {
	p := &nogcPipe
	w := &p.workers[p.current]
	if getg() != &w.gp {
		panic("nogc: invalid receiver")
	}
	// Preserve batching with a single consumer. Otherwise return to
	// the dispatcher after exactly one message, even for an empty slice.
	yield := p.count > 1 && w.in.data != nil
	nogcRegionReleaseOS(&w.in.token)
	w.in.data = nil
	for yield || p.used == 0 {
		if !yield && p.closed {
			return false
		}
		w.waiting = true
		nogcSwitch(&g0)
		if p.cancel {
			nogcPanic()
		}
		yield = false
	}
	w.in = p.queue[p.head]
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

func nogcCurrent() []byte { return nogcPipe.workers[nogcPipe.current].in.data }

func nogcClose() {
	p := &nogcPipe
	p.closed = true
	// A single worker drains the final batch on its last resume. For a
	// group, finish delivering the batch before joining each stack once.
	if p.count > 1 {
		for p.used != 0 {
			nogcResume()
		}
	}
	for range p.count {
		nogcResume()
		w := &p.workers[p.current]
		if !w.done || w.in.data != nil {
			panic("nogc: incomplete join")
		}
	}
	if p.used != 0 || p.out.data != nil {
		panic("nogc: incomplete drain")
	}
}

// A producer or worker panic cancels every parked consumer. Resume each
// one on its own stack to run its defers. Never free a running stack.
func nogcStop() {
	p := &nogcPipe
	p.cancel = true
	for i := range p.count {
		w := &p.workers[i]
		if w.waiting {
			p.current = i
			w.waiting = false
			nogcSwitch(&w.gp)
		}
		nogcRegionReleaseOS(&w.in.token)
		w.in.data = nil
		nogcRegionReleaseOS(&w.stackToken)
	}
	nogcRegionReleaseOS(&p.out.token)
	p.out.data = nil
	for i := range p.queue {
		nogcRegionReleaseOS(&p.queue[i].token)
		p.queue[i].data = nil
	}
	if nogcStatsEnabled && !p.network {
		print("pipeline sent=", p.sent, " received=", p.received, " runs=", p.runs, " high=", p.high, "\n")
	}
}
