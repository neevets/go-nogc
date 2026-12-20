// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build httpownershiptest && (goexperiment.processheap || goexperiment.hybridgc || race)

package http

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"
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

func isPrivate(f HandlerFunc) bool { p, _ := handlerProof(f); return p }

func privateTestServer(t *testing.T, s *Server) string {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Serve(ln) }()
	t.Cleanup(func() {
		s.Close()
		if err := <-done; err != ErrServerClosed {
			t.Error(err)
		}
	})
	return ln.Addr().String()
}

func testRequests(t *testing.T, h Handler) (net.Conn, *bufio.Reader) {
	t.Helper()
	c, err := net.Dial("tcp4", privateTestServer(t, &Server{Handler: h}))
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
	s := slots.take(&Server{Handler: f})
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

var heldText [7]string

//go:noinline
func privateText(w ResponseWriter, r *Request) {
	fmt.Fprintf(w, "%s %s %s %s", r.Method, r.RequestURI, r.Proto, r.URL.Path)
}

// The accessors can be inlined. The destination of their result still
// matters even when the map and the Request never escape.
func TestHTTPPrivateStrings(t *testing.T) {
	done := make(chan struct{})
	keep := HandlerFunc(func(w ResponseWriter, r *Request) {
		heldText = [7]string{r.URL.Path, r.Header.Get("X-Name"), r.UserAgent(), r.Host, r.Method, r.RequestURI, r.Proto}
		close(done)
	})
	if private, text := handlerProof(privateText); !private || !text {
		t.Fatal("missing input proof on scalar print")
	}
	if _, text := handlerProof(keep); text {
		t.Fatal("input proof on published strings")
	}
	mux := NewServeMux()
	mux.HandleFunc("/keep", keep)
	mux.HandleFunc("/", privateText)
	c, b := testRequests(t, mux)
	exchange := func(path, value string) {
		t.Helper()
		_, err := fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: %s.test\r\nUser-Agent: agent-%s\r\nX-Name: %s\r\n\r\n", path, value, value, value)
		if err != nil {
			t.Fatal(err)
		}
		res, err := ReadResponse(b, nil)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != 200 || path != "/keep?original" && string(body) != "GET "+path+" HTTP/1.1 "+path {
			t.Fatalf("path %q status %d body %q, err=%v", path, res.StatusCode, body, err)
		}
	}
	exchange("/prepare", "test")
	before := slotText.Load()
	exchange("/keep?original", "saved")
	if slotText.Load() == before {
		t.Fatal("retained strings were never backed by a borrowed slab")
	}
	<-done
	want := [7]string{"/keep", "saved", "agent-saved", "saved.test", "GET", "/keep?original", "HTTP/1.1"}
	for i := range 128 {
		exchange(fmt.Sprintf("/next/%d", i), fmt.Sprint(i))
		if heldText != want {
			t.Fatalf("published text changed after request %d: %q", i, heldText)
		}
	}
	heldText = [7]string{}
}

// Exercise a slab boundary, repeated values and a non-interned key.
// A new reader on every iteration rules out aliasing its read buffer.
func TestHTTPPrivateInputSlab(t *testing.T) {
	s := &requestSlot{in: make(Header), text: make([]byte, 1024)}
	for i := range 32 {
		path := fmt.Sprintf("/change/%d", i)
		raw := "GET " + path + " HTTP/1.1\r\nHost: example.org\r\nx-small: " + path + "\r\nX-Small: again\r\nX-Large: " + strings.Repeat("x", 1300) + "\r\n\r\n"
		r, err := readRequestInto(bufio.NewReader(strings.NewReader(raw)), 10, s)
		if err != nil {
			t.Fatal(err)
		}
		if r.URL.Path != path || len(r.Header["X-Small"]) != 2 || r.Header["X-Small"][0] != path ||
			r.Header["X-Small"][1] != "again" || len(r.Header.Get("X-Large")) != 1300 {
			t.Fatal("parser lost request data")
		}
		if unsafe.StringData(r.Method) != &s.text[0] || unsafe.StringData(r.Header["X-Small"][0]) != &s.text[len("GET "+path+" HTTP/1.1example.orgX-Small")] {
			t.Fatal("line or header value did not use private bytes")
		}
		a := requestSlots{slot: s}
		a.finish()
	}
}

type privateLogWriter struct{ writes [][]byte }

// Deliberately keep the original slice to exercise fallback for an
// unknown writer, even beyond the io.Writer contract.
func (w *privateLogWriter) Write(b []byte) (int, error) {
	w.writes = append(w.writes, b)
	return len(b), nil
}

func TestHTTPPrivateLogging(t *testing.T) {
	const layout = "2006/01/02 15:04:05"
	const format = "%v %s %d %v\n"
	out := &privateLogWriter{}
	wrote := make(chan struct{}, 1)
	f := HandlerFunc(func(w ResponseWriter, r *Request) {
		stamp := time.Unix(42, 0).UTC()
		defer func() {
			fmt.Fprintf(out, format, stamp.Format(layout), r.URL.Path, -42, -time.Second)
			wrote <- struct{}{}
		}()
	})
	if _, text := handlerProof(f); !text {
		t.Fatal("missing deferred log proof")
	}
	c, b := testRequests(t, f)
	for i := range 32 {
		if _, err := fmt.Fprintf(c, "GET /%d HTTP/1.1\r\nHost: test\r\n\r\n", i); err != nil {
			t.Fatal(err)
		}
		res, err := ReadResponse(b, nil)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		<-wrote
	}
	if len(out.writes) != 32 {
		t.Fatal("log write count", len(out.writes))
	}
	for i, v := range out.writes {
		want := fmt.Sprintf(format, time.Unix(42, 0).UTC().Format(layout), fmt.Sprintf("/%d", i), -42, -time.Second)
		if string(v) != want {
			t.Fatalf("log %d: %q, want %q", i, v, want)
		}
	}
}

func BenchmarkHTTPPrivateReset(b *testing.B) {
	s := &requestSlot{in: make(Header, 8), out: make(Header, 8), text: make([]byte, 1024), log: new(requestLog)}
	b.ReportAllocs()
	for b.Loop() {
		s.in["User-Agent"] = s.values[:1:1]
		s.out["X-Name"] = s.sets[:1:1]
		s.out["X-Version"] = s.sets[1:2:2]
		s.reset()
	}
}

func TestHTTPPrivateFileLog(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "log")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	const layout = "2006-01-02T15:04:05.000000000Z07:00"
	const format = "%s %s %d %v %v\n"
	stamp := time.Unix(42, 121).UTC()
	h := HandlerFunc(func(w ResponseWriter, r *Request) {
		fmt.Fprintf(f, format, stamp.Format(layout), r.URL.Path, 0, time.Duration(0), stamp.Format(layout))
	})
	if _, text := handlerProof(h); !text {
		t.Fatal("missing proof for file log")
	}
	c, b := testRequests(t, h)
	var want strings.Builder
	for i := range 24 {
		path := fmt.Sprintf("/item/%d", i)
		if i == 5 {
			path = "/" + strings.Repeat("x", 700)
		}
		fmt.Fprintf(&want, format, stamp.Format(layout), path, 0, time.Duration(0), stamp.Format(layout))
		if _, err := fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: local\r\n\r\n", path); err != nil {
			t.Fatal(err)
		}
		res, err := ReadResponse(b, nil)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
	}
	got, err := os.ReadFile(f.Name())
	if err != nil || string(got) != want.String() {
		t.Fatalf("file log mismatch: %q, err=%v", got, err)
	}
}

