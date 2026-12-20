// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

func seeded(tb testing.TB) (*cache, [][]byte) {
	tb.Helper()
	c := newCache()
	data := frames()
	for _, frame := range data {
		if err := c.consume(frame); err != nil {
			tb.Fatal(err)
		}
	}
	if err := validate(c.status()); err != nil {
		tb.Fatal(err)
	}
	return c, data
}

func startFiber(tb testing.TB, c *cache) func() error {
	tb.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		tb.Fatal(err)
	}
	app := c.app()
	done := make(chan error, 1)
	go func() { done <- app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 32}, Timeout: 5 * time.Second}
	tb.Cleanup(func() {
		client.CloseIdleConnections()
		if err := app.ShutdownWithTimeout(5 * time.Second); err != nil {
			tb.Error(err)
		}
		select {
		case err := <-done:
			if err != nil {
				tb.Error(err)
			}
		case <-time.After(6 * time.Second):
			tb.Error("Fiber did not stop")
		}
	})
	url := "http://" + ln.Addr().String() + "/v1/status"
	get := func() error {
		resp, err := client.Get(url)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return fmt.Errorf("GET returned %s", resp.Status)
		}
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return err
		}
		var v StatusModel
		if err := json.Unmarshal(body, &v); err != nil {
			return err
		}
		return validate(v)
	}
	if err := get(); err != nil {
		tb.Fatal(err)
	}
	return get
}

func TestGatewayAndFiber(t *testing.T) {
	c, data := seeded(t)
	get := startFiber(t, c)
	for _, bad := range []string{`{"op":0`, `{"op":0,"t":"MESSAGE_CREATE","d":{}}`, `{"op":11,"d":null}`} {
		if c.consume([]byte(bad)) == nil {
			t.Fatalf("invalid frame accepted: %s", bad)
		}
	}
	var wg sync.WaitGroup
	const rounds = 128
	for i := range guildCount {
		wg.Go(func() {
			for range rounds {
				if err := c.consume(data[i]); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	for range 4 {
		wg.Go(func() {
			for range rounds {
				if err := get(); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	wg.Wait()
	v := c.status()
	if err := validate(v); err != nil {
		t.Fatal(err)
	}
	for id, n := range v.Counts {
		if n != rounds+1 {
			t.Errorf("%s count=%d", id, n)
		}
	}
}

func retainedHeap() uint64 {
	runtime.GC()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

func BenchmarkGateway(b *testing.B)      { benchEvents(b, false) }
func BenchmarkGatewayFiber(b *testing.B) { benchEvents(b, true) }

// Each worker processes a Disgo event and optionally a complete TCP
// exchange with Fiber. Latency includes validating the decoded response.
func benchEvents(b *testing.B, withAPI bool) {
	c, data := seeded(b)
	var get func() error
	if withAPI {
		get = startFiber(b, c)
	}
	lat := make([]int64, b.N)
	var seq atomic.Uint64
	before := retainedHeap()
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			i := seq.Add(1) - 1
			start := time.Now()
			if err := c.consume(data[i%guildCount]); err != nil {
				b.Error(err)
				return
			}
			if get != nil {
				if err := get(); err != nil {
					b.Error(err)
					return
				}
			}
			lat[i] = time.Since(start).Nanoseconds()
		}
	})
	b.StopTimer()
	after := retainedHeap()
	runtime.KeepAlive(get)
	runtime.KeepAlive(data)
	if n := c.status().Events; n != b.N+guildCount {
		b.Fatalf("events=%d", n)
	}
	slices.Sort(lat)
	for _, q := range []int{500, 990, 999} {
		b.ReportMetric(float64(lat[(q*b.N+999)/1000-1])/1000, fmt.Sprintf("p%g-us", float64(q)/10))
	}
	b.ReportMetric(float64(before), "heapStart-B")
	b.ReportMetric(float64(after), "heapEnd-B")
}
