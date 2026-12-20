// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Fixed storage for an arbitrarily long run. Bins are upper bounds in
// microseconds below 10 ms and milliseconds from there to the timeout.
type window struct {
	bins   [15001]uint64
	n      uint64
	routes [5]uint64
}

func (w *window) add(route int, d time.Duration) {
	us := (d + time.Microsecond - 1) / time.Microsecond
	if us > 10000 {
		us = 10000 + (us-10000+999)/1000
	}
	w.bins[min(int(us), len(w.bins)-1)]++
	w.routes[route]++
	w.n++
}

func (w *window) quantile(q uint64) uint64 {
	rank := (w.n*q + 999) / 1000
	for i, n := range w.bins {
		if rank <= n {
			if i <= 10000 {
				return uint64(i)
			}
			return uint64(10000 + 1000*(i-10000))
		}
		rank -= n
	}
	panic("missing histogram sample")
}

type target struct {
	name    string
	cmd     *exec.Cmd
	in      io.WriteCloser
	out     *os.File
	decode  *json.Decoder
	addr    addresses
	client  *http.Client
	mu      sync.Mutex
	current *window
}

func (s *target) close() error {
	s.client.CloseIdleConnections()
	s.in.Close()
	timer := time.AfterFunc(7*time.Second, func() { s.cmd.Process.Kill() })
	defer timer.Stop()
	if err := s.cmd.Wait(); err != nil {
		return fmt.Errorf("%s exited: %w", s.name, err)
	}
	return nil
}

func (s *target) receive(v any) error {
	if err := s.out.SetReadDeadline(time.Now().Add(15 * time.Second)); err != nil {
		return err
	}
	return s.decode.Decode(v)
}

func launch(name, path string, clients int) (*target, error) {
	cmd := exec.Command(path, "-worker")
	// Let the driver take the final sample before closing the input pipes,
	// even when Ctrl-C signals the whole foreground process group.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	s := &target{name: name, cmd: cmd, in: in, out: out.(*os.File), decode: json.NewDecoder(out), current: new(window),
		client: &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: clients}}}
	if err = s.receive(&s.addr); err != nil {
		s.close()
		return nil, err
	}
	expected := "go1.27.5"
	if name == "hybridgc" {
		expected += "-X:hybridgc"
	}
	if s.addr.Version != expected {
		s.close()
		return nil, fmt.Errorf("%s reports %q, want %q", name, s.addr.Version, expected)
	}
	return s, nil
}

func (s *target) sample() (memory, int, error) {
	var m memory
	if _, err := io.WriteString(s.in, "stats\n"); err != nil {
		return m, 0, err
	}
	if err := s.receive(&m); err != nil {
		return m, 0, err
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/smaps_rollup", s.cmd.Process.Pid))
	if err != nil {
		return m, 0, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "Rss:") {
			n, err := strconv.Atoi(strings.Fields(line)[1])
			return m, n, err
		}
	}
	return m, 0, fmt.Errorf("missing RSS for %s", s.name)
}

var events = frames()

func (s *target) exchange(i int) (time.Duration, error) {
	var body io.Reader
	method, host, path := http.MethodGet, s.addr.HTTP, "/fixed"
	want := `{"Name":"one","Count":1,"Ready":true}` + "\n"
	switch i % 5 {
	case 1:
		method, path, body = http.MethodPost, "/flat", strings.NewReader(flatBody)
		want = flatBody + "\n"
	case 2:
		path = "/dynamic"
		want = `{"codes":[98,111,116],"tag":"bot"}` + "\n"
	case 3:
		host, path, method, body = s.addr.Fiber, "/v1/events", http.MethodPost, bytes.NewReader(events[(i/5)%guildCount])
	case 4:
		host, path = s.addr.Fiber, "/v1/status"
	}
	req, err := http.NewRequest(method, "http://"+host+path, body)
	if err != nil {
		return 0, err
	}
	req.Header.Set("X-Tag", "bot")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	start := time.Now()
	resp, err := s.client.Do(req)
	if err != nil {
		return 0, err
	}
	data, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	elapsed := time.Since(start)
	if err != nil {
		return 0, err
	}
	if resp.StatusCode != 200 {
		return 0, fmt.Errorf("%s returned %d", path, resp.StatusCode)
	}
	if i%5 < 3 {
		if string(data) != want {
			return 0, fmt.Errorf("%s body mismatch: %q", path, data)
		}
	} else {
		var v StatusModel
		if err := json.Unmarshal(data, &v); err != nil {
			return 0, err
		}
		if err := validate(v); err != nil {
			return 0, err
		}
	}
	return elapsed, nil
}

