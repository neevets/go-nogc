// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build (!goexperiment.processheap && !goexperiment.hybridgc && (!race || !httpownershiptest)) || !linux || !amd64

package http

import (
	"context"
	"net"
)

type connLifetime struct{}

func (*conn) launchPrivate(context.Context)     { panic("unreachable") }
func (*conn) privateRemoteAddr(net.Addr) string { panic("unreachable") }

func (*Server) privateListener(net.Listener) *net.TCPListener       { return nil }
func (*Server) acceptPrivate(*net.TCPListener) (*conn, error)       { panic("unreachable") }
func (*conn) privateTCP() bool                                      { return false }
func (*conn) connectionContext(ctx context.Context) context.Context { return ctx }
func (*conn) recyclePrivate()                                       {}

const useRequestSlots = false

func setPrivateHeader(Header, string, string) bool { return false }

type requestSlots struct{}
type requestSlotCache struct{}

func (*conn) releaseRequestSlot() {}

func (*requestSlots) postponed() bool { return false }

func (*requestSlots) deferWatch(*conn, *Request) bool { return false }

func (*requestSlots) take(*Server) *requestSlot { return nil }
func (*requestSlots) serve(*Server, *response)  {}
func (*requestSlots) finish()                   {}