func TestHTTPPrivateStringProof(t *testing.T) {
	for name, f := range map[string]HandlerFunc{
		"path":       func(w ResponseWriter, r *Request) { heldText[0] = r.URL.Path },
		"header":     func(w ResponseWriter, r *Request) { heldText[1] = r.Header.Get("X-Name") },
		"method":     func(w ResponseWriter, r *Request) { heldText[2] = r.Method },
		"proto":      func(w ResponseWriter, r *Request) { heldText[3] = r.Proto },
		"requestURI": func(w ResponseWriter, r *Request) { heldText[4] = r.RequestURI },
		"format":     func(w ResponseWriter, r *Request) { fmt.Fprintf(w, "%10s", r.Host) },
		"variadic":   func(w ResponseWriter, r *Request) { args := []any{r.Method}; fmt.Fprintln(w, args...) },
	} {
		if _, text := handlerProof(f); text {
			t.Errorf("unexpected text proof for %s", name)
		}
	}
}

// An explicit close gives the client an EOF after the server's handoff.
// Follow one physical slot across clients, including a handler retaining
// strings and another retaining a complete request.
func TestHTTPPrivateConnectionHandoff(t *testing.T) {
	mux := NewServeMux()
	mux.HandleFunc("/", privateText)
	held := make(chan *Request, 1)
	mux.HandleFunc("/hold", func(w ResponseWriter, r *Request) { held <- r })
	saved := make(chan string, 1)
	mux.HandleFunc("/save", func(w ResponseWriter, r *Request) { saved <- r.Header.Get("X-Name") })
	s := &Server{Handler: mux}
	addr := privateTestServer(t, s)
	send := func(path, value string) {
		t.Helper()
		c, err := net.DialTimeout("tcp4", addr, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(5 * time.Second))
		_, err = fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: local\r\nX-Name: %s\r\nConnection: close\r\n\r\n", path, value)
		if err != nil {
			t.Fatal(err)
		}
		wire, err := io.ReadAll(c)
		if err != nil || !strings.HasPrefix(string(wire), "HTTP/1.1 200 OK\r\n") {
			t.Fatalf("%s reply=%q err=%v", path, wire, err)
		}
		if strings.HasPrefix(path, "/safe") && !strings.HasSuffix(string(wire), "\r\n\r\nGET "+path+" HTTP/1.1 "+path) {
			t.Fatalf("unexpected response %q", wire)
		}
	}
	idle := func() *requestSlot {
		t.Helper()
		p := &s.idleRequests
		p.mu.Lock()
		defer p.mu.Unlock()
		if len(p.idle) != 1 {
			t.Fatalf("got %d idle slots, want one", len(p.idle))
		}
		return p.idle[0]
	}
	send("/safe", "secret")
	first := idle()
	if len(first.in)+len(first.out) != 0 || len(first.text) != 1024 || [1024]byte(first.text) != [1024]byte{} {
		t.Fatal("returned unsanitized request")
	}
	send("/safe/second", "another-client")
	if idle() != first {
		t.Fatal("fresh storage instead of a handoff")
	}
	send("/save", "original")
	text := <-saved
	send("/safe/third", "third")
	send("/hold", "retained")
	r := <-held
	if s.idleRequests.get() != nil {
		t.Fatal("returned a retained request to the idle cache")
	}
	for i := range 32 {
		send(fmt.Sprintf("/safe/%d", i), "different")
	}
	if text != "original" || r.URL.Path != "/hold" || r.Header.Get("X-Name") != "retained" {
		t.Fatal("overwrote a previous client's strings or request")
	}
}