func (s *target) load(ctx context.Context, start int, period time.Duration) error {
	var ticks <-chan time.Time
	if period > 0 {
		ticker := time.NewTicker(period)
		defer ticker.Stop()
		ticks = ticker.C
	}
	for i := start; ctx.Err() == nil; i++ {
		if ticks != nil {
			select {
			case <-ctx.Done():
				return nil
			case <-ticks:
			}
		}
		elapsed, err := s.exchange(i)
		if err != nil {
			return fmt.Errorf("%s: %w", s.name, err)
		}
		s.mu.Lock()
		s.current.add(i%5, elapsed)
		s.mu.Unlock()
	}
	return nil
}

func number(n uint64) string { return strconv.FormatUint(n, 10) }

func run(ctx context.Context, stock, hybrid, path string, duration, interval time.Duration, clients, rate int) (runErr error) {
	if duration <= 0 || interval <= 0 || clients < 1 || clients > 1024 || rate < 0 || rate > 10000000 {
		return fmt.Errorf("invalid duration, interval, clients or rate")
	}
	var period time.Duration
	if rate > 0 {
		period = time.Second * time.Duration(clients) / time.Duration(rate)
	}
	var servers []*target
	for _, b := range []struct{ name, path string }{{"go1.27.5", stock}, {"hybridgc", hybrid}} {
		s, err := launch(b.name, b.path, clients)
		if err != nil {
			return err
		}
		defer func() {
			if err := s.close(); runErr == nil {
				runErr = err
			}
		}()
		// Verify every route before the first measurement.
		for i := range 5 {
			if _, err := s.exchange(i); err != nil {
				return err
			}
		}
		servers = append(servers, s)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	csvout := csv.NewWriter(file)
	if err := csvout.Write([]string{"timestamp", "build", "RSS_KiB", "HeapAlloc", "NumGC", "PauseTotalNs", "Mallocs", "TotalAlloc", "req_s", "p50_us", "p99_us", "p999_us", "requests", "fixed", "flat", "dynamic", "events", "status"}); err != nil {
		return err
	}
	csvout.Flush()
	if err := csvout.Error(); err != nil {
		return err
	}
	work, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	failures := make(chan error, 1)
	report := func(when time.Time, elapsed time.Duration) error {
		windows := make([]*window, len(servers))
		for i, s := range servers {
			next := new(window)
			s.mu.Lock()
			windows[i], s.current = s.current, next
			s.mu.Unlock()
		}
		for i, s := range servers {
			m, rss, err := s.sample()
			if err != nil {
				return err
			}
			w := windows[i]
			var rps float64
			if elapsed > 0 {
				if w.n == 0 && elapsed >= interval/2 {
					return fmt.Errorf("%s made no progress", s.name)
				}
				rps = float64(w.n) / elapsed.Seconds()
			}
			row := []string{when.UTC().Format(time.RFC3339Nano), s.name, strconv.Itoa(rss), number(m.HeapAlloc), number(uint64(m.NumGC)), number(m.PauseTotalNs), number(m.Mallocs), number(m.TotalAlloc), fmt.Sprintf("%.2f", rps), number(w.quantile(500)), number(w.quantile(990)), number(w.quantile(999)), number(w.n)}
			for _, n := range w.routes {
				row = append(row, number(n))
			}
			if err := csvout.Write(row); err != nil {
				return err
			}
		}
		csvout.Flush()
		if err := csvout.Error(); err != nil {
			return err
		}
		return file.Sync()
	}
	if err := report(time.Now(), 0); err != nil {
		return err
	}
	start := time.Now()
	for _, s := range servers {
		for i := range clients {
			wg.Go(func() {
				if err := s.load(work, i, period); err != nil {
					select {
					case failures <- err:
					default:
					}
				}
			})
		}
	}
	prev, stop := start, start.Add(duration)
	for next := start.Add(interval); ; next = next.Add(interval) {
		final := !next.Before(stop)
		if final {
			next = stop
		}
		select {
		case err := <-failures:
			return err
		case <-ctx.Done():
			final = true
		case <-time.After(time.Until(next)):
		}
		if final {
			cancel()
			wg.Wait()
			select {
			case err := <-failures:
				return err
			default:
			}
		}
		now := time.Now()
		if err := report(now, now.Sub(prev)); err != nil {
			return err
		}
		if final {
			return nil
		}
		prev = now
	}
}

func main() {
	worker := flag.Bool("worker", false, "serve the fixture on loopback")
	stock := flag.String("stock", "", "official Go server")
	hybrid := flag.String("hybrid", "", "hybrid server")
	path := flag.String("csv", "soak.csv", "new CSV file")
	duration := flag.Duration("duration", 24*time.Hour, "test duration")
	interval := flag.Duration("interval", time.Minute, "sample interval")
	clients := flag.Int("clients", 16, "concurrent clients per server")
	rate := flag.Int("rps", 1000, "aggregate target per server, 0 for saturation")
	flag.Parse()
	if *worker {
		if err := serve(); err != nil {
			log.Fatal(err)
		}
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *stock, *hybrid, *path, *duration, *interval, *clients, *rate); err != nil {
		log.Fatal(err)
	}
	fmt.Println("wrote", *path)
}
