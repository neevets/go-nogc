// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command load checks a local http-echo, api or routefilter executable.
// Build this driver with ordinary Go. The measured process is never
// restarted and the reference traffic is sent to a different process.
package main

import (
	"bufio"
	"bytes"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

var (
	api       = flag.String("api", "", "exercise the JSON fixture: allowed, denied, mixed, post, post-unique, dynamic, slices or hybrid")
	accessLog = flag.String("accesslog", "", "create and verify a new http-echo access log file")
	server    = flag.String("server", "", "executable under test")
	reference = flag.String("reference", "", "ordinary Go reference executable")
	match     = flag.Bool("match", false, "test routefilter instead of http-echo")
	clients   = flag.Int("clients", 16, "concurrent clients")
	reconnect = flag.Int("reconnect", 0, "renew HTTP connections after this many requests per client, 0 keeps them open")
	alternate = flag.Bool("alternate", false, "alternate HTTP routes within each client")
	count     = flag.Int("n", 100000, "operations in ten equal rounds")
)

func runtimeMetrics() bool { return *api == "hybrid" || *api == "dynamic" || *api == "slices" }

func check(err error) {
	if err != nil {
		panic(err)
	}
}

type process struct {
	cmd   *exec.Cmd
	addr  string
	trace *os.File
}

func (p *process) stop() {
	if p.cmd.ProcessState == nil {
		_ = p.cmd.Process.Kill()
		_ = p.cmd.Wait()
	}
	p.trace.Close()
}

func start(exe string, stdout *os.File) *process {
	p := new(process)
	var args []string
	if !*match {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		check(err)
		p.addr = l.Addr().String()
		check(l.Close())
		args = []string{"-listen=" + p.addr}
		if *api == "" {
			args = append(args, "-text=go-nogc")
		}
	}
	if runtimeMetrics() {
		args = append(args, "-metrics")
	}
	p.cmd = exec.Command(exe, args...)
	p.cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	traceMode := "GODEBUG=gctrace=1"
	if runtimeMetrics() {
		// Measure actual NumGC deltas. Avoid timing trace output.
		traceMode = "GODEBUG=gctrace=0"
	}
	p.cmd.Env = append(os.Environ(), traceMode, "GOGC=100", "GOMEMLIMIT=off")
	f, err := os.CreateTemp("", "nogc-trace")
	check(err)
	p.trace = f
	check(os.Remove(f.Name()))
	p.cmd.Stderr = f
	if stdout != nil {
		p.cmd.Stdout = stdout
	}
	check(p.cmd.Start())
	if *match {
		defer func() {
			if p.addr == "" {
				p.stop()
			}
		}()
		for range 500 {
			var b [32]byte
			n, err := f.ReadAt(b[:], 0)
			if err != nil && err != io.EOF {
				panic(err)
			}
			if port, _, ok := strings.Cut(string(b[:n]), "\n"); ok {
				if _, err := strconv.ParseUint(port, 10, 16); err != nil {
					panic(string(b[:n]))
				}
				p.addr = "127.0.0.1:" + port
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if p.addr == "" {
			panic("no routefilter port")
		}
	}
	return p
}

func (p *process) rss() int {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/smaps_rollup", p.cmd.Process.Pid))
	check(err)
	for _, s := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(s, "Rss:") {
			v, err := strconv.Atoi(strings.Fields(s)[1])
			check(err)
			return v
		}
	}
	panic("missing RSS")
}

func (p *process) finish() {
	if !*match {
		check(p.cmd.Process.Signal(syscall.SIGTERM))
	}
	timer := time.AfterFunc(10*time.Second, func() { p.cmd.Process.Kill() })
	err := p.cmd.Wait()
	timer.Stop()
	// Upstream http-echo deliberately calls os.Exit(2) after SIGTERM.
	if *match || *api != "" {
		check(err)
	} else if p.cmd.ProcessState.ExitCode() != 2 {
		panic(fmt.Sprintf("unexpected http-echo exit: %v", p.cmd.ProcessState))
	}
	_, err = p.trace.Seek(0, 0)
	check(err)
	trace, err := io.ReadAll(p.trace)
	check(err)
	marker := "received interrupt"
	if *api != "" {
		marker = "shutdown complete"
	}
	if !*match && !bytes.Contains(trace, []byte(marker)) {
		panic(string(trace))
	}
	if runtimeMetrics() {
		if !bytes.Contains(trace, []byte("metrics NumGC=")) || !bytes.Contains(trace, []byte("metrics retained=")) {
			panic("missing runtime memory counters")
		}
		fmt.Printf("exit=%d\n", p.cmd.ProcessState.ExitCode())
	} else {
		fmt.Printf("gc_traces=%d exit=%d\n", len(regexp.MustCompile("(?m)^gc [0-9]+ @").FindAll(trace, -1)), p.cmd.ProcessState.ExitCode())
	}
	for _, l := range strings.Split(string(trace), "\n") {
		if strings.HasPrefix(l, "metrics ") || strings.HasPrefix(l, "http private=") || strings.HasPrefix(l, "processheap ") || strings.HasPrefix(l, "hybridgc ") || strings.Contains(l, "nogcstats") {
			fmt.Println(l)
		}
	}
}

type conn struct {
	net.Conn
	r *bufio.Reader
}

func dial(p *process) *conn {
	for range 500 {
		c, err := net.DialTimeout("tcp4", p.addr, time.Second)
		if err == nil {
			check(c.SetDeadline(time.Now().Add(2 * time.Minute)))
			return &conn{c, bufio.NewReader(c)}
		}
		time.Sleep(10 * time.Millisecond)
	}
	panic("server unavailable")
}

var topics = []string{"events/client1/priority/7", "events/a/archive/2026/12", "metrics/cpu", "events/π/priority/ñ", "events/abc/priority/10", "events/" + strings.Repeat("x", 1024) + "/archive/data"}
var answers = []string{"P\n", "A\n", "-\n", "P\n", "-\n", "A\n"}

// Each case has an independent expected response. Also compare the entire
// reply, including the Date header, with the ordinary Go server.
type apiCase struct{ req, status, body string }

const uniqueTag = "tag-0000000000000000000"

func apiCases(mode string) []apiCase {
	var cases []apiCase
	for i, id := range []string{"1", "two", "item-003", "four", "55", "six", "seven", "last"} {
		tag := "tag-" + id
		if i%3 == 0 {
			tag += "<&>"
		}
		if mode == "post-unique" {
			tag = uniqueTag
		}
		// Keep the oracle independent of encoding/json in the measured build.
		escaped := strings.ReplaceAll(tag, "<&>", `\u003c\u0026\u003e`)
		method, auth, body := "GET", "Authorization: Bearer fixture\r\n", ""
		status := "200 OK"
		reply := `{"id":"` + id + `","tag":"` + escaped + `","active":true}`
		path, route := "/v1/items/", mode
		if mode == "hybrid" {
			// Every connection crosses the proof boundary twice in
			// eight requests. Three GETs, three POSTs and two dynamic GETs.
			route = [...]string{"allowed", "post", "allowed", "dynamic", "post", "allowed", "post", "dynamic"}[i]
		}
		switch route {
		case "dynamic":
			path = "/v1/dynamic/"
			var codes []string
			for i := 0; i < len(id); i++ {
				codes = append(codes, strconv.Itoa(int(id[i])))
			}
			reply = `{"codes":[` + strings.Join(codes, ",") + `],"id":"` + id + `","tag":"` + escaped + `"}`
		case "allowed":
		case "mixed", "denied":
			if mode == "denied" || i%2 == 1 {
				if i%4 < 2 {
					auth = ""
				} else {
					auth = "Authorization: Bearer wrong\r\n"
				}
				status, reply = "401 Unauthorized", `{"error":"unauthorized"}`
			}
		case "slices":
			method, path = "POST", "/v1/reports/"
			body = `{"guilds":[{"name":"` + tag + `","count":1,"ready":true},{"name":"` + id + `","count":2,"ready":false}],"roles":["a","b"],"codes":[1,2,3]}`
			reply = strings.ReplaceAll(body, "<&>", `\u003c\u0026\u003e`)
		case "post", "post-unique":
			method = "POST"
			body = `{"tag":"` + tag + `","active":true}`
		default:
			panic("unknown -api mode")
		}
		if method == "POST" {
			auth += "Content-Type: application/json\r\nContent-Length: " + strconv.Itoa(len(body)) + "\r\n"
		}
		req := method + " " + path + id + " HTTP/1.1\r\nHost: localhost\r\n" + auth + "X-Tag: " + tag + "\r\n\r\n" + body
		cases = append(cases, apiCase{req, "HTTP/1.1 " + status + "\r\n", "\r\n\r\n" + reply + "\n"})
	}
	return cases
}

// Only the root route of http-echo emits an access record.
func verifyLog(f *os.File, want int) {
	_, err := f.Seek(0, 0)
	check(err)
	record := regexp.MustCompile(`^([0-9/]+ [0-9:]+) localhost 127\.0\.0\.1:[0-9]+ "GET / HTTP/1\.1" 200 8 "nogc-load" (\S+)$`)
	scan := bufio.NewScanner(f)
	n := 0
	for scan.Scan() {
		parts := record.FindSubmatch(scan.Bytes())
		if parts == nil {
			panic("unexpected access log: " + scan.Text())
		}
		_, err := time.Parse("2006/01/02 15:04:05", string(parts[1]))
		check(err)
		_, err = time.ParseDuration(string(parts[2]))
		check(err)
		n++
	}
	check(scan.Err())
	if n != want {
		panic(fmt.Sprintf("got %d access records, expected %d", n, want))
	}
	fmt.Printf("access_records=%d\n", n)
}

func requests(cases []apiCase) [][]byte {
	var req [][]byte
	if len(cases) > 0 {
		for _, c := range cases {
			req = append(req, []byte(c.req))
		}
	} else if *match {
		for _, s := range topics {
			req = append(req, []byte(s+"\n"))
		}
	} else {
		for _, path := range []string{"/", "/health"} {
			req = append(req, []byte("GET "+path+" HTTP/1.1\r\nHost: localhost\r\nUser-Agent: nogc-load\r\n\r\n"))
		}
	}
	return req
}

// Keep the wire image including CRLF, header order and Date. http-echo
// emits fixed-length responses for the two small GETs in this workload.
func (c *conn) exchange(req []byte) string {
	n, err := c.Write(req)
	check(err)
	if n != len(req) {
		panic("short write")
	}
	if *match {
		var b [2]byte
		_, err = io.ReadFull(c.r, b[:])
		check(err)
		return string(b[:])
	}
	var raw strings.Builder
	length := -1
	for {
		line, err := c.r.ReadString('\n')
		check(err)
		raw.WriteString(line)
		if line == "\r\n" {
			break
		}
		if v, ok := strings.CutPrefix(line, "Content-Length: "); ok {
			length, err = strconv.Atoi(strings.TrimSpace(v))
			check(err)
		}
		if raw.Len() > 8192 {
			panic("oversized header")
		}
	}
	if length < 0 || length > 8192 {
		panic("unexpected length")
	}
	b := make([]byte, length)
	_, err = io.ReadFull(c.r, b)
	check(err)
	raw.Write(b)
	return raw.String()
}

type response struct {
	index int
	wire  string
}

func main() {
	flag.Parse()
	if *server == "" || !*match && *reference == "" {
		panic("supply -server and either -reference or -match")
	}
	if *clients < 1 || *match && *clients > 4 || *count < 10 || *count%10 != 0 || (*count/10)%*clients != 0 {
		panic("use n divisible by ten times the client count and at most four clients for routefilter")
	}
	if *reconnect < 0 || *match && (*reconnect != 0 || *alternate) {
		panic("reconnect must be nonnegative and HTTP options require http-echo")
	}
	var cases []apiCase
	if *api != "" {
		if *match || *alternate {
			panic("-api rotates requests automatically and requires HTTP")
		}
		cases = apiCases(*api)
	}
	var logFile *os.File
	if *accessLog != "" {
		if *match || *api != "" {
			panic("-accesslog requires http-echo")
		}
		var err error
		logFile, err = os.OpenFile(*accessLog, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		check(err)
		defer logFile.Close()
	}
	req := requests(cases)
	valid := make(map[response]bool)
	stop, done := make(chan struct{}), make(chan struct{})
	if *match {
		for i, s := range answers {
			valid[response{i, s}] = true
		}
		close(done)
	} else {
		ref := start(*reference, nil)
		defer ref.stop()
		c := dial(ref)
		defer c.Close()
		// Sample a dictionary of complete replies per path. Date changes
		// once a second. A gap in the reference fails closed on a mismatch.
		bodies := []string{"\r\n\r\ngo-nogc\n", "\r\n\r\n{\"status\":\"ok\"}\n"}
		sample := func() {
			for i, r := range req {
				wire := c.exchange(r)
				if len(cases) > 0 {
					v := cases[i]
					if !strings.HasPrefix(wire, v.status) || !strings.HasSuffix(wire, v.body) || !strings.Contains(wire, "\r\nContent-Type: application/json\r\n") {
						panic(wire)
					}
				} else if !strings.HasPrefix(wire, "HTTP/1.1 200 OK\r\n") || !strings.HasSuffix(wire, bodies[i]) {
					panic(wire)
				}
				valid[response{i, wire}] = true
			}
		}
		sample()
		go func() {
			defer close(done)
			t := time.NewTicker(5 * time.Millisecond)
			defer t.Stop()
			for {
				select {
				case <-stop:
					sample()
					return
				case <-t.C:
					sample()
				}
			}
		}()
	}
	p := start(*server, logFile)
	defer p.stop()
	workers := make([]*conn, *clients)
	seen := make([]map[response]int, *clients)
	for i := range workers {
		workers[i] = dial(p)
		seen[i] = make(map[response]int)
	}
	times := make([]int64, *count)
	rss := []int{p.rss()}
	var elapsed time.Duration
	batch := *count / 10
	for round := range 10 {
		var wg sync.WaitGroup
		start := time.Now()
		for i, c := range workers {
			wg.Go(func() {
				for j := round*batch + i; j < (round+1)*batch; j += len(workers) {
					seq := j / len(workers)
					k := j % len(req)
					if *alternate || len(cases) > 0 {
						k = (i + seq) % len(req)
					}
					request := req[k]
					var expected string
					if *api == "post-unique" {
						// Fixed width preserves both Content-Length headers.
						tag := fmt.Sprintf("tag-%019d", j+1)
						request = []byte(strings.ReplaceAll(cases[k].req, uniqueTag, tag))
						expected = strings.ReplaceAll(cases[k].body, uniqueTag, tag)
					}
					t := time.Now()
					if *reconnect > 0 && seq > 0 && seq%*reconnect == 0 {
						check(c.Close())
						c = dial(p)
						workers[i] = c
					}
					wire := c.exchange(request)
					times[j] = time.Since(t).Nanoseconds()
					if expected != "" {
						// Verify all body bytes before matching the status and
						// headers against the same-length reference template.
						if !strings.HasSuffix(wire, expected) {
							panic(wire)
						}
						wire = wire[:len(wire)-len(expected)] + cases[k].body
					}
					seen[i][response{k, wire}]++
				}
			})
		}
		wg.Wait()
		elapsed += time.Since(start)
		rss = append(rss, p.rss())
	}
	close(stop)
	<-done
	for _, c := range workers {
		check(c.Close())
	}
	p.finish()
	ok, root := 0, 0
	for _, m := range seen {
		for key, n := range m {
			if valid[key] {
				ok += n
				if key.index == 0 {
					root += n
				}
			} else {
				fmt.Printf("unmatched count=%d request=%d raw=%q\n", n, key.index, key.wire)
			}
		}
	}
	if logFile != nil {
		verifyLog(logFile, root)
	}
	if *reconnect > 0 {
		perClient := 1 + (*count / *clients - 1) / *reconnect
		fmt.Printf("connections=%d reconnect=%d alternate=%t\n", *clients*perClient, *reconnect, *alternate)
	}
	slices.Sort(times)
	q := func(rank int) float64 { return float64(times[(rank*len(times)+999)/1000-1]) / 1000 }
	fmt.Printf("n=%d clients=%d exact=%d ops_s=%.0f p50_us=%.3f p99_us=%.3f p999_us=%.3f rss_KiB=%v\n", *count, *clients, ok, float64(*count)/elapsed.Seconds(), q(500), q(990), q(999), rss)
	if ok != *count {
		panic("response mismatch")
	}
}
