// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build httpownershiptest && (goexperiment.processheap || race)

package http

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/url"
	"reflect"
	"sync"
	"testing"
	"time"
)

//go:noinline
func privateLeaf(w ResponseWriter, r *Request) {
	w.Header().Set("X-Path", r.URL.Path)
	fmt.Fprintln(w, r.Method, r.UserAgent())
}

//go:noinline
func privateChain(w ResponseWriter, r *Request) { privateLeaf(w, r) }

type requestSink interface{ Keep(*Request) }
type asyncSink struct{ held chan *Request }

func (s asyncSink) Keep(r *Request) { s.held <- r }

//go:noinline
func indirectHandler(s requestSink) HandlerFunc {
	return func(w ResponseWriter, r *Request) { s.Keep(r) }
}

var savedHeader Header
var savedURL *url.URL
var savedValues []string
var savedPath *string
var savedWriter Header
var requestCache map[string]*Request

func isPrivate(f HandlerFunc) bool { return httpPrivateHandler(reflect.ValueOf(f).Pointer()) }

func testRequests(t *testing.T, h Handler) (net.Conn, *bufio.Reader) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Handler: h}
	done := make(chan error, 1)
	go func() { done <- s.Serve(ln) }()
	t.Cleanup(func() {
		s.Close()
		if err := <-done; err != ErrServerClosed {
			t.Error(err)
		}
	})
	c, err := net.Dial("tcp4", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(20 * time.Second))
	return c, bufio.NewReader(c)
}

func TestHTTPPrivateHandlers(t *testing.T) {
	for _, f := range []HandlerFunc{privateLeaf, privateChain} {
		if !isPrivate(f) {
			t.Fatalf("missing proof for %v", reflect.ValueOf(f).Pointer())
		}
	}
	release := make(chan struct{})
	held := make(chan *Request, 1)
	var readers, writers sync.WaitGroup
	channel := make(chan Header, 1)
	requestCache = make(map[string]*Request)
	t.Cleanup(func() {
		requestCache = nil
		savedHeader = nil
		savedValues = nil
		savedURL = nil
		savedPath = nil
		savedWriter = nil
	})
	mux := NewServeMux()
	mux.HandleFunc("/safe", privateChain)
	unsafeCases := map[string]HandlerFunc{
		"/map":     func(w ResponseWriter, r *Request) { defer writers.Done(); savedHeader = r.Header },
		"/url":     func(w ResponseWriter, r *Request) { defer writers.Done(); savedURL = r.URL },
		"/slice":   func(w ResponseWriter, r *Request) { defer writers.Done(); savedValues = r.Header["User-Agent"] },
		"/address": func(w ResponseWriter, r *Request) { defer writers.Done(); savedPath = &r.URL.Path },
		"/writer": func(w ResponseWriter, r *Request) {
			defer writers.Done()
			savedWriter = w.Header()
			savedWriter.Set("X-Saved", "original")
		},
		"/cache":   func(w ResponseWriter, r *Request) { defer writers.Done(); requestCache["key"] = r },
		"/channel": func(w ResponseWriter, r *Request) { channel <- r.Header },
		"/unknown": indirectHandler(asyncSink{held}),
		"/async": func(w ResponseWriter, r *Request) {
			readers.Add(1)
			defer writers.Done()
			go func(h Header, u *url.URL) {
				defer readers.Done()
				<-release
				for range 10000 {
					if u.Path != "/async" || h.Get("User-Agent") != "/async" {
						t.Error("asynchronous alias changed")
						return
					}
				}
			}(r.Header, r.URL)
		},
	}
	writers.Add(7)
	for path, f := range unsafeCases {
		if isPrivate(f) {
			t.Fatalf("unsafe proof for %s", path)
		}
		mux.HandleFunc(path, f)
	}
	c, b := testRequests(t, mux)
	roundtrip := func(path string) {
		t.Helper()
		if _, err := fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: localhost\r\nUser-Agent: %s\r\n\r\n", path, path); err != nil {
			t.Fatal(err)
		}
		res, err := ReadResponse(b, nil)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != 200 || path == "/safe" && (string(body) != "GET /safe\n" || res.Header.Get("X-Path") != "/safe") {
			t.Fatalf("path %s response %q error %v", path, body, err)
		}
	}
	before, miss := slotReuses.Load(), slotFallbacks.Load()
	for path := range unsafeCases {
		roundtrip("/safe")
		roundtrip(path)
	}
	writers.Wait()
	close(release)
	for range 128 {
		roundtrip("/safe")
	}
	readers.Wait()
	// Channel sends and the two WaitGroups synchronize the retained values.
	c.Close()
	if slotReuses.Load()-before < 127 || slotFallbacks.Load()-miss != uint64(len(unsafeCases)) {
		t.Fatal("unexpected reuse or fallback count")
	}
	if savedHeader.Get("User-Agent") != "/map" || savedURL.Path != "/url" || savedValues[0] != "/slice" || *savedPath != "/address" || savedWriter.Get("X-Saved") != "original" || requestCache["key"].URL.Path != "/cache" ||
		(<-channel).Get("User-Agent") != "/channel" || (<-held).URL.Path != "/unknown" {
		t.Fatal("retained storage changed")
	}
}

