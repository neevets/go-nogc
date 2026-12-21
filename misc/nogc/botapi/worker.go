// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build linux || darwin || windows

package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"runtime"
	"time"

	"github.com/gofiber/fiber/v3"
)

type addresses struct{ HTTP, Fiber, Version string }
type memory struct {
	HeapAlloc, Mallocs, TotalAlloc, PauseTotalNs uint64
	NumGC                                        uint32
}

// Only the controller talks to stdin/stdout. Sampling over a pipe avoids
// exposing debug endpoints or adding a request to the measured mix.
func serve() error {
	c := newCache()
	for _, frame := range frames() {
		if err := c.consume(frame); err != nil {
			return err
		}
	}
	plain, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer plain.Close()
	router, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer router.Close()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /fixed", fixed)
	mux.HandleFunc("POST /flat", flat)
	mux.HandleFunc("GET /dynamic", dynamic)
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	app := c.app()
	errs := make(chan error, 2)
	go func() { errs <- server.Serve(plain) }()
	go func() { errs <- app.Listener(router, fiber.ListenConfig{DisableStartupMessage: true}) }()
	defer server.Close()
	defer app.ShutdownWithTimeout(5 * time.Second)
	out := json.NewEncoder(os.Stdout)
	if err := out.Encode(addresses{plain.Addr().String(), router.Addr().String(), runtime.Version()}); err != nil {
		return err
	}
	input := bufio.NewScanner(os.Stdin)
	for input.Scan() {
		select {
		case err := <-errs:
			return fmt.Errorf("listener stopped: %v", err)
		default:
		}
		var stats runtime.MemStats
		runtime.ReadMemStats(&stats)
		m := memory{stats.HeapAlloc, stats.Mallocs, stats.TotalAlloc, stats.PauseTotalNs, stats.NumGC}
		if err := out.Encode(m); err != nil {
			return err
		}
	}
	return input.Err()
}
