# Fiber and Disgo workload

A separate module for Go 1.27.5 that pins Fiber v3.8.0 and Disgo v0.20.0, kept out of the toolchain bootstrap

- The first build needs the modules in the cache or a Go proxy
- Tests use loopback and fake Gateway frames, with no credentials, Discord connection, database or outside HTTP
- The paired controller needs Linux to manage processes and read RSS
- On macOS and Windows only the `-worker` server runs, and cross builds only check linking

## Run tests and benchmarks

Start at the fork root after building the toolchain, and set `STOCK_GO` to the full path of a separate official Go 1.27.5 binary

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
for trial in 1 2 3 4 5 6; do
    order="stock hybrid"
    if [ $((trial % 2)) = 0 ]; then order="hybrid stock"; fi
    for b in $order; do
        echo "$trial $b"
        "$tmp/$b" -test.run='^$' -test.bench='^Benchmark(Gateway|LocalMap|StatusJSON)' -test.benchtime=100000x -test.benchmem
    done
done
"$tmp/hybrid" -test.run='^$' -test.bench='^BenchmarkGatewayFiber$' -test.benchtime=100000x \
    -test.cpuprofile="$tmp/cpu" -test.memprofile="$tmp/mem"
"$fork" tool pprof -top -cum "$tmp/hybrid" "$tmp/cpu"
"$fork" tool pprof -top -alloc_space "$tmp/hybrid" "$tmp/mem"
"$fork" tool pprof -top -alloc_objects "$tmp/hybrid" "$tmp/mem"
"$fork" tool objdump -s 'snowflake/v2.\(\*ID\).UnmarshalJSON' "$tmp/hybrid"
```

- `BenchmarkGateway` decodes a MESSAGE_CREATE, builds role and embed slices and updates a synced cache of eight guilds
- `BenchmarkGatewayFiber` also reads a sorted status snapshot from the real Fiber listener over TCP and checks its maps, slices and counts
- Both use parallel workers in one process, and percentiles use nearest rank
- Heap samples include the harness and timing array and are taken after two forced collections, so only compare runs of the same size
- The serial POST control is `go test -run='^$' -bench=Flat -benchtime=30000x -benchmem flat*.go` with each toolchain
- The POST comparison with separate processes uses [`-api slices`](../../../doc/nogc-audit.md#slice-posts-and-bot-workloads)

## Separate the costs

- `BenchmarkStatusJSON` builds and marshals the status model with no events, HTTP or client decoding
- `BenchmarkLocalMap` measures maps that go straight to Marshal or Encode, and the compiler report should show proofs for `encodeCounts` and `encodeServices`
- The real Fiber handler sends its model through an interface, so it cannot get that proof
- These three serial benchmarks report only time, allocations and bytes per operation

The [audit](../../../doc/nogc-audit.md#local-json-maps-and-fiber) shows the six paired runs from the `maps` series of [the CSV](../../../doc/nogc-botapi.csv)

- For the `repeat` series run the six pairs again with the same binaries, `-test.bench='^BenchmarkGateway'` and `-test.benchtime=200000x`
- Put hybrid first in odd pairs and stock first in even pairs, and keep the two series apart
- The older `5d17517` and `control` series used 50,000 operations and stay only for context

## Paired 24-hour soak

From the repository root pick a **new** CSV file, and make sure Linux lets the driver read `/proc/PID/smaps_rollup` of its own children

```sh
STOCK_GO=/opt/go1.27.5/bin/go GOMAXPROCS=2 sh misc/nogc/soak.sh \
    -duration 24h -interval 1m -clients 16 -rps 1000 -csv soak.csv
```

These are also the defaults when you leave the flags out

- A stock driver runs both servers at the same time on random loopback ports, with cgo off and the normal collector at GOGC=100
- Each client cycles through a certified JSON GET, a bounded slice POST, a dynamic map answer, a Fiber event POST with Disgo and a Fiber status GET
- Every status is checked, the three net/http bodies must match exactly and the Fiber snapshot is checked for consistent counts
- A timeout or mismatch stops the run, and Ctrl-C writes a last partial sample
- The rate is **per server**, clients skip missed ticks and `-rps 0` runs as fast as possible
- The two servers and the driver share the same host, so compare real rates and per-request numbers

What the CSV holds

- The first row per build is a baseline after checking each route, and then each pair of rows shares one UTC time
- RSS is in KiB, HeapAlloc includes garbage not yet collected, and NumGC, PauseTotalNs, Mallocs and TotalAlloc count from process start
- Rates, route counts and latencies are per interval, timed from client.Do until the body is read and closed
- Latency bins are 1 µs up to 10 ms and 1 ms above that
- A full default run has 2,882 data rows, and a short run cannot rule out slow growth
