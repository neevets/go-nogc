// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build httpownershiptest && (goexperiment.processheap || goexperiment.hybridgc || race)

package http

import (
	"context"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type privateTrackedConn struct {
	net.Conn
	closed *atomic.Int64
	once   sync.Once
}

func (c *privateTrackedConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() { c.closed.Add(1) })
	return err
}

// AddCleanup cannot establish reachability in processheap. Independently
// check the transport's explicit resource lifetimes on both the success
// and broken-connection paths. Leave upstream GC tests unchanged.
func TestHTTPPrivateTransportRelease(t *testing.T) {
	mux := NewServeMux()
	mux.HandleFunc("/broken", func(w ResponseWriter, r *Request) {
		c, _, err := w.(Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		c.Close()
	})
	mux.HandleFunc("/body", func(w ResponseWriter, r *Request) {
		io.Copy(io.Discard, r.Body)
		io.WriteString(w, "ok")
	})
	mux.HandleFunc("/empty", func(w ResponseWriter, r *Request) {
		io.Copy(io.Discard, r.Body)
		w.WriteHeader(StatusNoContent)
	})
	url := "http://" + privateTestServer(t, &Server{Handler: mux})
	var opened, closed atomic.Int64
	tr := &Transport{MaxConnsPerHost: 1}
	t.Cleanup(tr.CloseIdleConnections)
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := new(net.Dialer).DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		opened.Add(1)
		return &privateTrackedConn{Conn: c, closed: &closed}, nil
	}
	client := &Client{Transport: tr}
	post := func(path string) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		req, err := NewRequestWithContext(ctx, "POST", url+path, strings.NewReader("input"))
		if err != nil {
			t.Error(err)
			return
		}
		res, err := client.Do(req)
		if err != nil {
			if path != "/broken" || ctx.Err() != nil {
				t.Error(err)
			}
			return
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		if err != nil || !(path == "/body" && res.StatusCode == StatusOK && string(b) == "ok" ||
			path == "/empty" && res.StatusCode == StatusNoContent && len(b) == 0) {
			t.Errorf("%s returned %d %q, err=%v", path, res.StatusCode, b, err)
		}
	}
	for range 32 {
		post("/broken")
	}
	var wg sync.WaitGroup
	for i := range 64 {
		wg.Go(func() {
			if i%2 == 0 {
				post("/body")
			} else {
				post("/empty")
			}
		})
	}
	wg.Wait()
	tr.CloseIdleConnections()
	deadline := time.Now().Add(5 * time.Second)
	for {
		tr.reqMu.Lock()
		requests := len(tr.reqCanceler)
		tr.reqMu.Unlock()
		tr.connsPerHostMu.Lock()
		hosts, waiting := len(tr.connsPerHost), len(tr.connsPerHostWait)
		tr.connsPerHostMu.Unlock()
		if requests == 0 && hosts == 0 && waiting == 0 && opened.Load() >= 33 && opened.Load() == closed.Load() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("requests=%d hosts=%d waiting=%d opened=%d closed=%d", requests, hosts, waiting, opened.Load(), closed.Load())
		}
		time.Sleep(time.Millisecond)
	}
}
