// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build httpownershiptest && (goexperiment.processheap || goexperiment.hybridgc || race)

package http

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

//go:noinline
func privateRemote(w ResponseWriter, r *Request) {
	fmt.Fprintf(w, "%s", r.RemoteAddr)
}

var retainedPeer string

func TestHTTPPrivateTCPHandoff(t *testing.T) {
	if private, text := handlerProof(privateRemote); !private || !text {
		t.Fatal("expected a scalar RemoteAddr print to be private")
	}
	mux := NewServeMux()
	mux.HandleFunc("/", privateRemote)
	held := make(chan *Request, 1)
	mux.HandleFunc("/hold", func(w ResponseWriter, r *Request) { held <- r })
	saved := make(chan struct{})
	keep := HandlerFunc(func(w ResponseWriter, r *Request) {
		retainedPeer = r.RemoteAddr
		close(saved)
	})
	if private, text := handlerProof(keep); !private || text {
		t.Fatal("a retained peer must prevent address reuse")
	}
	mux.HandleFunc("/keep", keep)
	s := &Server{Handler: mux}
	addr := privateTestServer(t, s)
	exchange := func(paths ...string) string {
		t.Helper()
		c, err := net.DialTimeout("tcp4", addr, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(5 * time.Second))
		peer := c.LocalAddr().String()
		b := bufio.NewReader(c)
		for i, path := range paths {
			closeHeader := ""
			if i == len(paths)-1 {
				closeHeader = "Connection: close\r\n"
			}
			if _, err := fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: local\r\n%s\r\n", path, closeHeader); err != nil {
				t.Fatal(err)
			}
			res, err := ReadResponse(b, nil)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(res.Body)
			res.Body.Close()
			if err != nil || res.StatusCode != 200 || path == "/" && string(body) != peer {
				t.Fatalf("path %s got %q for peer %s, error %v", path, body, peer, err)
			}
		}
		if _, err := b.ReadByte(); err != io.EOF {
			t.Fatalf("expected EOF, got %v", err)
		}
		return peer
	}
	before, promoted := connHandoffs.Load(), connFallbacks.Load()
	for range 8 {
		exchange("/")
	}
	savedPeer := exchange("/", "/keep", "/")
	<-saved
	heldPeer := exchange("/", "/hold", "/")
	r := <-held
	ctx := r.Context()
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("fallback request did not observe cancellation")
	}
	for range 64 {
		exchange("/")
	}
	if ctx.Value(ServerContextKey) != s || ctx.Value(LocalAddrContextKey).(net.Addr).String() != addr ||
		ctx.Err() != context.Canceled || r.RemoteAddr != heldPeer || retainedPeer != savedPeer || r.URL.Path != "/hold" {
		t.Fatal("a later private request overwrote a retained connection or request")
	}
	retainedPeer = ""
	if connHandoffs.Load()-before < 32 || connFallbacks.Load()-promoted != 1 {
		t.Fatalf("reused %d, promoted %d", connHandoffs.Load()-before, connFallbacks.Load()-promoted)
	}
}

// A wrapper may keep every accepted TCPConn. The returned concrete
// connection type alone cannot establish that the server owns it.
type wrappedPrivateListener struct{ net.Listener }

func TestHTTPPrivateTCPBounds(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	s := &Server{Handler: HandlerFunc(privateRemote)}
	if s.privateListener(l) == nil || s.privateListener(wrappedPrivateListener{l}) != nil {
		t.Fatal("listener ownership check")
	}
	s.ConnState = func(net.Conn, ConnState) {}
	if s.privateListener(l) != nil {
		t.Fatal("state hook can retain TCPConn")
	}
	s.ConnState = nil
	s.ConnContext = func(ctx context.Context, _ net.Conn) context.Context { return ctx }
	if s.privateListener(l) != nil {
		t.Fatal("connection context hook can retain TCPConn")
	}
	s.ConnContext = nil
	s.BaseContext = func(net.Listener) context.Context { return context.Background() }
	if s.privateListener(l) != nil {
		t.Fatal("custom context")
	}
	s.BaseContext = nil
	s.Protocols = new(Protocols)
	s.Protocols.SetHTTP1(true)
	s.Protocols.SetUnencryptedHTTP2(true)
	if s.privateListener(l) != nil {
		t.Fatal("HTTP/2 protocol switch")
	}
	for range maxIdleRequestSlots + 8 {
		a := &privateTCP{complete: true}
		a.c.server = s
		a.c.lifetime.owner = a
		a.c.recyclePrivate()
	}
	if len(s.idleRequests.conns) != maxIdleRequestSlots {
		t.Fatal("unbounded TCP cache")
	}
}

func TestHTTPPrivateTCPAbort(t *testing.T) {
	s := &Server{Handler: HandlerFunc(privateRemote)}
	addr := privateTestServer(t, s)
	before := connHandoffs.Load()
	for range 8 {
		c, err := net.DialTimeout("tcp4", addr, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		c.SetDeadline(time.Now().Add(5 * time.Second))
		_, err = io.WriteString(c, "GET / HTTP/1.1\r\nHost: incomplete")
		if err == nil {
			err = c.(*net.TCPConn).CloseWrite()
		}
		if err != nil {
			c.Close()
			t.Fatal(err)
		}
		b, err := io.ReadAll(c)
		c.Close()
		if err != nil || len(b) > 0 && !strings.HasPrefix(string(b), "HTTP/1.1 400") {
			t.Fatalf("partial request response %q, err=%v", b, err)
		}
	}
	if connHandoffs.Load() != before {
		t.Fatal("recycled an incomplete connection")
	}
}
