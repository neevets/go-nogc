// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

// httptest.Server installs a ConnState callback, which deliberately
// disables private POST dispatch. Use a plain server on loopback.
func BenchmarkFlatHTTP(b *testing.B) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(flat)}
	done := make(chan error, 1)
	go func() { done <- server.Serve(ln) }()
	client := &http.Client{Transport: &http.Transport{}, Timeout: 5 * time.Second}
	url := "http://" + ln.Addr().String() + "/"
	b.Cleanup(func() {
		client.CloseIdleConnections()
		if err := server.Close(); err != nil {
			b.Error(err)
		}
		if err := <-done; err != http.ErrServerClosed {
			b.Error(err)
		}
	})
	body := []byte(flatBody)
	want := []byte(flatBody + "\n")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := client.Post(url, "application/json", bytes.NewReader(body))
		if err != nil {
			b.Fatal(err)
		}
		got, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != 200 || !bytes.Equal(got, want) {
			b.Fatalf("status %d body %q err %v", res.StatusCode, got, err)
		}
	}
}
