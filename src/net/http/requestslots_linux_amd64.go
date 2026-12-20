// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build (goexperiment.processheap || goexperiment.hybridgc || (race && httpownershiptest)) && linux && amd64

package http

import (
	"context"
	"internal/goexperiment"
	"io"
	"net"
	"reflect"
	"sync"
	"unsafe"
)

//go:linkname httpPrivateHandler runtime.httpPrivateHandler
func httpPrivateHandler(uintptr) (private, text bool)

func handlerProof(f HandlerFunc) (private, text bool) {
	if f == nil {
		return false, false
	}
	return httpPrivateHandler(reflect.ValueOf(f).Pointer())
}

//go:linkname httpSetPrivateSlot runtime.httpSetPrivateSlot
func httpSetPrivateSlot(unsafe.Pointer) unsafe.Pointer

//go:linkname httpPrivateSlot runtime.httpPrivateSlot
func httpPrivateSlot() unsafe.Pointer

const useRequestSlots = true

// Unrelated maps (including ones passed to helpers by the application)
// always retain the normal Header.Set semantics. Give each Set its own
// one-element slice with no spare capacity, even for a repeated key.
func setPrivateHeader(h Header, key, value string) bool {
	s := (*requestSlot)(httpPrivateSlot())
	if s == nil || s.used == len(s.sets) || reflect.ValueOf(h).Pointer() != reflect.ValueOf(s.out).Pointer() {
		return false
	}
	i := s.used
	s.used++
	s.sets[i] = value
	h[CanonicalHeaderKey(key)] = s.sets[i : i+1 : i+1]
	return true
}

// One typed slot per HTTP/1 connection. A fresh slot is ordinary Go
// memory, fully valid even if the request escapes. Only a proven handler
// may authorize the next request to overwrite its slot.
type requestSlots struct {
	slot  *requestSlot
	ready bool
	plain bool
	// Unknown handlers can permanently publish the next input slab.
	mixed bool
	// Kept on the serving connection, separate from the Request and
	// ResponseWriter that an unproven handler may retain. Neither
	// reference is accessible to the application or another goroutine.
	jsonScratch any
	jsonText    []byte
}

func (a *requestSlots) postponed() bool { return a.plain }

// The cache is private to one Server. Only connection handoffs use
// its lock. Keep-alive requests keep their slot without synchronization.
const maxIdleRequestSlots = 64

type requestSlotCache struct {
	mu    sync.Mutex
	idle  []*requestSlot
	conns []*privateTCP
}

func (p *requestSlotCache) get() *requestSlot {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := len(p.idle)
	if n == 0 {
		return nil
	}
	s := p.idle[n-1]
	p.idle[n-1] = nil
	p.idle = p.idle[:n-1]
	return s
}

// take clears ready before touching the parser. Only finish, after a
// proven handler and a completed response, can set it again. Partial
// reads, unknown handlers, hijack and panic never authorize a return.
func (c *conn) releaseRequestSlot() {
	a := c.slots
	c.slots = requestSlots{}
	c.lastMethod = ""
	if !a.ready || !a.plain || a.slot == nil || c.curReq.Load() != nil {
		return
	}
	if owner := c.lifetime.owner; owner != nil && owner.ctx == nil {
		owner.complete = true
	}
	// reset has cleared all typed fields and both maps. Scrub the
	// remaining private byte arrays before changing clients.
	s := a.slot
	if s.text != nil {
		clear(s.text)
	}
	if s.log != nil {
		*s.log = requestLog{}
	}
	p := &c.server.idleRequests
	p.mu.Lock()
	if len(p.idle) < maxIdleRequestSlots {
		p.idle = append(p.idle, s)
	}
	p.mu.Unlock()
}

func (a *requestSlots) take(server *Server) *requestSlot {
	a.plain = false
	switch f := server.Handler.(type) {
	case nil, *ServeMux:
	case HandlerFunc:
		if private, _ := handlerProof(f); !private {
			*a = requestSlots{}
			return nil
		}
	default:
		*a = requestSlots{}
		return nil
	}
	if !a.ready {
		a.slot = server.idleRequests.get()
		if a.slot == nil {
			a.slot = &requestSlot{in: make(Header, 8), out: make(Header, 8)}
			return a.slot
		}
		if slotStats {
			slotHandoffs.Add(1)
		}
	}
	if slotStats {
		slotReuses.Add(1)
		if a.slot.text != nil {
			slotText.Add(1)
		}
	}
	a.ready = false
	return a.slot
}

// Only a known-length POST backed by our own body can postpone the
// reader callback. Expect, chunked framing and larger bodies stay ordinary.
func (a *requestSlots) eligible(r *Request) bool {
	if r.Method == "POST" {
		return a.slot != nil && a.slot.payload != nil && r.Body == &a.slot.payload.body && r.ContentLength > 0 && r.ContentLength <= privateBodyLimit && len(r.TransferEncoding) == 0 && r.Header.get("Expect") == ""
	}
	return (r.Method == "GET" || r.Method == "HEAD") && r.Body == NoBody
}

// JSON scratch is opaque to net/http. Only a proven handler can get
// this typed, GC-visible cache, and only on its own serving goroutine.
func privateJSONCache() *any {
	if s := (*requestSlot)(httpPrivateSlot()); s != nil && s.res.conn != nil {
		return &s.res.conn.slots.jsonScratch
	}
	return nil
}