func TestHTTPPrivateCacheLimits(t *testing.T) {
	s := new(Server)
	for i := range maxIdleRequestSlots + 8 {
		c := &conn{server: s}
		slot := &requestSlot{log: new(requestLog)}
		slot.log.line[0] = 1
		slot.log.clock[0] = 2
		c.slots = requestSlots{slot: slot, plain: true}
		c.slots.finish()
		c.releaseRequestSlot()
		c.releaseRequestSlot()
		if i == 0 && len(s.idleRequests.idle) != 1 {
			t.Fatal("duplicate return")
		}
	}
	if len(s.idleRequests.idle) != maxIdleRequestSlots {
		t.Fatal("incorrect idle bound")
	}
	for range maxIdleRequestSlots {
		slot := s.idleRequests.get()
		if slot == nil || *slot.log != (requestLog{}) {
			t.Fatal("missing or dirty log buffer")
		}
	}
	for _, a := range []requestSlots{
		{slot: new(requestSlot), plain: true},
		{slot: new(requestSlot), ready: true},
	} {
		c := &conn{server: s, slots: a}
		c.releaseRequestSlot()
		if s.idleRequests.get() != nil {
			t.Fatal("cached an unfinished or non-plain exchange")
		}
	}
}

// Half-close the client after sending the request. The server sees EOF
// while waiting for the next keep-alive request, without a close header.
func TestHTTPPrivateConcurrentHandoff(t *testing.T) {
	s := &Server{Handler: HandlerFunc(privateText)}
	addr := privateTestServer(t, s)
	before := slotHandoffs.Load()
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for j := range 16 {
				path := fmt.Sprintf("/client/%d/%d", i, j)
				c, err := net.DialTimeout("tcp4", addr, 5*time.Second)
				if err != nil {
					t.Error(err)
					return
				}
				c.SetDeadline(time.Now().Add(5 * time.Second))
				_, err = fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: local\r\n\r\n", path)
				if err == nil {
					err = c.(*net.TCPConn).CloseWrite()
				}
				if err != nil {
					c.Close()
					t.Error(err)
					return
				}
				wire, err := io.ReadAll(c)
				c.Close()
				if err != nil || !strings.HasSuffix(string(wire), "\r\n\r\nGET "+path+" HTTP/1.1 "+path) {
					t.Errorf("client %s got %q, err=%v", path, wire, err)
					return
				}
			}
		})
	}
	wg.Wait()
	// Each client waits for EOF before dialing again. At most eight slots
	// are needed even if every first request runs concurrently.
	if n := slotHandoffs.Load() - before; n < 8*15 {
		t.Fatalf("got %d cross-connection reuses, want at least 120", n)
	}
}
