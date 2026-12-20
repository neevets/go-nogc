// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.processheap || goexperiment.hybridgc || (race && httpownershiptest)

package http

import (
	"context"
	"net"
	"sync/atomic"
	"unsafe"
)

//go:linkname httpAcceptTCP net.httpAcceptTCP
func httpAcceptTCP(*net.TCPListener, *net.TCPConn) (*net.TCPConn, error)

type connLifetime struct{ owner *privateTCP }

// One owner covers every request on a connection. A single fallback
// creates ctx and permanently disqualifies the whole connection. Later
// requests can still reuse their own independent request slots.
type privateTCP struct {
	c             conn
	reader        connReader
	tcp           *net.TCPConn
	ctx           context.Context
	earlyCancel   context.CancelFunc
	canceled      atomic.Bool
	complete      bool
	publishedText bool
	remote        [22]byte
	parent        context.Context
	run           func()
}

func (s *Server) privateListener(l net.Listener) *net.TCPListener {
	tcp, ok := l.(*net.TCPListener)
	if !ok || debugServerConnections || s.BaseContext != nil || s.ConnContext != nil || s.ConnState != nil ||
		s.protocols().UnencryptedHTTP2() || !s.protocols().HTTP1() {
		return nil
	}
	switch h := s.Handler.(type) {
	case nil, *ServeMux:
		return tcp
	case HandlerFunc:
		if private, _ := handlerProof(h); private {
			return tcp
		}
	}
	return nil
}

func (s *Server) acceptPrivate(l *net.TCPListener) (*conn, error) {
	p := &s.idleRequests
	p.mu.Lock()
	var a *privateTCP
	if n := len(p.conns); n > 0 {
		a = p.conns[n-1]
		p.conns[n-1] = nil
		p.conns = p.conns[:n-1]
	}
	p.mu.Unlock()
	var spare *net.TCPConn
	if a != nil {
		spare = a.tcp
	}
	tcp, err := httpAcceptTCP(l, spare)
	if err != nil {
		return nil, err
	}
	if a == nil {
		a = &privateTCP{tcp: tcp}
		// A private POST's EOF watcher and response writer can both
		// encounter a disconnect before a context is needed.
		a.earlyCancel = a.cancelEarly
		a.run = a.serve
	} else if slotStats {
		connHandoffs.Add(1)
	}
	a.c = conn{server: s, rwc: tcp, r: &a.reader, cancelCtx: a.earlyCancel, lifetime: connLifetime{owner: a}}
	a.reader = connReader{conn: &a.c, rwc: tcp}
	return &a.c, nil
}

// Bind the entry point once. The goroutine only reads parent before
// entering serve, which may hand the owner to the next connection.
func (a *privateTCP) serve() { a.c.serve(a.parent) }

func (c *conn) launchPrivate(ctx context.Context) {
	a := c.lifetime.owner
	a.parent = ctx
	go a.run()
}

func (c *conn) privateRemoteAddr(addr net.Addr) string {
	if tcp, ok := addr.(*net.TCPAddr); ok && len(tcp.IP) == net.IPv4len && tcp.Zone == "" {
		b := tcp.AddrPort().AppendTo(c.lifetime.owner.remote[:0])
		// The connection can only be reused if every handler also
		// proved that none of its input strings are published.
		return unsafe.String(unsafe.SliceData(b), len(b))
	}
	return addr.String()
}

func (a *privateTCP) cancelEarly() { a.canceled.Store(true) }

func (c *conn) privateTCP() bool { return c.lifetime.owner != nil }

// Install the normal parent before exposing a request to an unproven
// handler. The previous request has already joined its EOF watcher.
// No current or future handler may inherit the provisional context.
func (c *conn) connectionContext(parent context.Context) context.Context {
	a := c.lifetime.owner
	if a == nil {
		return parent
	}
	if a.ctx == nil {
		parent = context.WithValue(parent, LocalAddrContextKey, c.rwc.LocalAddr())
		a.ctx, c.cancelCtx = context.WithCancel(parent)
		if a.canceled.Load() {
			c.cancelCtx()
		}
		if slotStats {
			connFallbacks.Add(1)
		}
	}
	return a.ctx
}

// Called only after final flush, successful FD.Close and removal from
// Server.activeConn. No context, pending reader, or writer may survive.
// The caller must not access c again after publishing the owner.
func (c *conn) recyclePrivate() {
	a := c.lifetime.owner
	if a == nil || !a.complete || a.publishedText || a.ctx != nil || c.werr != nil || c.server.shuttingDown() {
		return
	}
	p := &c.server.idleRequests
	a.parent = nil
	clear(a.remote[:])
	a.c = conn{}
	a.reader = connReader{}
	a.complete = false
	a.canceled.Store(false)
	p.mu.Lock()
	if len(p.conns) < maxIdleRequestSlots {
		p.conns = append(p.conns, a)
	}
	p.mu.Unlock()
}
