# Fiber and Disgo workload

Linux/amd64, Go 1.27.5. This standalone module pins Fiber v3.8.0 and
Disgo v0.20.0. Its dependencies stay outside the toolchain bootstrap.
The first build needs the modules in the cache or access to a Go proxy.
The tests use loopback and synthetic Gateway frames. They require no
credentials, Discord connection, database or external HTTP endpoint.

## Run tests and benchmarks

Start at the fork root after building the toolchain. Set `STOCK_GO` to
the absolute path to the separate official Go 1.27.5 binary.

```sh
set -eu
export GOWORK=off GOTOOLCHAIN=local GOFLAGS= GOEXPERIMENT= CGO_ENABLED=0
export GOMAXPROCS=8 GOGC=100 GOMEMLIMIT=off
unset GOROOT
fork="$PWD/bin/go"
cd misc/nogc/botapi
"$STOCK_GO" mod download
"$STOCK_GO" mod verify
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
"$STOCK_GO" test -c -o "$tmp/stock" .
GOEXPERIMENT=hybridgc "$fork" test -gcflags='-d=httpownership=2' -c -o "$tmp/hybrid" .
for b in stock hybrid; do "$tmp/$b" -test.count=3; done
CGO_ENABLED=1 GOEXPERIMENT=hybridgc "$fork" test -race -count=3 .
for trial in 1 2 3; do
    order="stock hybrid"
    if [ "$trial" = 2 ]; then order="hybrid stock"; fi
    for b in $order; do
        echo "$trial $b"
        "$tmp/$b" -test.run='^$' -test.bench='^BenchmarkGateway' -test.benchtime=50000x -test.benchmem
    done
done
"$tmp/hybrid" -test.run='^$' -test.bench='^BenchmarkGatewayFiber$' -test.benchtime=100000x \
    -test.cpuprofile="$tmp/cpu" -test.memprofile="$tmp/mem"
"$fork" tool pprof -top -cum "$tmp/hybrid" "$tmp/cpu"
"$fork" tool pprof -top -alloc_space "$tmp/hybrid" "$tmp/mem"
```

`BenchmarkGateway` decodes a MESSAGE_CREATE, builds role and embed slices
and updates a synchronized eight-guild cache. `BenchmarkGatewayFiber`
also retrieves a sorted status snapshot from the real Fiber listener over
TCP and validates its nested maps, slices and event counts. Each benchmark
uses one process with parallel workers. Percentiles use nearest ranks.
The heap samples include the harness and timing array and run after two
forced collections outside timing. Compare like sample sizes. The serial
POST control uses `go test -run='^$' -bench=Flat -benchtime=30000x -benchmem flat*.go`
with each toolchain. The separate-process POST comparison uses
[`-api slices`](../../../doc/nogc-audit.md#slice-posts-and-bot-workloads).

## Paired 24-hour soak

From the repository root, choose a **new** CSV file accessible to the
current user. Linux must allow the driver to read its own children's
`/proc/PID/smaps_rollup`.

```sh
STOCK_GO=/opt/go1.27.5/bin/go GOMAXPROCS=2 sh misc/nogc/soak.sh \
    -duration 24h -interval 1m -clients 16 -rps 1000 -csv soak.csv
```

The script uses those defaults when the corresponding flags are omitted.
A stock driver runs two independent servers simultaneously on random
loopback ports. Both servers use CGO disabled and the normal collector
with GOGC=100. Each client cycles through a certified JSON GET, a bounded
slice POST, a dynamic map response, a Fiber event POST using Disgo, and
a Fiber status GET. The driver validates every HTTP status and checks
the three net/http bodies exactly. Fiber counters vary under concurrency,
so the driver checks the full decoded snapshot and count consistency.
A timeout or mismatch fails the run. Ctrl-C requests a final partial sample.

The target rate applies **per server**. Clients skip missed ticks and
never issue overlapping requests on one worker. Use `-rps 0` for closed-loop
saturation. Compare actual rates and per-request deltas before drawing
conclusions. The two servers and driver compete for the same host.

The first row per build is a baseline after checking each route. Each
subsequent pair shares a UTC boundary. Snapshots are sampled sequentially
over pipes while traffic continues. RSS is in KiB. HeapAlloc is a live
snapshot including uncollected garbage. NumGC, PauseTotalNs, Mallocs
and TotalAlloc are cumulative since process start. Rates, route counts
and HTTP latencies are per interval. Latency spans client.Do through
reading and closing the body, excluding validation. Histogram upper
bounds use 1 µs bins through 10 ms and 1 ms bins above that. The driver
flushes and syncs each pair without keeping per-request samples.
A complete default run has 2,882 data rows. Inspect RSS and heap minima
after warm-up alongside throughput and GC deltas. A short run cannot
rule out slow growth.
