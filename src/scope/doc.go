// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package scope marks one unit of work, such as one RPC call, one
// WebSocket message or one message from a queue, so that the hybridgc and
// processheap toolchains can serve its short-lived byte buffers from a
// goroutine-local arena and release them together when the work ends.
//
// This is the same arena that net/http uses for each request. Only
// buffers that the compiler proves private to a function are served from
// it. Anything that might outlive the function stays on the ordinary Go
// heap, so marking a unit of work never changes what a program computes.
// Code that opens a goroutine-local arena by hand cannot be written
// safely, which is why the arena is reachable only through [Run].
//
// The package exists only when the program is built with
// GOEXPERIMENT=hybridgc or GOEXPERIMENT=processheap. A library that must
// also build with the standard toolchain can keep the call in a file
// guarded by those build tags:
//
//	//go:build goexperiment.hybridgc || goexperiment.processheap
//
//	package consumer
//
//	import "scope"
//
//	func handle(m Message) { scope.Run(func() { process(m) }) }
//
// and keep a plain version in a file with the opposite constraint:
//
//	//go:build !goexperiment.hybridgc && !goexperiment.processheap
//
//	package consumer
//
//	func handle(m Message) { process(m) }
//
// The arena is available on linux/amd64. On other targets [Run] simply
// calls its function.
package scope
