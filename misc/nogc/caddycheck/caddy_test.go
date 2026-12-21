// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build go1.27

package caddycheck

import (
	"bytes"
	"context"
	"debug/buildinfo"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestCaddy runs a local Caddy binary. Withhold all upstream replies until
// 10,000 distinct requests are active together. Multiplex only the upstream
// leg, so the client and Caddy each need a little over 10,000 descriptors.
func TestCaddy(t *testing.T) {
	bin := os.Getenv("CADDY_BIN")
	if bin == "" {
		t.Skip("set CADDY_BIN to the absolute path of a hybridgc Caddy binary")
	}
	info, err := buildinfo.ReadFile(bin)
	if err != nil {
		t.Fatal(err)
	}
	var experiments string
	for _, setting := range info.Settings {
		if setting.Key == "GOEXPERIMENT" {
			experiments = setting.Value
		}
	}
	if info.Path != "github.com/caddyserver/caddy/v2/cmd/caddy" ||
		!slices.Contains(strings.Split(experiments, ","), "hybridgc") {
		t.Fatalf("expected Caddy built with hybridgc, got %q with GOEXPERIMENT=%q", info.Path, experiments)
	}
	t.Log(info.Main.Path, info.Main.Version, info.Main.Sum, info.GoVersion)

	const total = 10000
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	arrived := make(chan int, total)
	release := make(chan struct{})
	var active atomic.Int32
	up := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/proxy/"))
		if err != nil || id < 0 || id >= total || r.ProtoMajor != 2 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		active.Add(1)
		defer active.Add(-1)
		arrived <- id
		select {
		case <-release:
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"id":%d}`, id)
		case <-r.Context().Done():
		case <-ctx.Done():
		}
	}))
	up.Config.Protocols = new(http.Protocols)
	up.Config.Protocols.SetUnencryptedHTTP2(true)
	up.Start()
	t.Cleanup(up.Close)

	dir := t.TempDir()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	cfg := fmt.Sprintf(`{
	admin off
	auto_https off
	persist_config off
}
http://%s {
	bind 127.0.0.1
	reverse_proxy /proxy/* h2c://%s
	header /json Content-Type application/json
	respond /json "{\"ok\":true}" 200
	file_server /asset.txt
}
`, addr, up.Listener.Addr())
	if err := os.WriteFile(filepath.Join(dir, "Caddyfile"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "asset.txt"), []byte("static fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	cmd := exec.Command(bin, "run", "--config", "Caddyfile", "--adapter", "caddyfile")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "HOME="+dir, "XDG_DATA_HOME="+dir, "XDG_CONFIG_HOME="+dir)
	cmd.Stdout, cmd.Stderr = &logs, &logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Signal(os.Interrupt)
		kill := time.AfterFunc(15*time.Second, func() { cmd.Process.Kill() })
		err := cmd.Wait()
		kill.Stop()
		if err != nil || strings.Contains(logs.String(), "panic") || strings.Contains(logs.String(), "fatal error:") {
			t.Errorf("Caddy exit %v\n%s", err, logs.String())
		} else if t.Failed() {
			t.Log(logs.String())
		}
	})

	tr := &http.Transport{}
	t.Cleanup(tr.CloseIdleConnections)
	get := func(path, want string) error {
		req, err := http.NewRequestWithContext(ctx, "GET", "http://"+addr+path, nil)
		if err != nil {
			return err
		}
		res, err := tr.RoundTrip(req)
		if err != nil {
			return err
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != 200 || string(body) != want {
			return fmt.Errorf("%s returned %d %q, err=%v", path, res.StatusCode, body, err)
		}
		return nil
	}
	checkRoutes := func() {
		t.Helper()
		if err := get("/json", `{"ok":true}`); err != nil {
			t.Fatal(err)
		}
		if err := get("/asset.txt", "static fixture\n"); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		c, err := net.DialTimeout("tcp4", addr, time.Second)
		if err == nil {
			c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	checkRoutes()

	// Ramp up in batches so the listener backlog is not the limiting factor.
	done := make(chan error, total)
	var seen [total]bool
	for i := range total {
		go func() {
			done <- get("/proxy/"+strconv.Itoa(i), fmt.Sprintf(`{"id":%d}`, i))
		}()
		if (i+1)%100 == 0 {
			for range 100 {
				select {
				case id := <-arrived:
					if seen[id] {
						t.Fatalf("duplicate upstream request %d", id)
					}
					seen[id] = true
				case err := <-done:
					t.Fatalf("response before barrier at %d active requests, err=%v", active.Load(), err)
				case <-ctx.Done():
					t.Fatalf("timeout at %d active requests", active.Load())
				}
			}
		}
	}
	if n := active.Load(); n != total {
		t.Fatalf("only %d requests still active", n)
	}
	close(release)
	for range total {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	checkRoutes()
	t.Logf("%d simultaneous proxy requests verified, JSON and static checks passed before and after", total)
}
