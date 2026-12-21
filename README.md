# go-nogc

A fork of [Go 1.27.5](https://github.com/golang/go/commit/f5502b774a978526436e7e00b1ddcdd37467d183)
that reuses memory without new syntax, lifetime annotations or manual frees.
Choose a memory policy when building the application. An unset
`GOEXPERIMENT` keeps the standard collector and leaves these experiments off.

## Choose a profile

| Profile | Collector | What happens when ownership is unclear | Use case |
| --- | --- | --- | --- |
| [hybridgc](doc/nogc-audit.md#hybrid-gc-on-linuxamd64) | Active | Ordinary Go heap and object lifetimes | Evaluate long-running services with a mix of private and shared state |
| [processheap](doc/processheap.md) | Disabled | Heap allocations survive until process exit | Short-lived jobs with a measured memory budget |
| [nogc](doc/nogc.md) | Absent from audited executables | Compilation or linking fails for unsupported operations | Small, bounded programs with reviewed dependencies |

All three profiles are experimental and mutually exclusive. Start with
`hybridgc` for a general Go application. Test your own dependencies,
request distributions and memory limits before deployment. An active GC
can reclaim unreachable heap objects. It cannot bound a growing cache
or correct an unsound ownership decision.

## Design Philosophy & Trade-offs

`GOEXPERIMENT=hybridgc` is opt-in. Developers write ordinary Go without
lifetime annotations or manual releases. The compiler uses escape analysis
and additional checks on aliases, control flow and calls. It does not solve
the halting problem or infer arbitrary lifetimes. If a value might outlive
its owner, normal Go allocation rules apply. Heap objects retain the usual
collector, stack maps and write barriers.

A local byte slice can qualify for reuse in a command-line tool or a server.
The decision does not depend on a router or third-party import path. Small
maps that already fit on the stack keep Go's usual optimization. For some
heap-bound `map[string]T` values the compiler can also prove that the only
external use is synchronous standard-library JSON encoding. Unknown calls,
captured maps and unsupported element types skip this cache.

The cost moves into compiler analysis, runtime caches and maintenance of
standard-library contracts. A cache can retain capacity. A proof can miss
a safe reuse opportunity. Neither speedups nor smaller binaries are guaranteed.

## Hybrid GC targets

| Target | api and botapi | Native execution | Byte regions | HTTP/1 and TCP slot reuse |
| --- | --- | --- | --- | --- |
| linux/amd64 | Built and tested locally | ✅ [Verified in CI](https://github.com/neevets/go-nogc/actions/runs/50770902395/job/156681917987) | Static pool and OS fallback | Eligible |
| linux/arm64 | Cross-linked and built natively | ✅ [Verified in CI](https://github.com/neevets/go-nogc/actions/runs/50770902395/job/156681916944) | Static pool and GC fallback | Off |
| darwin/amd64 | Cross-linked and built natively | ✅ [Verified in CI](https://github.com/neevets/go-nogc/actions/runs/50770902395/job/156682006658) | Static pool and GC fallback | Off |
| darwin/arm64 | Cross-linked and built natively | ✅ [Verified in CI](https://github.com/neevets/go-nogc/actions/runs/50770902395/job/156681914255) | Static pool and GC fallback | Off |
| windows/amd64 | Cross-linked and built natively | ✅ [Verified in CI](https://github.com/neevets/go-nogc/actions/runs/50770902395/job/156681985649) | Static pool and GC fallback | Off |

The [native workflow](.github/workflows/multiplatform-verify.yml) built the fork with Go 1.26.12 on
[five GitHub-hosted runners](https://github.com/neevets/go-nogc/actions/runs/50770902395). Each runner checked that the
host and target architectures matched. It inspected the map and packet
binaries for the expected hybrid memory helpers, then ran both probes.
It also built `api`, ran the `botapi` tests and sampled the worker once.
The build times below were measured separately on Linux/amd64.

All five targets support typed per-P map reuse. Only Linux/amd64 uses
the native HTTP/1 and TCP slot optimizations. The paired soak controller
reads Linux process statistics. The macOS and Windows builds expose
the worker only.

The [Linux/amd64 stress tests](doc/nogc-audit.md#gc-stress-fuzzing-and-self-hosting)
passed under `GOGC=1`. Separate JSON and HTTP fuzz runs found no failures.
Two successive `hybridgc` builds produced byte-identical `go`, `compile`,
`asm` and `link` binaries. Caddy v2.11.9 served 10,000 simultaneous proxy
requests with every response verified.

## Compile-time & Binary Overhead

Median of five Linux/amd64 builds per cell. Each warm build immediately
followed its cold build with the same cache and a fresh output path.
Positive changes mean more time or more bytes.

| Workload | Metric | Go 1.27.5 | hybridgc | Change |
| --- | --- | ---: | ---: | ---: |
| api | Cold ms | 7,025.34 | 6,891.41 | -133.93 (-1.91%) |
| api | Warm ms | 286.49 | 278.89 | -7.60 (-2.65%) |
| api | Binary bytes | 9,848,046 | 9,933,601 | +85,555 (+0.87%) |
| botapi | Cold ms | 10,413.79 | 12,207.64 | +1,793.85 (+17.23%) |
| botapi | Warm ms | 446.67 | 574.12 | +127.45 (+28.53%) |
| botapi | Binary bytes | 15,998,978 | 16,110,306 | +111,328 (+0.70%) |

[All 40 builds](doc/nogc-buildcost.csv) · [Measurement script](misc/nogc/buildcost.py) · [Cross-build checks](misc/nogc/cross-hybrid.sh)

The API median fell slightly in both cases. The larger dependency graph
showed a regression of 1.79 s cold and 127 ms warm. Both binaries grew
by less than 1%. These results do not support a blanket claim of negligible
build cost.

These are end-to-end wall times. Cold builds include dependencies and
linking. Warm builds may skip compilation entirely. Neither isolates the
time spent in escape analysis. Five trials on a shared host cannot establish
a universal millisecond overhead.

## Build from source

On Linux/amd64, start at the checkout root with a compatible Go bootstrap
toolchain on PATH. The measurements used Go 1.26.12 for bootstrap.

```sh
export GOEXPERIMENT= GOTOOLCHAIN=local
export GOROOT_BOOTSTRAP="$(go env GOROOT)"
export GOCACHE="$(mktemp -d)"
(cd src && bash make.bash)
export FORK_GO="$PWD/bin/go"
"$FORK_GO" version

GOEXPERIMENT=hybridgc "$FORK_GO" build -o /tmp/hybrid-api misc/nogc/api/main.go
dir=src/cmd/compile/internal/test/testdata/nogc
CGO_ENABLED=0 GOEXPERIMENT=processheap "$FORK_GO" build -o /tmp/job "$dir/packet/main.go"
CGO_ENABLED=0 GOEXPERIMENT=nogc "$FORK_GO" build -o /tmp/packet "$dir/packet/main.go"
```

From an existing module, run `GOEXPERIMENT=hybridgc "$FORK_GO" build ./...`.
Use `-gcflags='-d=httpownership=2'` to see which handlers the compiler
accepts. [Build instructions and compiler flags](doc/nogc.md) cover the
individual optimizations.

## hybridgc — JSON slices and application workloads

Hybrid can reuse JSON scratch space for private HTTP/1 records containing
`[]string`, `[]int`, `[]bool` and slices of simple records. Backing arrays
keep their normal Go lifetime. A handler that might publish the decoded
data stays on the ordinary path.

| Slice POST, 16 clients, median of three one-million-request runs | Go 1.27.5 | hybridgc |
| --- | ---: | ---: |
| Requests/s | 81,497 | 120,823 |
| Server allocations/request | 44.85 | 5.99 |
| GC cycles | 1,527 | 96 |
| p50 / p99 / p99.9 µs | 119 / 1,456 / 3,774 | 93 / 707 / 2,438 |
| Final server RSS KiB | 14,580 | 14,684 |

All six million replies matched the Go reference. The hybrid server
retained about 74 KiB more heap after two collections. In the serial
control, hybrid won five of nine pairs with a median of 34.599 µs
versus 39.277 µs. A separate mixed run over ten million requests per
server saw 69.46% fewer collections and an 11.26% lower p99.9. The
earlier long run below had a worse tail. Timing varies across runs.

With **Fiber v3.8.0 and Disgo v0.20.0** and simulated Gateway events,
hybrid cut combined allocations by about 15% in two six-pair series.
The median fell from 200 to 169.5 allocations at 100,000 operations
and from 198 to 168 at 200,000. Time per operation was 0.68% higher
and 0.57% lower respectively. Tail latency varied between runs.
See the [map ownership limits and paired results](doc/nogc-audit.md#local-json-maps-and-fiber).

[Methods, limits and results](doc/nogc-audit.md#slice-posts-and-bot-workloads)
· [Raw HTTP trials](doc/nogc-hybrid.csv)
· [Fiber and Disgo trials](doc/nogc-botapi.csv)

Run the [paired soak kit](misc/nogc/botapi/README.md#paired-24-hour-soak)
after bootstrapping the fork. Set the official binary path and use a
new CSV name. By default it runs two local servers for 24 hours and
samples once a minute.

```sh
STOCK_GO=/opt/go1.27.5/bin/go sh misc/nogc/soak.sh -csv soak.csv
```

### 24-hour paired soak

The [published 24-hour run](doc/nogc-soak.csv) built `0aa9008` and ran both servers
side by side on an Oracle Cloud Linux/amd64 VM from 20 December
19:00:14 UTC to 21 December 19:00:14 UTC, with `-duration 24h
-interval 1m -clients 16 -rps 250` and `GOMAXPROCS=2`. Together they
served 43,189,476 requests. The controller, which checks every response,
ran to completion and wrote 1,440 samples per build. Route totals matched
in every sample and the cumulative counters never decreased. A
production Discord bot shared the host throughout.

| 24 hours at 250 requests/s per build | Go 1.27.5 | hybridgc | Change |
| --- | ---: | ---: | ---: |
| Requests served | 21,594,658 | 21,594,818 | +0.00% |
| RSS first sample | 17,116 KiB | 16,984 KiB | −0.77% |
| RSS mean | 13,539 KiB | 13,668 KiB | +0.95% |
| RSS final | 12,452 KiB | 12,668 KiB | +1.73% |
| RSS maximum | 18,120 KiB | 18,396 KiB | +1.52% |
| Mallocs per request | 34.86 | 21.64 | −37.93% |
| TotalAlloc | 68.75 GiB | 54.94 GiB | −20.08% |
| TotalAlloc per request | 3,418 B | 2,732 B | −20.09% |
| NumGC | 26,532 | 21,792 | −17.87% |
| PauseTotalNs | 25.905 s | 19.238 s | −25.74% |
| Mean pause per cycle | 0.976 ms | 0.883 ms | −9.58% |
| p50, median minute | 2,438 µs | 2,280 µs | −6.48% |
| p99, median minute | 5,750 µs | 5,381 µs | −6.42% |
| p99.9, median minute | 20,500 µs | 15,000 µs | −26.83% |
| p99.9, worst minute | 196,000 µs | 202,000 µs | +3.06% |

Counters are deltas from the initial sample to the final one. Latency
rows summarize the 1,440 one-minute percentiles. Values of 10 ms and
above are rounded to whole milliseconds, so the p99.9 change is coarse.
Both builds had their worst minute at 00:07 UTC and their RSS fell
by 3–4 MiB at 00:08, which points to host activity rather than either
runtime. From hour 8 to the end, RSS rose by about 0.5 MiB in both
builds while the median HeapAlloc stayed flat near 2.3 MB. Throughput
was identical, so the target rate set the pace, not either server. The
run used one host and one build of each toolchain. Repeat it on your own
hardware and traffic before drawing conclusions.

## hybridgc — mixed HTTP traffic

The following graph and table are the earlier baseline at `439bc3b`.

The compiler reuses eligible byte buffers, request storage and JSON
scratch space. Complex routes keep the normal Go heap, write barriers and
stack maps. On the [local HTTP/1.1 fixture](misc/nogc/api/main.go), every
connection alternated between certified and dynamic handlers.

| Median per million requests, three runs | Go 1.27.5 | hybridgc | Change |
| --- | ---: | ---: | ---: |
| GC cycles | 1,154 | 402 | −65.16% |
| Heap allocations | 33,658,559 | 10,021,077 | −70.23% |
| Requests/s | 147,819 | 156,446 | +5.84% |
| p50 | 84.747 µs | 85.497 µs | +0.88% |
| p99 | 466.566 µs | 392.585 µs | −15.86% |
| p99.9 | 1,416.251 µs | 1,326.679 µs | −6.32% |
| Final server RSS | 14.04 MiB | 14.03 MiB | −0.06% |

![Server memory, GC cycles and allocated bytes on mixed HTTP traffic](doc/nogc-hybrid.svg)

**In short:** both builds use about the same memory, near 14 MiB. The
fork runs the garbage collector 65% less often (402 vs 1,154 cycles) and
allocates 63% less memory per request (1,038 B vs 2,836 B).

In a separate **10 million request** run without restarting the servers,
hybridgc used 65.06% fewer GC cycles but served 5.59% fewer requests/s
and had a 37.28% higher p99.9. Its RSS stayed between 13.92 and 14.51 MiB
after the first million requests. These results show a consistent reduction
in GC activity across the two workloads. The speedup did not persist.

[Method, regressions and reproduction](doc/nogc-audit.md#hybrid-gc-on-linuxamd64)
· [Raw runs](doc/nogc-hybrid.csv)

## processheap — bounded requests

![Earlier processheap measurements with bounded JSON POST bodies](doc/nogc-api.svg)

**In short:** on the left, an earlier build (`d0dcfd6`) grew to 303 MiB
over 100,000 POSTs, while reusing the request body keeps the fork flat at
7.74 MiB. On the right, after 1,000,000 POSTs the fork ends at 7.96 MiB
against 13.75 MiB for Go. Opening a new connection every 10 requests
raises it to 10.16 MiB. This profile never frees ordinary heap memory, so
it only stays flat for small, bounded requests like these
([details](doc/nogc-audit.md#bounded-post-and-json-decoding)).

## nogc — standalone programs

![Release file sizes for packet, library and text probes](doc/nogc-strict.svg)

**In short:** the same three programs are about 1,200 KiB with Go and
28–52 KiB with the fork, roughly 23–42× smaller. This is file size on
disk, not memory use. The trade-off is a restricted runtime: a fixed
stack, a limited set of library calls and simple cooperative workers.
Both builds used the same source and flags and printed the same output
([standalone audit](doc/nogc-audit.md#reproduce),
[Windows console probe](doc/nogc-audit.md#windows-console-probe)).

## Upstream

This is an independent fork. See [upstream Go](https://go.googlesource.com/go),
[official distributions](https://go.dev/dl/), [source installation](https://go.dev/doc/install/source)
and the [BSD-style license](LICENSE).

## Roadmap / Next Steps

- **Generalize goroutine-local arenas beyond `net/http`.** Request-scoped
  regions and slot reuse are wired into the HTTP/1 and TCP paths today.
  The next step is to let other request/response loops (RPC servers,
  WebSocket and Gateway readers, queue consumers) use the same ownership
  checks without package-specific hooks, with the ordinary heap kept as
  the fallback.
- **Rebase onto Go 1.28 and later.** Track upstream releases, rerun the
  hybrid, ownership and standalone regression scripts on each rebase, and
  repeat the paired 24-hour soak against the matching official release.