// The private decoder appends to this slice. No reuse within a
// request, even on a nested decode. Large values use immutable storage.
func privateJSONText() *[]byte {
	s := (*requestSlot)(httpPrivateSlot())
	if s == nil || s.payload == nil || s.req.Body != &s.payload.body {
		return nil
	}
	text := &s.payload.text
	if goexperiment.HybridGC && s.res.conn != nil {
		text = &s.res.conn.slots.jsonText
	}
	if *text == nil {
		*text = make([]byte, 0, 4096)
	}
	return text
}

// Called only for a proven single synchronous Decode. The same function
// might also be invoked outside ServeHTTP, so check the actual reader.
func privateMaxBytesReader(w ResponseWriter, r io.ReadCloser, n int64) io.ReadCloser {
	s := (*requestSlot)(httpPrivateSlot())
	if s != nil && s.payload != nil && r == &s.payload.body && n >= 0 && n <= privateBodyLimit {
		s.payload.capped = maxBytesReader{w: w, r: r, i: n, n: n}
		return &s.payload.capped
	}
	return MaxBytesReader(w, r, n)
}

// For native TCP requests with the default context chain,
// postpone installing the disconnect watcher until dispatch. Proven
// handlers cannot observe Request.Context or ResponseWriter.CloseNotify.
// The next keep-alive read still observes a disconnect or pipelined input.
func (a *requestSlots) deferWatch(c *conn, r *Request) bool {
	_, tcp := c.rwc.(*net.TCPConn)
	a.plain = a.slot != nil && tcp && c.server.BaseContext == nil && c.server.ConnContext == nil &&
		c.server.ConnState == nil && a.eligible(r) && r.RequestURI != "*" && r.Header.get("Expect") == "" && !r.isH2Upgrade()
	return a.plain
}

func (a *requestSlots) serve(s *Server, w *response) {
	sh := serverHandler{s}
	if a.slot == nil {
		sh.ServeHTTP(w, w.req)
		return
	}
	r := w.req
	h := sh.handlerForRequest(r)
	if mux, ok := h.(*ServeMux); ok {
		h = mux.handlerForRequest(w, r, r.matches)
		if h == nil {
			a.slot = nil
			return
		}
	}
	// The handler receives a normal request in both cases. Discarding
	// our reference leaves the whole allocation intact, including any
	// URL, map, value slices or writer retained by arbitrary code.
	f, _ := h.(HandlerFunc)
	private, text := handlerProof(f)
	if !private || !a.eligible(r) || r.Method == "POST" && !a.plain || len(r.Header) > 8 {
		if goexperiment.HybridGC {
			a.mixed = true
		}
		a.slot = nil
		if a.plain {
			r.ctx, w.cancelCtx = context.WithCancel(w.conn.connectionContext(r.ctx))
			if w.reqBody.bodyRemains() {
				w.reqBody.registerOnHitEOF(w.conn.r.startBackgroundRead)
			} else {
				w.conn.r.startBackgroundRead()
			}
		}
		if slotStats {
			slotFallbacks.Add(1)
		}
	} else {
		// Parsing precedes routing. If this target may publish even
		// one string, permanently detach the input slab. Existing
		// strings keep it alive and it cannot be overwritten.
		if !text {
			if w.conn != nil && w.conn.privateTCP() {
				w.conn.lifetime.owner.publishedText = true
			}
			a.slot.text = nil
		} else if a.slot.text == nil {
			// Mixed connections often lose the whole slab on the next
			// route change. takeText copies overflow to independent strings.
			size := 1024
			if goexperiment.HybridGC && a.mixed {
				size = 192
			}
			a.slot.text = make([]byte, size)
		}
		// Restore the standard read-ahead handoff when the bounded
		// POST reaches EOF. finishRequest joins the reader before the
		// slot can be reset. A non-postponed read already has a hook.
		if goexperiment.HybridGC && a.plain && r.Method == "POST" && w.reqBody.bodyRemains() {
			w.reqBody.registerOnHitEOF(w.conn.r.startBackgroundRead)
		}
		prev := httpSetPrivateSlot(unsafe.Pointer(a.slot))
		defer httpSetPrivateSlot(prev)
	}
	h.ServeHTTP(w, r)
}

func (a *requestSlots) finish() {
	if goexperiment.HybridGC {
		clear(a.jsonText)
		a.jsonText = a.jsonText[:0]
	}
	s := a.slot
	if s == nil {
		return
	}
	if len(s.out) > 8 {
		a.slot = nil
		return
	}
	s.reset()
	a.ready = true
	if slotStats {
		recordPrivateSlot()
	}
}

func (s *requestSlot) reset() {
	if s.payload != nil {
		text := s.payload.text
		clear(text)
		*s.payload = requestPayload{text: text[:0]}
	}
	clear(s.in)
	clear(s.out)
	// Retain only small wildcard slices. Backtracking may have written
	// beyond len, so scrub the full capacity before a connection handoff.
	captures := s.req.matches
	s.requestFields = requestFields{}
	if cap(captures) <= 4 {
		clear(captures[:cap(captures)])
		s.req.matches = captures[:0]
	}
}