// A pipelined request can switch from a private route to a handler
// that needs the disconnect watcher. It must observe cancellation.
func TestHTTPPrivateDisconnect(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})
	watch := func(w ResponseWriter, r *Request) {
		close(started)
		select {
		case <-r.Context().Done():
			close(canceled)
		case <-time.After(5 * time.Second):
		}
	}
	if isPrivate(watch) {
		t.Fatal("proof allowed access to Request.Context")
	}
	mux := NewServeMux()
	mux.HandleFunc("/safe", privateChain)
	mux.HandleFunc("/watch", watch)
	c, b := testRequests(t, mux)
	if _, err := io.WriteString(c, "GET /safe HTTP/1.1\r\nHost: localhost\r\n\r\nGET /watch HTTP/1.1\r\nHost: localhost\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	res, err := ReadResponse(b, nil)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil || string(body) != "GET \n" || res.Header.Get("X-Path") != "/safe" {
		t.Fatalf("first response %q error %v", body, err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("pipelined handler did not start")
	}
	c.Close()
	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("client disconnect did not cancel the request")
	}
}

func TestHTTPPrivateHeaderLifetime(t *testing.T) {
	var slots requestSlots
	other := make(Header)
	f := HandlerFunc(func(w ResponseWriter, r *Request) {
		other.Set("external", "retained")
		w.Header().Set("x-test", "first")
		w.Header().Set("X-Test", "second")
		for range 7 {
			w.Header().Set("last", "overflow")
		}
		panic("handler")
	})
	if !isPrivate(f) {
		t.Fatal("no proof for private header writes")
	}
	s := slots.take(f)
	s.req = Request{Method: "GET", Body: NoBody}
	s.res.req = &s.req
	s.res.handlerHeader = s.out
	func() {
		defer func() {
			if recover() != "handler" {
				t.Fatal("missing handler panic")
			}
		}()
		slots.serve(&Server{Handler: f}, &s.res)
	}()
	if httpPrivateSlot() != nil {
		t.Fatal("handler panic left a goroutine-local slot")
	}
	if s.used != 8 || s.sets[0] != "first" || s.sets[1] != "second" ||
		&s.out["X-Test"][0] != &s.sets[1] || cap(s.out["X-Test"]) != 1 || s.out.Get("last") != "overflow" {
		t.Fatal("wrong header storage or overflow")
	}
	clear(s.sets[:])
	if other.Get("external") != "retained" || s.out.Get("last") != "overflow" {
		t.Fatal("unrelated or excess value aliases the slot")
	}
}

// Both instantiations of the same forwarding closure have identical
// machine instructions. The captured function determines the proof.
func wrapPrivateTest(next HandlerFunc) HandlerFunc {
	return func(w ResponseWriter, r *Request) {
		next(w, r)
	}
}

//go:noinline
func holdPrivateTest(w ResponseWriter, r *Request) { savedHeader = r.Header }

func TestHTTPPrivateClosureIdentity(t *testing.T) {
	safe := wrapPrivateTest(privateLeaf)
	escaped := wrapPrivateTest(holdPrivateTest)
	if !isPrivate(safe) || isPrivate(escaped) {
		t.Fatalf("private=%v retained=%v", isPrivate(safe), isPrivate(escaped))
	}
}
