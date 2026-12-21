# Memory profile audits

Each profile has its own rules, and this page holds the evidence for [hybridgc](#hybrid-gc-on-linuxamd64), the [standalone nogc target](#standalone-packet-audit-on-linuxamd64) and the [earlier processheap and third-party measurements](#third-party-load-audit)

## How it is designed

- `GOEXPERIMENT=hybridgc` is opt-in, and you keep writing normal Go with no lifetime annotations or manual frees
- The compiler uses escape analysis plus extra checks on aliases, control flow and calls, and when a value might outlive its owner it uses normal Go allocation
- The heap keeps the usual collector, stack maps and write barriers
- A local byte slice can be reused in any program, and the decision never depends on a router or a package name
- Some `map[string]T` values can be reused when the only outside use is synchronous JSON encoding from the standard library
- The cost moves into compiler analysis, runtime caches and keeping standard library contracts, so a cache can hold capacity and a proof can miss a safe case
- Faster programs or smaller binaries are not guaranteed

## Hybrid GC targets

| Target | api and botapi | Runs natively | Byte regions | HTTP/1 and TCP slot reuse |
| --- | --- | --- | --- | --- |
| linux/amd64 | Built and tested locally | Yes, [checked in CI](https://github.com/neevets/go-nogc/actions/runs/50770902395/job/156681917987) | Static pool and OS fallback | Yes |
| linux/arm64 | Cross-linked and built natively | Yes, [checked in CI](https://github.com/neevets/go-nogc/actions/runs/50770902395/job/156681916944) | Static pool and GC fallback | No |
| darwin/amd64 | Cross-linked and built natively | Yes, [checked in CI](https://github.com/neevets/go-nogc/actions/runs/50770902395/job/156682006658) | Static pool and GC fallback | No |
| darwin/arm64 | Cross-linked and built natively | Yes, [checked in CI](https://github.com/neevets/go-nogc/actions/runs/50770902395/job/156681914255) | Static pool and GC fallback | No |
| windows/amd64 | Cross-linked and built natively | Yes, [checked in CI](https://github.com/neevets/go-nogc/actions/runs/50770902395/job/156681985649) | Static pool and GC fallback | No |

- The [native workflow](../.github/workflows/multiplatform-verify.yml) built the fork with Go 1.26.12 on [five GitHub runners](https://github.com/neevets/go-nogc/actions/runs/50770902395), checked the helper symbols, ran both probes, built `api` and ran the `botapi` tests
- All five targets reuse typed maps per P, and only Linux/amd64 has the HTTP/1 and TCP slot reuse
- The soak controller reads Linux process stats, so on macOS and Windows only the worker runs

## Build cost

Median of five Linux/amd64 builds per cell, where a warm build comes right after a cold one with the same cache, and a positive change means slower or bigger

| Workload | Metric | Go 1.27.5 | hybridgc | Change |
| --- | --- | ---: | ---: | ---: |
| api | Cold ms | 7,025.34 | 6,891.41 | -133.93, -1.91% |
| api | Warm ms | 286.49 | 278.89 | -7.60, -2.65% |
| api | Binary bytes | 9,848,046 | 9,933,601 | +85,555, +0.87% |
| botapi | Cold ms | 10,413.79 | 12,207.64 | +1,793.85, +17.23% |
| botapi | Warm ms | 446.67 | 574.12 | +127.45, +28.53% |
| botapi | Binary bytes | 15,998,978 | 16,110,306 | +111,328, +0.70% |

[All 40 builds](nogc-buildcost.csv), [measurement script](../misc/nogc/buildcost.py) and [cross-build checks](../misc/nogc/cross-hybrid.sh)

- The small API built a bit faster, the bigger bot API built 1.79 s slower cold and 127 ms slower warm, and both binaries grew less than 1%
- So build cost is not always negligible
- These are wall times for the whole build, and they do not isolate escape analysis

### Reproduction

The script prefetches modules, turns the proxy off while timing, alternates toolchain order and uses a new GOCACHE for each build, with GOMAXPROCS=8, GOAMD64=v1, CGO_ENABLED=0 and `-trimpath -buildvcs=false` on a shared AMD EPYC 9V45

```sh
STOCK_GO=/opt/go1.27.5/bin/go python3 misc/nogc/buildcost.py > builds.csv
sh misc/nogc/cross-hybrid.sh
```

The cross-build script checks the map and region helpers and makes sure the Linux/amd64-only helpers stay out of the portable binaries

## Hybrid GC on Linux/amd64

- `GOEXPERIMENT=hybridgc` keeps the Go scheduler, collector, stack maps and write barriers, and adds local and HTTP/1 reuse with no new syntax
- It cannot be combined with `processheap` or `nogc`, and a manual `goexperiment.hybridgc` build tag is rejected
- Hybrid builds get their own entries in the build cache

### GC stress, fuzzing and self-hosting

Run on Linux/amd64 with Go 1.27.5, `GOMAXPROCS=2` and cgo off except for the race build, with the compiler at [70215fac](https://github.com/neevets/go-nogc/commit/70215facaadcb644b5711e57a741cb73b88a6b81)

| Check | Result |
| --- | --- |
| GC stress | `encoding/json`, `misc/nogc/botapi`, `hybridmap` and `net/http -short` passed with `GOGC=1` and `GODEBUG=gccheckmark=1,clobberfree=1,invalidptr=1`, and the request arena kept 10,000 snapshots across 20,000 loans, 10,000 spills and 90 GC cycles |
| Fuzzing | Three minutes per target, `FuzzUnmarshalJSON` ran 522,188 times and `FuzzHybridJSONSlot` 65,338 times with no failure |
| Self-hosting | All four stage 2 and stage 3 tools matched byte for byte |
| Caddy | Caddy v2.11.9 handled 10,000 reverse proxy requests at once, all correct, with no panic |

- The [HTTP fuzz test](../src/net/http/requestjson_fuzz_linux_amd64_test.go) sends two POSTs on one connection and compares the answers with a decoder outside the handler, for bodies from 1 to 8,192 bytes
- Seeds include broken JSON, cut arrays and invalid UTF-8, and they also passed under GC stress and the race detector
- These tests cover specific workloads and cannot rule out every dangling pointer or stale read

#### Reproducing the GC and fuzz tests

```sh
export GOROOT="$PWD" GOTOOLCHAIN=local GOEXPERIMENT=hybridgc CGO_ENABLED=0 GOMAXPROCS=2
go="$GOROOT/bin/go"
stress='env GOGC=1 GODEBUG=gccheckmark=1,clobberfree=1,invalidptr=1 GOEXPERIMENT=hybridgc'
"$go" test -count=1 -exec="$stress" encoding/json
(cd misc/nogc/botapi && "$go" test -mod=readonly -count=1 -exec="$stress" ./...)
"$go" test -count=1 -exec="$stress" -short net/http
"$go" test -count=1 -exec="$stress" -short -tags=httpownershiptest \
  -run '^Test(HTTPPrivate|Hybrid|RequestArena)|^FuzzHybridJSONSlot$' net/http encoding/json
CGO_ENABLED=1 "$go" test -race -count=1 -tags=httpownershiptest \
  -run '^(FuzzHybridJSONSlot|TestHybridJSONMapTraffic|TestHTTPPrivateJSONRetention)$' net/http
dir=src/cmd/compile/internal/test/testdata/nogc
"$go" run -exec="$stress" "$dir/hybridmap/main.go"
"$go" run -exec="$stress" -tags=processheapstats "$dir/requestarena/main.go"
(cd src/encoding/json && "$go" test -run='^$' -fuzz=FuzzUnmarshal -fuzztime=3m -parallel=1 .)
(cd src/net/http && "$go" test -tags=httpownershiptest -run='^$' \
  -fuzz='^FuzzHybridJSONSlot$' -fuzztime=3m -parallel=1 .)
```

#### Comparing independent toolchain builds

Stage 1 is built with stock Go 1.27.5, and each later stage uses the previous stage's tools with `GOEXPERIMENT=hybridgc` and `-a`, so stages 2 and 3 must match

| Binary | SHA-256 for stages 2 and 3 |
| --- | --- |
| `go` | `a0d45e7177c5fbfdbb14d684d59cd37e44828f05dc9fcb820898759bfbb396a2` |
| `compile` | `f9b899def416739a4b7a0230b23b297febb36d41cf6d8245d4bb3f071b541b89` |
| `asm` | `113da303a9e33531f7451cb422c3c2fae98364103fd00ce6f1830540ce4154d8` |
| `link` | `6d86b490d7fe9355c50dce5479cfdea1c0bc437137b84fe4a59821e2e7cc413b` |

Set `GOROOT_BOOTSTRAP` to a stock Go 1.27.5 and run this in a fresh shell from the repository root

```bash
set -eu
export GOTOOLCHAIN=local GOENV=off CGO_ENABLED=0 GOMAXPROCS=2 GOEXPERIMENT=
export GOROOT="$PWD" GOROOT_BOOTSTRAP
(cd src && bash make.bash)
export GOEXPERIMENT=hybridgc
work=$(mktemp -d)
tools=pkg/tool/linux_amd64
for n in 2 3; do
    out="$work/s$n"
    mkdir -p "$out/bin" "$out/$tools" "$out/raw"
    for path in src lib pkg/include VERSION go.env; do
        ln -s "$PWD/$path" "$out/$path"
    done
    go="$GOROOT/bin/go"
    (cd "$GOROOT/src" && "$go" build -a -trimpath -buildvcs=false \
        -o "$out/raw/" cmd/go cmd/asm cmd/compile cmd/link)
    ln "$out/raw/go" "$out/bin/go"
    for tool in asm compile link; do ln "$out/raw/$tool" "$out/$tools/$tool"; done
    if [ "$n" = 2 ]; then
        (cd "$GOROOT/src" && "$go" build -trimpath -buildvcs=false -o "$out/$tools/preprofile" cmd/preprofile)
    fi
    (cd "$out/raw" && sha256sum go compile asm link) > "$out/sha256.txt"
    export GOROOT="$out"
done
diff -u "$work/s2/sha256.txt" "$work/s3/sha256.txt"
for tool in go compile asm link; do cmp "$work/s2/raw/$tool" "$work/s3/raw/$tool"; done
```

#### Caddy reverse proxy

- The [Caddy check](../misc/nogc/caddycheck/caddy_test.go) builds Caddy [`v2.11.9`](https://github.com/caddyserver/caddy/tree/v2.11.9) with hybridgc and uses stock Go for the client and upstream
- The upstream holds every answer until 10,000 requests are open at once, then the client checks every status and JSON ID
- It also checks a static file, server output for panics and a clean shutdown

Set `STOCK_GO` to the stock Go binary, with a file descriptor limit of 16,384

```sh
out=$(mktemp -d)
export GOMAXPROCS=2
GOBIN="$out" CGO_ENABLED=0 GOTOOLCHAIN=local GOEXPERIMENT=hybridgc \
  ./bin/go install -buildvcs=false github.com/caddyserver/caddy/v2/cmd/caddy@v2.11.9
(cd misc/nogc/caddycheck && unset GOROOT && \
  CADDY_BIN="$out/caddy" GOEXPERIMENT= CGO_ENABLED=0 GOTOOLCHAIN=local \
  "$STOCK_GO" test -count=1 -v -timeout=4m .)
```

### Memory and ownership

- The compiler turns on `nogcstack` and `nogcregion=2` for app code, and only proven pointer-free bytes and snapshots use raw regions
- The serving goroutine can borrow a lazy 64 KiB slab, oversized requests use the per-function allocator and child goroutines never inherit the loan
- `httpownership=1` runs the handler analysis on its own, and an unknown handler keeps a normal request, see the [ownership rules](#http1-request-ownership) and [bounded POST limits](#bounded-post-and-json-decoding)
- A proven JSON encode or decode borrows one typed scratch record from its connection, all its pointers stay visible to the collector and it is cleared before reuse
- Buffers above 64 KiB are dropped, errors throw the record away and decoded text uses a separate 4 KiB buffer cleared at the end of the request
- This skips shared pool lookups without pinning a goroutine to a P, and the numbers below do not isolate the speed of this change

### Local JSON maps and Fiber

#### What the compiler can prove

- On Linux/amd64 with JSON v2, up to four maps per function with a constant hint of 0 to 8 can be reused
- Keys must be `string`, and values `int`, `string`, `bool` or a simple record of those that fits in a map slot
- The map can only be indexed, measured with `len` and encoded right away with `json.Marshal` or `json.NewEncoder(w).Encode`
- Reassigning, returning, aliasing, capturing, publishing or passing it to unknown code all turn reuse off
- Each P keeps at most four idle maps, exact type identity guards reuse, a map is cleared with write barriers on release and a grown map goes back to the GC
- No raw region ever holds Go pointers

The [fixture](../src/cmd/compile/internal/test/testdata/nogc/hybridmap/main.go) covers scalar and service maps, retained maps, goroutines, early return, nested writes, panic, GC and growth past eight keys

#### Why the earlier 22% gap was inconclusive

- We repeated [the earlier comparison](#fiber-v380-and-disgo-v0200) with the same binaries, and Go took 29.023 µs per op while hybrid took 27.943, so the gap flipped
- There was some real waste: Disgo's snowflake decoder registered four stack defers for comparisons Go already handled as temporary views
- The planner now skips plain comparisons and read-only map lookups, so that decoder has one cleanup and no stack defers
- Fiber's handler still passes `cache.status()` to an opaque interface, so those maps never enter the P cache, and instead sorted encoding of string maps got faster

#### Paired benchmark results

Real Fiber v3.8.0 and Disgo v0.20.0 with synthetic Gateway messages using these [commands](../misc/nogc/botapi/README.md#run-tests-and-benchmarks), six fresh processes of 100,000 operations per build, GOMAXPROCS=8, medians on a shared AMD EPYC 9V45

| Workload | Build | ns/op | B/op | Allocations/op | Heap before to after, B | p50 µs | p99 µs | p99.9 µs |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Gateway | Go 1.27.5 | 3,810.5 | 3,346 | 22 | 1,311,368 to 1,343,304 | 10.975 | 385.1 | 1,602 |
| Gateway | hybridgc | 3,581 | 3,347 | 22 | 1,316,280 to 1,346,616 | 11.225 | 358.3 | 1,137.5 |
| Gateway + Fiber | Go 1.27.5 | 32,698.5 | 18,496.5 | 200 | 1,423,308 to 1,689,484 | 122.05 | 1,642.5 | 4,467 |
| Gateway + Fiber | hybridgc | 32,919.5 | 17,920.5 | 169.5 | 1,425,140 to 1,709,624 | 120.55 | 1,802.5 | 4,793 |

- The combined workload made 15.25% fewer allocations and 3.11% fewer bytes
- Time per op was 0.68% higher, p50 fell 1.23% and p99 and p99.9 rose 9.74% and 7.30%

| Serial workload | Go to hybrid ns/op | Go to hybrid B/op | Go to hybrid allocations/op |
| --- | ---: | ---: | ---: |
| Status snapshot + Marshal | 6,976.5 to 6,944 | 3,589 to 3,525 | 32 to 24 |
| Local map of counts + Marshal | 562.65 to 436.15 | 328 to 56 | 8 to 4 |
| Local map of services + Encode | 746.9 to 539.1 | 536 to 72 | 6 to 4 |

No region cleanup showed up in the CPU profile, which still does not prove zero overhead

#### Repeat with 200,000 operations

Six more pairs in a new session with the same binaries, kept apart because absolute times moved a lot

| Workload | Build | ns/op | B/op | Allocations/op | Heap before to after, B | p50 µs | p99 µs | p99.9 µs |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Gateway | Go 1.27.5 | 2,992.5 | 3,341 | 22 | 2,114,080 to 2,149,456 | 10.0525 | 285.15 | 1,318.5 |
| Gateway | hybridgc | 3,042.5 | 3,341 | 22 | 2,117,648 to 2,156,480 | 10.52 | 276.7 | 1,096.05 |
| Gateway + Fiber | Go 1.27.5 | 20,931 | 18,121 | 198 | 2,230,704 to 2,503,164 | 86.265 | 1,146.5 | 3,849 |
| Gateway + Fiber | hybridgc | 20,812.5 | 17,590 | 168 | 2,236,976 to 2,529,100 | 86.69 | 1,065.5 | 3,291.5 |

- Allocations fell 15.15% again, which was the only result that held in both series
- This time p99 fell 7.06% and p99.9 fell 14.48%, so latency is not a clear win either way
- The [raw CSV](nogc-botapi.csv) labels the series `5d17517`, `control`, `lookup`, `skip-temporaries`, `maps` and `repeat`

### Slice POSTs and bot workloads

These are the baseline at `5d17517`, and [the map results](#local-json-maps-and-fiber) are the later comparison

- The compiler can prove one level of plain slices of `string`, `int` and `bool`, or of simple records of those, with no methods and 1 to 256 bytes per record
- Decode needs a local destination, a bounded MaxBytesReader and an immediate Decode
- Assigning a slice field before decoding, keeping a decoded field or capturing the destination turns reuse off
- The slot caches the typed record, while the slice backing arrays keep their normal Go lifetime

#### Serial POST and the EOF watcher

One client and a real loopback server in the same process, 30,000 checked POSTs per run, see the [test](../misc/nogc/botapi/flat_test.go)

| Serial control | Trials | Median µs/op | B/op | Allocations/op |
| --- | ---: | ---: | ---: | ---: |
| Go 1.27.5 | 9 | 39.277 | 9,426 | 107 |
| hybridgc | 9 | 34.599 | 6,850 | 77 |
| hybridgc before tuning | 3 | 59.888 | 6,764 | 78 |
| hybridgc with handler proof disabled | 3 | 46.947 | 9,486 | 107 |

- Hybrid won five of nine pairs with a median difference of -5.679 µs, but the overlap is too big to promise a serial speedup, see the [first trials](nogc-serial.csv)
- Most of the earlier slowdown came from the read handoff, so a bounded private POST now starts the normal background read at EOF

#### Separate server and load generator

Three pairs of one million POSTs per build, 16 connections, with a stock Go 1.27.5 process as the reference, and all six million responses matched, see the [`slices` rows](nogc-hybrid.csv)

| Per million slice POSTs | Go 1.27.5 | hybridgc | Change |
| --- | ---: | ---: | ---: |
| Requests/s | 81,497 | 120,823 | +48.25% |
| p50 µs | 119.154 | 93.113 | -21.85% |
| p99 µs | 1,456.321 | 706.525 | -51.49% |
| p99.9 µs | 3,773.760 | 2,437.520 | -35.41% |
| GC cycles | 1,527 | 96 | -93.71% |
| Heap allocations | 44,846,533 | 5,994,781 | -86.63% |
| Allocated bytes | 3,694,104,216 | 273,142,288 | -92.61% |
| Heap after two collections, bytes | 554,736 | 630,552 | +13.67% |
| Final RSS KiB | 14,580 | 14,684 | +0.71% |

Throughput ranged from 72,039 to 82,225 for Go and 101,480 to 145,740 for hybrid, so the host and client affect these numbers

#### Mixed traffic after tuning

One pair of ten million mixed requests per server, Go first, all 20 million responses matched, in the `mixed-recheck` rows

| 10M mixed | Requests/s | p50 µs | p99 µs | p99.9 µs | NumGC | Final RSS KiB |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Go 1.27.5 | 139,435 | 87.725 | 555.664 | 2,268.323 | 11,816 | 14,596 |
| hybridgc | 146,684 | 87.185 | 473.977 | 2,012.881 | 3,609 | 14,788 |
| Change | +5.20% | -0.62% | -14.70% | -11.26% | -69.46% | +1.32% |

The earlier +37.28% p99.9 regression did not come back, but one pair on a shared host cannot prove a lasting fix

#### Fiber v3.8.0 and Disgo v0.20.0

Older results from the [isolated module](../misc/nogc/botapi), with Disgo's Gateway decoder, a synced cache and a real Fiber listener, no live Discord connection, [three trials](nogc-botapi.csv) of 50,000 operations with 8 workers

| Workload | Build | ns/op | B/op | Allocations/op | Heap before to after, B | p50 µs | p99 µs | p99.9 µs |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Gateway | Go 1.27.5 | 4,261 | 3,347 | 22 | 909,728 to 937,256 | 11.43 | 505.1 | 2,212 |
| Gateway | hybridgc | 4,883 | 3,346 | 22 | 913,680 to 941,448 | 11.58 | 664.9 | 2,415 |
| Gateway + Fiber | Go 1.27.5 | 33,295 | 18,364 | 199 | 1,017,440 to 1,281,744 | 116.9 | 2,141 | 4,748 |
| Gateway + Fiber | hybridgc | 40,633 | 18,428 | 199 | 1,020,832 to 1,356,560 | 132.7 | 2,545 | 6,069 |

Here hybrid was 22.04% slower with the same allocations, and the ranges overlapped

#### Soak kit and regression coverage

[Run the paired test](../misc/nogc/botapi/README.md#paired-24-hour-soak) with `STOCK_GO=/opt/go1.27.5/bin/go sh misc/nogc/soak.sh -csv soak.csv`

- By default it runs 24 hours with one sample per minute, 16 clients and 1,000 requests per second **per build**
- Both servers run at the same time with one stock driver, and five routes cover certified GET and POST, dynamic JSON, Gateway and Fiber status
- The controller checks every response and reads RSS from procfs

The [published 24-hour run](nogc-soak.csv) built `0aa9008` and ran both servers on one Oracle Cloud Linux/amd64 VM from 20 December 19:00:14 UTC to 21 December 19:00:14 UTC, with `-duration 24h -interval 1m -clients 16 -rps 250` and `GOMAXPROCS=2`, next to a production Discord bot

| 24 hours at 250 requests/s per build | Go 1.27.5 | hybridgc | Change |
| --- | ---: | ---: | ---: |
| Requests served | 21,594,658 | 21,594,818 | +0.00% |
| RSS first sample | 17,116 KiB | 16,984 KiB | -0.77% |
| RSS mean | 13,539 KiB | 13,668 KiB | +0.95% |
| RSS final | 12,452 KiB | 12,668 KiB | +1.73% |
| RSS maximum | 18,120 KiB | 18,396 KiB | +1.52% |
| Mallocs per request | 34.86 | 21.64 | -37.93% |
| TotalAlloc | 68.75 GiB | 54.94 GiB | -20.08% |
| TotalAlloc per request | 3,418 B | 2,732 B | -20.09% |
| NumGC | 26,532 | 21,792 | -17.87% |
| PauseTotalNs | 25.905 s | 19.238 s | -25.74% |
| Mean pause per cycle | 0.976 ms | 0.883 ms | -9.58% |
| p50, median minute | 2,438 µs | 2,280 µs | -6.48% |
| p99, median minute | 5,750 µs | 5,381 µs | -6.42% |
| p99.9, median minute | 20,500 µs | 15,000 µs | -26.83% |
| p99.9, worst minute | 196,000 µs | 202,000 µs | +3.06% |

- 43,189,476 requests in total, 1,440 samples per build, and route totals matched in every sample
- Values of 10 ms and above are rounded to whole milliseconds, so the p99.9 change is rough
- Both builds had their worst minute at 00:07 UTC and dropped 3 to 4 MiB of RSS at 00:08, which points at the host
- From hour 8 on RSS rose about 0.5 MiB in both builds while HeapAlloc stayed near 2.3 MB
- This is one host and one build of each toolchain, so repeat it on your own hardware

The race tests, 100,000 exact slice POSTs under the race detector with zero fallbacks, and the hybrid, ownership and standalone scripts all passed

### Mixed HTTP results

These tables, the chart and the counts are the earlier build at `439bc3b`, the first 20 CSV rows, and the [newer results](#slice-posts-and-bot-workloads) cover slices and the mixed recheck

- Each [server](../misc/nogc/api/main.go) ran one process per trial, and the [load driver](../misc/nogc/load/main.go) used 16 HTTP/1.1 clients
- Every eight requests mix three authorized GETs, three POSTs up to 4 KiB and two dynamic GETs
- The compiler proved the GET and POST handlers and left the dynamic one unproven

![RSS, GC activity and allocation volume for mixed traffic](nogc-hybrid.svg)

| Traffic | Server | Requests/s | p50 µs | p99 µs | p99.9 µs | NumGC | Final RSS MiB |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 100k mixed | Go 1.27.5 | 128,011 | 88.792 | 695.041 | 2,324.701 | 113 | 13.78 |
| 100k mixed | hybridgc | 133,035 | 99.574 | 424.337 | 1,002.055 | 38 | 13.80 |
| 1M mixed | Go 1.27.5 | 147,819 | 84.747 | 466.566 | 1,416.251 | 1,154 | 14.04 |
| 1M mixed | hybridgc | 156,446 | 85.497 | 392.585 | 1,326.679 | 402 | 14.03 |
| 1M mixed | Change | +5.84% | +0.88% | -15.86% | -6.32% | -65.16% | -0.06% |
| 1M dynamic only | Go 1.27.5 | 153,703 | 81.212 | 503.932 | 1,491.633 | 1,225 | 14.16 |
| 1M dynamic only | hybridgc | 160,291 | 80.349 | 440.251 | 1,081.362 | 1,153 | 13.86 |
| 1M mixed, 100k connections | Go 1.27.5 | 113,783 | 100.681 | 744.340 | 2,165.163 | 1,317 | 14.26 |
| 1M mixed, 100k connections | hybridgc | 132,294 | 89.268 | 649.855 | 2,218.877 | 791 | 14.07 |
| 10M mixed | Go 1.27.5 | 159,836 | 80.991 | 427.667 | 1,283.824 | 11,765 | 14.37 |
| 10M mixed | hybridgc | 150,897 | 88.387 | 404.324 | 1,762.378 | 4,111 | 14.48 |
| 10M mixed | Change | -5.59% | +9.13% | -5.46% | +37.28% | -65.06% | +0.76% |

- The first two pairs are medians of three trials and the rest are single runs, built with `-trimpath -ldflags="-s -w"`, cgo off, `GOMAXPROCS=8` and `GOGC=100`
- At one million requests throughput ranged from 137,944 to 154,188 for Go and 150,947 to 165,126 for hybrid, so treat speed differences as local

### Allocation traffic and retained memory

| Median at 1M mixed | Go 1.27.5 | hybridgc | Change |
| --- | ---: | ---: | ---: |
| Heap allocations | 33,658,559 | 10,021,077 | -70.23% |
| Total allocated bytes | 2,835,568,344 | 1,037,506,128 | -63.41% |
| HeapAlloc at stop, bytes | 1,526,384 | 2,855,056 | +87.05% |
| HeapAlloc after two collections, bytes | 526,904 | 572,696 | +8.69% |
| Heap objects after two collections | 1,505 | 1,531 | +1.73% |

- HeapAlloc at stop includes garbage not yet collected, and after two forced collections hybrid kept 45,792 more bytes
- RSS stayed between 13.71 and 14.06 MiB from 100k to 1M requests, and in the 10M run between 13.92 and 14.51 MiB
- No curve showed steady growth, but finite runs cannot rule out leaks
- All 32,600,000 responses matched a live Go 1.27.5 reference byte for byte, Date and header order included
- With `-d=httpownership=0` the server allocated 2,727,438,448 bytes in 1,111 GC cycles, so typed request and JSON reuse explain most of the change, see the [raw results](nogc-hybrid.csv)

### Regression checks

| hybridgc net/http selection | Upstream passed | Fork passed | Skipped | Failed |
| --- | ---: | ---: | ---: | ---: |
| Short | 624 | 1 | 8 | 0 |
| Full | 629 | 1 | 3 | 0 |
| Full, race detector and httpownershiptest | 629 | 23 | 3 | 0 |

- The three [processheap failures](#go-regression-checks) pass with hybridgc in all three runs
- The [regression script](../src/cmd/compile/internal/test/testdata/nogc/hybridgc.sh) also checks JSON compatibility, request retention, the runtime layout and that barrier, mark and sweep code is still there
- Raw regions are off under race, ASan and MSan, so stress with `GOGC=10` and checkmark covered them separately with 20,000 loans and 10,000 spills
- A second-stage hybrid build rebuilt all 230 compiler packages and both compilers matched
- An [unmodified http-echo](https://github.com/hashicorp/http-echo/tree/767bbd9c3d1905acb04891d5c5e208de17b34a71) returned 100,000 exact responses and ended at 7,688 KiB RSS
- Database clients and Sentry are still untested

### Reproduce hybridgc

Start from the [normal bootstrap](nogc.md#build-and-try-it), set `STOCK_GO` to a stock Go 1.27.5 binary and run from the repository root, race checks need a C compiler

```sh
set -eu
export GOEXPERIMENT= GOTOOLCHAIN=local GOFLAGS= CGO_ENABLED=0 GOMAXPROCS=8
unset GOROOT
dir=src/cmd/compile/internal/test/testdata/nogc
sh "$dir/hybridgc.sh"
sh "$dir/httpownership.sh"
sh "$dir/audit.sh" --require-no-gc

out=$(mktemp -d)
api=misc/nogc/api/main.go
"$STOCK_GO" version
"$STOCK_GO" build -trimpath -ldflags="-s -w" -o "$out/stock" "$api"
./bin/go build -o "$out/load" misc/nogc/load/main.go
GOEXPERIMENT=hybridgc ./bin/go build -trimpath -ldflags="-s -w" -o "$out/hybrid" "$api"
run_load() {
    "$out/load" -reference "$out/stock" -server "$out/$1" -api "$2" -n "$3" -reconnect "${4:-0}"
}
for trial in 1 2 3; do
    order="stock hybrid"
    if [ "$trial" = 2 ]; then order="hybrid stock"; fi
    for b in $order; do run_load "$b" slices 1000000; done
    for n in 100000 1000000; do
        for b in $order; do run_load "$b" hybrid "$n"; done
    done
done
for b in hybrid stock; do
    run_load "$b" dynamic 1000000
    run_load "$b" hybrid 1000000 10
done
GOEXPERIMENT=hybridgc ./bin/go build -trimpath -tags=processheapstats \
    -gcflags='-d=httpownership=2' -o "$out/stats" "$api"
GOEXPERIMENT=hybridgc ./bin/go build -trimpath -ldflags="-s -w" \
    -gcflags='-d=httpownership=0' -o "$out/noproof" "$api"
run_load stats hybrid 1000000
run_load noproof hybrid 1000000
for b in stock hybrid; do run_load "$b" hybrid 10000000; done
```

### Standalone size comparison

The [packet](../src/cmd/compile/internal/test/testdata/nogc/packet/main.go), [library](../src/cmd/compile/internal/test/testdata/nogc/stdpacket/main.go) and [maps and text](../src/cmd/compile/internal/test/testdata/nogc/standalone/text.go) probes built with `-trimpath -ldflags="-s -w -buildid="`, cgo off and `GOEXPERIMENT=nogc`, and each pair printed the same output

| Executable size in bytes | Go 1.27.5 | nogc |
| --- | ---: | ---: |
| Packet | 1,216,636 | 28,796 |
| Library | 1,228,924 | 28,796 |
| Maps and text | 1,245,308 | 53,372 |

## Standalone packet audit on Linux/amd64

- `GOEXPERIMENT=nogc` builds the [packet probe](../src/cmd/compile/internal/test/testdata/nogc/packet/main.go) as a static binary with one thread, a fixed 1 MiB stack and no collector code
- It accepts a `main` package plus checked pure Go app dependencies with static init and [reviewed library operations](#reviewed-standard-library-operations)
- Normal builds and `GOEXPERIMENT=none` keep the GC, and [processheap](processheap.md) has its own rules outside this audit

## Reproduce

[Bootstrap the fork](nogc.md#build-and-try-it) with `GOEXPERIMENT` empty, use a fresh cache when you change compilers and run this from the checkout root

```sh
export GOEXPERIMENT= GOTOOLCHAIN=local CGO_ENABLED=0
dir=src/cmd/compile/internal/test/testdata/nogc
out=$(mktemp -d)
./bin/go build -o "$out/normal" "$dir/packet/main.go"
GOEXPERIMENT=nogc ./bin/go build -o "$out/packet" "$dir/packet/main.go"
"$out/normal"
"$out/packet"
wc -c "$out/normal" "$out/packet"
./bin/go tool nm "$out/packet"
./bin/go tool objdump -s '^_rt0_amd64_linux$|^main\.packet$|^runtime\.(main|schedinit|nogcRegionSliceOS|nogcRunDefers)$' "$out/packet"
sh "$dir/audit.sh"
sh "$dir/audit.sh" --require-no-gc
python3 "$dir/compare.py"
```

- Both programs print `187290`, and `-ldflags=-X=main.size=131073` tests a large mapping that should print `16711680`
- The first audit keeps the normal runtime and expects the collector, the second picks the standalone target and expects none
- The strict audit needs `timeout`, `ulimit -v`, Python 3.8 or newer, loopback TCP and unstripped binaries

## What changes in the target

- **Build configuration**: [buildcfg](../src/internal/buildcfg/exp.go) accepts `nogc` only for Linux/amd64 and the Windows/amd64 console, and the go command rejects a tag-only selection
- **Entry and exit**: the [entry stub](../src/runtime/rt0_linux_amd64.s) sets up TLS, `g0`, `m0` and a fixed stack, then `runtime.main` calls `main.main` and exits with no heap, GC or normal scheduler, and a stack overflow exits 70
- **Storage and cleanup**: the [compiler](../src/cmd/compile/internal/base/flag.go) turns on `-d=nogcstack,nogcregion=2,nogcstrict=2`, buffers use the stack, the 1 MiB pool or [OS mappings](../src/runtime/nogcregion_linux_amd64.go), the caches keep at most 784 KiB and mapping failure is fatal
- **Control flow and pointers**: no open-coded defers and no write barrier pass, each stack defer needs a static function, and a panic runs the defers, prints a fixed message and exits 2 with no recover
- **Link check**: the [linker](../src/cmd/link/internal/ld/nogc.go) accepts only compiler-generated app code and reviewed support routines, rejects collector, barrier and unreviewed runtime code, and stripping cannot get around it

The checks rely on the fork's own compiler, assembler and runtime, and do not certify arbitrary object files

## Evidence

The [audit script](../src/cmd/compile/internal/test/testdata/nogc/audit.sh) passed in both modes after a clean bootstrap with Go 1.26.12

- All 11 checksums matched from 0 to 131,073 bytes, and the normal, `none` and `nogc` builds gave the same default result
- The standalone binary has no `gcStart`, `gcBgMarkWorker`, `bgsweep`, `sweepone`, `writeBarrier`, `gcWriteBarrier` or Go heap allocator, only layout metadata like `runtime.gcbits.*`
- Under a 16 MiB address limit the [cleanup probe](../src/cmd/compile/internal/test/testdata/nogc/standalone/cleanup.go) checked zeroing, aliasing and cleanup order on return, panic and bounds failures, mapping failure exited 2 and stack exhaustion exited 70
- The audit rejects `fmt`, `unsafe`, escaping slices, dynamic init, app assembly, indirect calls and defers, loop defers, `recover` and unsupported goroutines

### Process measurements

One run of the [comparison script](../src/cmd/compile/internal/test/testdata/nogc/compare.py) at commit `b84513f6`, unstripped binaries, 101 alternating runs after five warmups

| Target | File bytes | RSS at println | Threads | Median launch to exit |
| --- | ---: | ---: | ---: | ---: |
| Normal | 1,900,730 | 1,860 KiB | 5 | 662.5 µs |
| `nogc` | 65,841 | 52 KiB | 1 | 126.6 µs |

This covers startup, one packet and exit, and says nothing about service speed or peak memory

## Mapping accounting and faults

Build the [cleanup probe](../src/cmd/compile/internal/test/testdata/nogc/standalone/cleanup.go) with the `nogcstats` tag

```sh
GOEXPERIMENT=nogc ./bin/go build -tags=nogcstats -o "$out/cleanup" "$dir/standalone/cleanup.go"
"$out/cleanup"
```

- It counts slots, mappings, cache hits, returns and unmaps, and the [debug finalizer](../src/runtime/nogcstats_on.go) checks that everything is back at the end or exits 71
- All five normal and panic cases gave 33,792 slots and releases, 33,932 mappings and unmaps, a peak of 1,576,960 bytes and zero live and cached bytes at the end
- The [signal entry](../src/runtime/nogcfault_linux_amd64.s) installs a 64 KiB signal stack, and a fatal signal prints one fixed line and exits

| Signal | Exit status |
| --- | ---: |
| SIGILL | 132 |
| SIGBUS | 135 |
| SIGFPE | 136 |
| SIGSEGV | 139 |

[The nil pointer test](../src/cmd/compile/internal/test/testdata/nogc/standalone/fault.go) checks the exact message, exit code and that no deferred print runs

## Returning a byte slice on Linux/amd64

A constructor like this in the [owner test](../src/cmd/compile/internal/test/testdata/nogc/standalone/owner.go) can hand its buffer to the caller

```go
func crearBuffer(n int) []byte {
    b := make([]byte, n)
    b[0] = 7
    return b[:4]
}
```

- The [compiler pass](../src/cmd/compile/internal/walk/nogcowner.go) moves `make` to the call site, so the caller owns the buffer and its cleanup from the start, even if the constructor panics
- It also works for a struct with one byte slice and some numbers, and for `return make([]byte, n)`
- Functions used as values, extra aliases and nested forwarding are not supported, and a global slice fails the strict check
- The audit compares output with normal Go, with and without inlining, for sizes from 0 to 131,073 bytes, and a [leaking constructor](../src/cmd/compile/internal/test/testdata/nogc/standalone/owner_escape.go) must fail to build

## Bounded text and string maps on Linux/amd64

These use normal Go syntax, all together in the [text fixture](../src/cmd/compile/internal/test/testdata/nogc/standalone/text.go)

- A private `make(map[string]int64)` uses [region storage](../src/runtime/nogccollections_linux_amd64.go) with keys up to 64 bytes, longer inserts panic, the hash is fixed and iteration and sharing are not supported
- A [constructor](../src/cmd/compile/internal/walk/nogcowner.go) can end with `return string(b)` or return a struct with two to four separate byte slices
- The [text pass](../src/cmd/compile/internal/walk/nogctext.go) turns `strconv.Itoa` and `strconv.FormatInt` into a stack formatter, and a private `bytes.Buffer` or `strings.Builder` gets 4,096 stack bytes with Write, WriteString, WriteByte, Len, Reset and String
- There are still four region sites per function, shared by maps, slices and snapshots

The release file was **53,372 bytes** and the counted runs reported

```text
collections grows=0 deletes=100000 reused=100000 rehashes=7
nogcstats slots=17 releases=17 mmap=4 hits=2 returns=5 munmap=4 peak=393216 live=0 cached=0
```

Escaping results, a published map or builder and `Buffer.Bytes` are rejected, and oversized keys, overflow and bad bases exit 2 with everything handed back

## Reviewed standard library operations

The standalone app can use these, and admission is per object even for calls that get inlined away

| Package | Reviewed operations | Example outside this subset |
| --- | --- | --- |
| `bytes` | `Equal`, `HasPrefix`, `HasSuffix`, `CutPrefix`, `CutSuffix`, bounded Buffer | Buffer growth, error globals |
| `strings` | `HasPrefix`, `HasSuffix`, `CutPrefix`, `CutSuffix`, bounded Builder | `Clone` and Grow |
| `encoding/binary` | `BigEndian` and `LittleEndian` with `Uint16/32/64` and `PutUint16/32/64` | Reflection, interfaces and appending writes |
| `net/http` | `StatusText` and constants | `ListenAndServe`, clients and transports |
| `math` | `Abs`, `Float64bits`, `Float64frombits`, `Signbit`, `IsInf`, `IsNaN` | Functions using CPU dispatch state |
| `unicode/utf8` | `RuneStart`, `RuneLen`, `ValidRune`, `DecodeRune`, `DecodeLastRune`, both string decoders and `EncodeRune` | `AppendRune` |
| `strconv` | `FormatBool`, direct `Itoa` and `FormatInt` | `FormatUint` and parsing error paths |

- The [importer](../src/cmd/compile/internal/noder/import.go) admits these paths, the nogcio wrappers and app packages with a domain path, and each app package gets the same strict checks
- The [object check](../src/cmd/compile/internal/noder/nogc.go) uses resolved types, so aliases and dot imports cannot sneak around the [shared list](../src/cmd/internal/objabi/nogc.go)
- Their full init graphs never run, and the only writable standard data allowed are the byte order markers and the UTF-8 tables
- The call graph has to be audited again when the Go sources change

The [packet example](../src/cmd/compile/internal/test/testdata/nogc/stdpacket/main.go) checks a frame, reads values in big-endian, writes a little-endian reply and prints three JSON booleans

```sh
dir=src/cmd/compile/internal/test/testdata/nogc
CGO_ENABLED=0 GOEXPERIMENT=nogc ./bin/go build -trimpath -ldflags="-s -w -buildid=" -o /tmp/stdpacket "$dir/stdpacket/main.go"
/tmp/stdpacket
sh "$dir/audit.sh" --require-no-gc
```

```json
{"accepted":true,"overLimit":false,"truncated":false}
```

The stripped binary was 20,604 bytes against 1,228,924 for normal Go, and the audit also checks the [local collection example](nogc.md#local-collections-on-standalone-linuxamd64)

## Blocking I/O on Linux/amd64

- The [nogcio package](../src/nogcio/io_linux_amd64.go) has nine calls: Read, Write, Socket, Bind, Port, Listen, Accept, Send and Close, for an IPv4 TCP listener on loopback
- Calls return a value or a negative errno, retry EINTR where it makes sense, and a blocking call stalls the whole thread
- The linker only allows the raw syscall from reviewed wrappers, and os, net, syscall and unsafe stay rejected
- The [echo program](../src/cmd/compile/internal/test/testdata/nogc/echo/main.go) echoes 0, 1 and 262,177 bytes over real TCP, checked byte by byte by the [driver](../src/cmd/compile/internal/test/testdata/nogc/echo/check.py), and hands every mapping back

```sh
dir=src/cmd/compile/internal/test/testdata/nogc
GOEXPERIMENT=nogc CGO_ENABLED=0 ./bin/go build -tags=nogcstats -o /tmp/echo-server "$dir/echo/main.go"
timeout 20 python3 "$dir/echo/check.py" /tmp/echo-server stats
```

## Nonblocking TCP and the HTTP probe

The [epoll wrappers](../src/nogcio/poll_linux_amd64.go) add nonblocking IPv4 sockets, an epoll descriptor, read and write interest and a millisecond clock

Start the [HTTP probe](../src/cmd/compile/internal/test/testdata/nogc/pollhttp/main.go) and open the URL it prints

```sh
dir=src/cmd/compile/internal/test/testdata/nogc
GOEXPERIMENT=nogc CGO_ENABLED=0 ./bin/go build -trimpath -ldflags="-s -w -buildid=" -o /tmp/pollhttp "$dir/pollhttp/main.go"
/tmp/pollhttp
```

- It answers GET on / and /health with 200, needs a Host header, rejects bodies and closes after one request, with no TLS or keep-alive
- One 128 KiB mapping holds 16 slots of 8 KiB, and generation numbers stop a stale event from touching a newer connection
- Each request and response has a 30 second deadline
- The [loopback test](../src/cmd/compile/internal/test/testdata/nogc/pollhttp/check.py) fills all 16 slots, checks that another client still gets served and that expired requests free their slot

### Remaining dependencies

- `sync` needs rules for contended locks, waits and shared values
- `io` needs reviewed concrete read and write paths
- `time` needs a clock backend, and timers need scheduling and wakeups

## Bounded channel ownership on Linux/amd64

The [pipeline](../src/cmd/compile/internal/test/testdata/nogc/pipeline/main.go) has one producer and one to four goroutines running the same consumer on one OS thread, with a queue of 1 to 64 messages

```go
func consume(q chan []byte) {
    var total uint64
    for b := range q {
        total += uint64(b[0])
    }
    println(total)
}

func main() {
    q := make(chan []byte, 8)
    go consume(q)
    for i := range 100000 {
        b := make([]byte, 1500)
        b[0] = byte(i)
        q <- b
    }
    close(q)
}
```

- The [compiler pass](../src/cmd/compile/internal/walk/nogcpipe.go) checks the queue, the go statement, the loop and the close together, and each message must be a fresh byte slice sent once
- Aliases, captures and uses after the send fail to build, and select, unbuffered channels and struct messages are not supported
- The [worker group](../src/cmd/compile/internal/test/testdata/nogc/workers/main.go) allows a constant count of 1 to 4 workers

```go
const workers = 4
for range workers {
    go consume(q)
}
```

- The [runtime](../src/runtime/nogcpipe_linux_amd64.go) moves the slice header and its token into the queue with no payload copy
- Each worker has a fixed 256 KiB stack, `close` drains the last batch and waits for all workers, which normal Go does not do
- A panic in a worker goes back to the producer, which unwinds every worker and frees every stack and token

```sh
dir=src/cmd/compile/internal/test/testdata/nogc
GOEXPERIMENT=nogc CGO_ENABLED=0 ./bin/go build -tags=nogcstats -o /tmp/pipeline "$dir/pipeline/main.go"
/tmp/pipeline
sh "$dir/audit.sh" --require-no-gc
```

With a queue of eight, 100,000 messages of 1,500, 4,096 and 65,537 bytes gave

```text
100000 1176745484902952359
pipeline sent=100000 received=100000 runs=12501 high=8
nogcstats slots=99899 releases=99899 mmap=1 hits=100 returns=101 munmap=1 peak=208896 live=0 cached=0
```

With four workers, each handled 25,000 messages and everything was handed back

```text
pipeline sent=100000 received=100000 runs=100004 high=7
nogcstats slots=99899 releases=99899 mmap=8 hits=100 returns=104 munmap=8 peak=1454080 live=0 cached=0
```

The audit also checks queues of 1 and 64, empty and partial batches, panics on both sides and [large and empty messages](../src/cmd/compile/internal/test/testdata/nogc/standalone/pipe_edges.go)

## Cooperative network I/O on Linux/amd64

The [worker echo example](../src/cmd/compile/internal/test/testdata/nogc/workerecho/main.go) runs one handler per TCP connection on the same fixed stacks, and the [dispatcher](../src/runtime/nogcnet_linux_amd64.go) uses epoll on one thread

```sh
dir=src/cmd/compile/internal/test/testdata/nogc
GOEXPERIMENT=nogc CGO_ENABLED=0 ./bin/go build -trimpath -ldflags="-s -w -buildid=" -o /tmp/workerecho "$dir/workerecho/main.go"
/tmp/workerecho
```

- The release binary is 45,180 bytes and prints a loopback port
- `nogcio.Serve(listener, workers, limit, timeoutMS, handler)` takes 1 to 4 workers, a connection count or zero for forever, and a timeout
- The handler talks to its client with `nogcio.Receive` and `nogcio.Reply`, and gets `nogcio.TimedOut` after the deadline
- EAGAIN parks only that handler, and a panic unwinds every parked handler before stacks and descriptors are freed
- A blocking call or a handler that never yields can still stall every worker
- The [socket test](../src/cmd/compile/internal/test/testdata/nogc/workerecho/check.py) keeps an 8 MiB answer unread while three other clients finish, then checks timeouts, listener reuse and panic cleanup

## Limits and next checks

- The standalone target excludes other imports, dynamic init, cgo, general goroutines, arbitrary assembly and unaudited indirect calls
- Even valid Go with no imports can need an unreviewed helper and fail to link
- Hardware faults, allocation failure and stack overflow exit without unwinding, and there are no normal panic values or stack traces
- A clean final balance cannot prove nothing was freed too early, so keep the alias and zeroing tests

## Windows console probe

Windows/amd64 supports a tiny console target for a [Hello World](../src/cmd/compile/internal/test/testdata/nogc/hello/main.go) with no imports

```sh
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 GOEXPERIMENT=nogc ./bin/go build \
  -trimpath -ldflags="-s -w -buildid=" -o hello.exe \
  src/cmd/compile/internal/test/testdata/nogc/hello/main.go
sh src/cmd/compile/internal/test/testdata/nogc/windows.sh
```

- Run `.\hello.exe` from PowerShell, and `println` writes `Hello, World!` to standard error
- It only uses `TlsAlloc`, `GetStdHandle`, `WriteFile` and `ExitProcess` from `kernel32.dll`
- The Linux pool overflow, constructors, mapping stats and signal handler are not available
- The [cross-build check](../src/cmd/compile/internal/test/testdata/nogc/windows.sh) checks the PE header, imports and code, and the release was 12,800 bytes
- Wine was not available, so it has not been run on real Windows

## Third-party load audit

Most of this section is older processheap work kept for reference, and the [summary and charts](nogc.md#http-request-storage-and-third-party-workloads) show the current numbers

- The strict nogc target runs an app that imports [tidwall/match v1.2.0](https://github.com/tidwall/match/tree/afc69bce52e08c02e78156a7697bd808fc868ec5)
- The HTTP target runs the [hashicorp/http-echo command](https://github.com/hashicorp/http-echo/tree/767bbd9c3d1905acb04891d5c5e208de17b34a71) unchanged, which cannot build under strict nogc because it imports fmt
- Every HTTP measurement of the fork uses processheap and the normal Go scheduler

### Earlier measurements

Linux/amd64, AMD EPYC 9V45, GOMAXPROCS=8, cgo off, against the [go1.27.5 tag](https://github.com/golang/go/commit/f5502b774a978526436e7e00b1ddcdd37467d183) and three processheap builds: [original](https://github.com/neevets/go-nogc/commit/73f868b4eafc3f6765e7d7619541e818aef62c31), [local recycling](https://github.com/neevets/go-nogc/commit/3f1c42f590298d9d0b861f58528d39f51b9ce47b) and [request arena](https://github.com/neevets/go-nogc/commit/8fc36fd48146c1d56f6c05cfe177bd0ab65291ec)

| Target | Operations per run | Exact replies per run | Ops/s | p50 µs | p99 µs | p99.9 µs | Start RSS KiB | End RSS KiB | GC cycles |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Stock HTTP | 100,000 | 100,000 | 135,267 | 94.220 | 498.287 | 1,381.651 | 6,384 | 13,524 | 84 |
| Original processheap | 100,000 | 100,000 | 158,477 | 86.129 | 307.208 | 897.423 | 7,016 | 254,456 | 0 |
| Local recycling | 100,000 | 100,000 | 152,925 | 85.056 | 312.831 | 695.893 | 6,492 | 253,948 | 0 |
| Request arena | 100,000 | 100,000 | 167,288 | 80.340 | 293.648 | 788.265 | 6,172 | 209,768 | 0 |
| Strict routefilter | 100,000 | 100,000 | 123,330 | 28.162 | 93.690 | 251.210 | 220 | 236 | 0 |
| Request arena, extended | 1,000,000 | 1,000,000 | 165,966 | 80.961 | 309.221 | 734.991 | 6,120 | 2,025,904 | 0 |

- Rows of 100,000 are medians of three fresh processes, and the extended row is one process, see the [CSV](nogc-load.csv)
- The [driver](../misc/nogc/load/main.go) sends one request per connection at a time and times it from write to read
- **HTTP** used 16 connections on GET / and GET /health, and every reply had to match a set of stock replies exactly, Date and header order included
- **Routefilter** used four TCP clients and four workers with [MatchLimit on two patterns](../misc/nogc/routefilter/main.go)
- **Collection**: gctrace showed zero GC for processheap, and the standalone binary has no collector to trace

### Independent rebuild of the earlier targets

A bootstrap from a fresh source archive rebuilt the same binaries byte for byte, and fresh runs gave the same correct replies

### Earlier balances and limits

| Separate diagnostic workload | Measured result |
| --- | --- |
| 100,000 strict topics | 100,008 slot acquisitions and releases, 3 mappings and unmaps, 1,312,768 peak bytes on loan, live=0 cached=0 |
| 100,000 HTTP responses | 100,000 private snapshots, 0 byte loans, 0 spills, 2,300,497 cumulative heap allocations, 193,429,368 bytes HeapAlloc, NumGC=0 |
| 10,000 synthetic HTTP requests | 10,000 snapshots, 20,000 byte loans, 10,000 oversized spills, retained data intact, NumGC=0 |

- The [runtime arena](../src/runtime/requestarena_linux_amd64.go) opens before ServeHTTP and closes after finishRequest, and refuses to close while a loan is still out
- The [ownership check](../src/cmd/compile/internal/test/testdata/nogc/requestarena/main.go) covers mutation, zeroing, oversize, concurrency and data kept in globals or channels
- **The RSS plateau check failed** at the time: the extended process grew to 2,025,904 KiB, mostly from header parsing that could not be reused without a proof

### HTTP/1 request ownership

- The [compiler pass](../src/cmd/compile/internal/escape/httpownership.go) runs after escape analysis and follows every use of the request and writer
- Cycles, missing bodies, unknown interface calls, goroutines, channels, caches and field addresses all fail closed
- It accepts a concrete HandlerFunc that reads scalar fields, strings from URL, UserAgent and Header.Get, writes synchronously and uses a small logging adapter
- The runtime checks the real function entry, and the processheap tool version includes `httpownership=4` for cache separation
- The [HTTP/1 server](../src/net/http/requestslots_linux_amd64.go) keeps one typed slot per connection with Request, URL, response, two maps and room for eight input and output values
- With a ServeMux the server parses into a heap slot, picks the handler, and gives up the slot if that handler is not proven
- Only bodyless GET and HEAD and [bounded POST](#bounded-post-and-json-decoding) with at most eight keys qualify, and only a clean keep-alive finish allows a reset
- Panic, Goexit, hijack and too many response keys never allow reuse, and HTTP/2 is unchanged

### Reusing HTTP input strings and logging arguments

- A [second proof](../src/cmd/compile/internal/escape/httplog.go) checks every use of the string fields, including [these extra uses](#dynamic-routes-and-json)
- After a proof passes, the next parse can copy the request line and header values into a private 1 KiB buffer
- If the next handler could keep a string, the server detaches the whole buffer first, so saved strings keep their bytes
- Proven handlers get a fast path for `Fprintf` with simple `%s`, `%d` and `%v` formats, and anything else uses normal fmt
- The [private formatter](../src/net/http/requestlog_linux_amd64.go) writes one line at a time, with a 512-byte buffer only for `*os.File` and 64 bytes for one timestamp

### CPU and reset measurements

`requestSlots.finish` was 0.45% of CPU in a million-request profile, and the reset benchmark measured 47.88 ns with zero allocations

```sh
CGO_ENABLED=0 GOEXPERIMENT=processheap bin/go test -tags=httpownershiptest \
    -run='^$' -bench='^BenchmarkHTTPPrivateReset$' -cpu=1 -count=7 -benchtime=250ms net/http
```

### Ownership regression checks

- Run `sh src/cmd/compile/internal/test/testdata/nogc/httpownership.sh` from GOROOT
- The [tests](../src/net/http/requestslots_linux_amd64_test.go) cover kept maps, slices and pointers, caches, channels, unknown interfaces, async readers, panics and 128 more requests on the same connection
- Counters make sure turning the optimization off cannot quietly pass
- Each case runs five times in processheap and five times under the race detector with normal Go and the same proof

### Earlier million-request comparison with private storage

Older results for http-echo with the [compiler proof](https://github.com/neevets/go-nogc/commit/e72bce092685515ec5b947b530b40e8b7998f90c) and [HTTP storage](https://github.com/neevets/go-nogc/commit/df4e05e3ec3cf9433120ac7dc2892b3619ec4239), medians of three runs, 16 connections

| Target | Requests | Exact replies | Ops/s | p50 µs | p99 µs | p99.9 µs | Start RSS KiB | End RSS KiB | GC traces |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Stock, short median | 100,000 | 100,000 | 146,688 | 88.641 | 500.094 | 1,275.391 | 6,492 | 13,232 | 83 |
| Private, short median | 100,000 | 100,000 | 158,719 | 89.362 | 283.453 | 771.560 | 6,228 | 23,076 | 0 |
| Stock, first long run | 1,000,000 | 1,000,000 | 140,355 | 88.457 | 500.080 | 1,774.122 | 6,468 | 13,916 | 859 |
| Earlier arena, first replay | 1,000,000 | 1,000,000 | 143,855 | 92.177 | 355.942 | 1,036.757 | 6,096 | 2,026,748 | 0 |
| Private, first long run | 1,000,000 | 1,000,000 | 137,090 | 100.229 | 356.446 | 1,519.130 | 6,212 | 163,160 | 0 |
| Stock, long median | 1,000,000 | 1,000,000 | 140,355 | 88.082 | 500.080 | 1,774.122 | 6,484 | 13,916 | 859 |
| Earlier arena, long median | 1,000,000 | 1,000,000 | 154,939 | 86.063 | 334.870 | 1,036.757 | 6,200 | 2,026,748 | 0 |
| Private, long median | 1,000,000 | 1,000,000 | 142,669 | 97.175 | 346.641 | 1,519.130 | 6,232 | 163,160 | 0 |

- Final RSS fell 91.95% to 163,160 KiB, but **RSS did not stabilize**, still growing about 160 bytes per request
- Heap allocations at 100,000 requests fell 60.81%, and the leftovers came mostly from the access log and header reading

### Million-request comparison with string and log reuse

[Updated build](https://github.com/neevets/go-nogc/commit/e0cd1cdf708a49a49c634758ce3d399bfc479931) against the [private request build](https://github.com/neevets/go-nogc/commit/87b14f4d3055dad8283354e9c73e15c444fda859), medians of four runs of one million requests on 16 connections, all 16 million replies matched, see rows text1 to text4 of the [CSV](nogc-load.csv) and the [chart](nogc-rss.svg)

| Build | Requests/s | p50 µs | p99 µs | p99.9 µs | Start KiB | Halfway KiB | Final KiB | GC traces |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Go 1.27.5 | 153,804.0 | 83.2280 | 434.8480 | 2,075.7035 | 6,418 | 13,552 | 13,728 | 862.5 |
| Earlier request arena | 161,738.0 | 80.6575 | 326.5690 | 1,660.9255 | 6,216 | 1,017,388 | 2,026,594 | 0.0 |
| Private requests | 156,693.0 | 89.1280 | 297.7760 | 1,621.9175 | 6,200 | 85,310 | 163,316 | 0.0 |
| Private strings and logging | 158,051.0 | 88.8920 | 289.0575 | 1,261.2955 | 6,302 | 7,388 | 7,438 | 0.0 |

- Final RSS fell 95.45% against private requests, and the last 500,000 requests added only 24 to 68 KiB
- A three million request run stayed between 7,412 and 7,444 KiB with no GC
- A counted run saw 999,984 reuses and 1,991 heap allocations in total, down from 9,001,937
- This still does not make processheap safe for services that run forever, since churn, kept strings and other handlers can grow the heap

### Bounded POST and JSON decoding

**Median final RSS fell from 303.41 to 7.74 MiB at 100,000 POSTs**, and was 7.96 MiB at a million, with every reply matching stock Go 1.27.5 byte for byte

This is processheap on Linux/amd64, and the [standalone text fixture](#bounded-text-and-string-maps-on-linuxamd64) is a different runtime

![Server memory during bounded JSON POSTs](nogc-api.svg)

#### Which requests qualify

The [compiler proof](../src/cmd/compile/internal/escape/httpdecode.go) accepts this pattern from the [API fixture](../misc/nogc/api/main.go)

```go
var v item
if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&v); err != nil {
    w.WriteHeader(http.StatusBadRequest)
    return
}
v.ID = r.PathValue("id")
json.NewEncoder(w).Encode(v)
```

- The limit must be a constant up to 64 KiB, and the destination a local record up to 256 bytes with exported `string`, `int` or `bool` fields
- Publishing a field, address, reader or decoder, capturing the variable or a custom codec turns reuse off
- The [server](../src/net/http/requestslots_linux_amd64.go) needs plain HTTP/1 TCP and a Content-Length up to 64 KiB, so Expect, chunked bodies and bigger bodies use the normal path
- The [JSON bridge](../src/encoding/json/httpencode_linux_amd64.go) reuses the record, decoder and read buffer, and decoded strings get 4 KiB of space
- Repeated bad requests, large values and fallbacks can still grow RSS

#### Release measurements

[27 trials](nogc-post.csv) with 10,800,000 successful exchanges, 16 clients, medians of three except the rotation and unique-tag runs, and Previous means d0dcfd6

| Requests | Build | ops/s | p50 µs | p99 µs | p99.9 µs | Final RSS MiB | GC |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 100,000 POST 200 | Go 1.27.5 | 121,999 | 93.009 | 574.182 | 1,474.149 | 13.67 | 117 |
| 100,000 POST 200 | Previous | 126,828 | 97.505 | 409.687 | 1,129.255 | 303.41 | 0 |
| 100,000 POST 200 | Updated | 117,729 | 109.823 | 502.593 | 2,621.375 | 7.74 | 0 |
| 100,000 GET mixed | Go 1.27.5 | 130,371 | 96.885 | 565.789 | 1,588.901 | 13.88 | 89 |
| 100,000 GET mixed | Previous | 137,150 | 104.292 | 331.250 | 723.309 | 7.66 | 0 |
| 100,000 GET mixed | Updated | 133,615 | 98.111 | 411.995 | 3,596.547 | 7.70 | 0 |
| 1,000,000 POST 200 | Go 1.27.5 | 137,350 | 89.263 | 572.794 | 1,598.896 | 13.75 | 1,212 |
| 1,000,000 POST 200 | Updated | 149,117 | 94.331 | 318.882 | 1,324.330 | 7.96 | 0 |
| 1,000,000 POST, 100,000 connections | Updated | 135,413 | 97.870 | 443.666 | 1,514.924 | 10.16 | 0 |
| 1,000,000 POST, unique tags | Updated | 158,930 | 88.933 | 287.309 | 871.195 | 7.96 | 0 |

- Against d0dcfd6 memory fell 97.45%, but short POST throughput fell 7.17% and p99.9 went from 1.13 to 2.62 ms
- At a million POSTs it served 8.57% more requests per second than stock Go
- RSS stayed at 8,156 KiB from 300,000 requests on, and every sample stayed under 15 MiB
- A counted run saw 999,984 reuses, zero fallbacks and only 20 new heap allocations in the second half

#### Regression checks and reproduction

- The processheap self-build rebuilt 230 packages with identical compilers, and the JSON suites passed
- All 22 HTTP ownership tests passed five times in processheap and with the race detector
- The [POST tests](../src/net/http/requestjson_linux_amd64_test.go) cover kept strings and readers, handler changes, duplicate fields, partial errors, over-limit input and chunked fallback
- Processheap passed 621 of 624 net/http tests, see the [breakdown](#go-regression-checks)

Set STOCK_GO to the stock Go 1.27.5 binary, use a separate checkout at d0dcfd6 for the previous server and repeat three times for medians

```sh
export GOMAXPROCS=8 CGO_ENABLED=0 GOTOOLCHAIN=local GOEXPERIMENT=
out=$(mktemp -d)
src=misc/nogc/api/main.go
dir=src/cmd/compile/internal/test/testdata/nogc
"$STOCK_GO" build -trimpath -ldflags="-s -w" -o "$out/stock" "$src"
bin/go build -o "$out/load" misc/nogc/load/main.go
GOEXPERIMENT=processheap bin/go build -trimpath -ldflags="-s -w" -o "$out/api" "$src"
GOEXPERIMENT=processheap bin/go build -trimpath -tags=processheapstats -gcflags=-d=httpownership=1 -o "$out/stats" "$src"
for server in api stock; do
    for mode in post mixed; do
        "$out/load" -reference "$out/stock" -server "$out/$server" -api "$mode" -n=100000
    done
    "$out/load" -reference "$out/stock" -server "$out/$server" -api post -n=1000000
done
"$out/load" -reference "$out/stock" -server "$out/api" -api post -n=1000000 -reconnect=10
"$out/load" -reference "$out/stock" -server "$out/api" -api post-unique -n=1000000
"$out/load" -reference "$out/stock" -server "$out/stats" -api post -n=1000000
sh "$dir/httpownership.sh"
sh "$dir/processheap.sh"
sh "$dir/audit.sh" --require-no-gc
```

### Dynamic routes and JSON

**Older results at d0dcfd6**: 100,000 mixed GETs ended at 7.61 MiB, but 100,000 POSTs still grew to 303.22 MiB because POST data was not reused yet

![Earlier dynamic JSON route comparison](nogc-get.svg)

#### Ownership boundary

- The [compiler](../src/cmd/compile/internal/escape/httpjson.go) accepts string equality, inequality and length on PathValue, Header.Get and UserAgent
- The [router](../src/net/http/routing_tree.go) can refill a previous wildcard slice of at most four entries and clears it fully on reset
- With JSON v2, `json.NewEncoder(w).Encode(T{...})` is reused when T is a simple struct up to 256 bytes with exported `string`, `bool` and `int` fields
- The [JSON helper](../src/encoding/json/httpencode_linux_amd64.go) copies the value into typed storage from a pool per type, and errors and panics skip the pool

#### Release comparisons

The [local service](../misc/nogc/api/main.go) routes eight IDs through a HandlerFunc wrapper with a fixed test token, and the [driver](../misc/nogc/load/main.go) compares every full response with stock replies, and in [45 trials](nogc-api.csv) all 11,700,000 replies matched, where Previous is `5f8690a` and Updated is `1fd7023`

| Workload | Build | req/s | p50 µs | p99 µs | p99.9 µs | Final RSS MiB | GC traces |
|---|---|---:|---:|---:|---:|---:|---:|
| GET 200 | Go 1.27.5 | 142,088 | 82.563 | 739.769 | 2,911.116 | 13.76 | 88 |
| GET 200 | Previous | 157,719 | 86.204 | 314.840 | 814.134 | 233.52 | 0 |
| GET 200 | Updated | 146,866 | 89.498 | 319.482 | 1,018.028 | 7.73 | 0 |
| GET 401 | Go 1.27.5 | 158,091 | 80.540 | 446.136 | 1,373.979 | 13.87 | 86 |
| GET 401 | Previous | 159,803 | 84.903 | 325.270 | 852.767 | 234.99 | 0 |
| GET 401 | Updated | 157,297 | 89.194 | 288.100 | 1,981.725 | 7.80 | 0 |
| GET mixed | Go 1.27.5 | 142,993 | 81.902 | 444.388 | 1,095.590 | 13.64 | 89 |
| GET mixed | Previous | 147,859 | 85.698 | 330.834 | 900.723 | 235.21 | 0 |
| GET mixed | Updated | 153,780 | 92.277 | 300.698 | 1,118.432 | 7.61 | 0 |
| POST 200 | Go 1.27.5 | 143,513 | 87.351 | 532.554 | 2,114.339 | 13.87 | 118 |
| POST 200 | Previous | 152,074 | 87.045 | 330.464 | 873.468 | 304.74 | 0 |
| POST 200 | Updated | 153,299 | 87.130 | 352.546 | 1,033.696 | 303.22 | 0 |

One million requests each, the first row a median of three and the rest single runs

| Workload | Build | req/s | p50 µs | p99 µs | p99.9 µs | Final RSS MiB | GC traces |
|---|---|---:|---:|---:|---:|---:|---:|
| GET mixed, 16 connections | Updated | 159,079 | 90.100 | 290.848 | 1,052.159 | 7.62 | 0 |
| GET mixed, 100,000 connections | Updated | 139,408 | 89.263 | 656.539 | 1,812.533 | 9.93 | 0 |
| http-echo, file log | Go 1.27.5 | 153,824 | 85.111 | 419.707 | 1,123.986 | 12.98 | 859 |
| http-echo, file log | Previous | 152,095 | 94.186 | 302.441 | 914.323 | 7.27 | 0 |
| http-echo, file log | Updated | 152,426 | 93.949 | 298.705 | 877.043 | 7.23 | 0 |

- Mixed GET memory fell 96.77%, throughput rose 4.00% and p99.9 rose 24.17%
- RSS stayed between 7,768 and 7,804 KiB over a million requests
- http-echo wrote 500,000 access log lines per run and all of them were checked

#### Verification and reproduction

- The strict audit, the 230-package self-build and the 19 private HTTP tests passed, five times each in processheap and with the race detector
- The [new cases](../src/net/http/requestjson_linux_amd64_test.go) and the [encoder test](../src/encoding/json/httpencode_linux_amd64_test.go) also passed with inlining off and with checkptr=2
- Processheap passed 621 of 624 net/http tests, with the same three collector-dependent failures

Use the same STOCK and ECHO roots as in [Repeat the workload](#repeat-the-workload), and a separate GOROOT at `5f8690a` for the previous column

```sh
set -eu
export CGO_ENABLED=0 GOMAXPROCS=8 GOTOOLCHAIN=local GOEXPERIMENT= GOFLAGS=
root=$PWD
out=$(mktemp -d)
export GOCACHE="$out/cache"
src=misc/nogc/api/main.go
bin/go build -o "$out/load" misc/nogc/load/main.go
GOCACHE="$out/stock-cache" "$STOCK/bin/go" build -trimpath -ldflags="-s -w" -o "$out/ref" "$src"
GOEXPERIMENT=processheap bin/go build -trimpath -ldflags="-s -w" -o "$out/api" "$src"
GOEXPERIMENT=processheap bin/go build -trimpath -tags=processheapstats -gcflags=-d=httpownership=1 -o "$out/stats" "$src"
for mode in allowed denied mixed post; do
    "$out/load" -reference "$out/ref" -server "$out/api" -api "$mode" -n 100000
done
for binary in api stats; do
    "$out/load" -reference "$out/ref" -server "$out/$binary" -api mixed -n 1000000
done
"$out/load" -reference "$out/ref" -server "$out/api" -api mixed -n 1000000 -reconnect 10
(
    cd "$ECHO"
    GOCACHE="$out/stock-cache" "$STOCK/bin/go" build -mod=readonly -trimpath -ldflags="-s -w" -o "$out/echo-ref" .
    GOEXPERIMENT=processheap "$root/bin/go" build -mod=readonly -trimpath -ldflags="-s -w" -o "$out/echo" .
)
"$out/load" -reference "$out/echo-ref" -server "$out/echo" -alternate -n 1000000 -accesslog "$out/access.log"
sh src/cmd/compile/internal/test/testdata/nogc/httpownership.sh
```

### TCP storage reuse

**One unproven request takes the whole connection out of reuse**, even if later requests are private, see the [connection tests](../src/net/http/connreuse_linux_amd64_test.go)

The [HTTP code](../src/net/http/connreuse_linux_amd64.go) follows these rules on Linux/amd64 in processheap

- Only a native TCP listener with a proven HandlerFunc or a standard ServeMux, the default context and no connection hooks, so TLS, wrappers and HTTP/2 use the normal path
- The connection context is created late, only when something could see it
- A private IPv4 peer string fits in 22 bytes, and losing the string proof stops TCP reuse for good
- Reuse needs a finished private response, no write error, a clean close and removal from the active map, and the server keeps up to 64 idle connections
- The [network path](../src/net/httpaccept_linux_amd64.go) recycles the Go objects of a closed TCPConn, while every accept still gets a fresh OS socket
- The [socket tests](../src/net/httpaccept_linux_amd64_test.go) cover addresses, flags, deadlines, reads after reuse and closed listeners

### TCP reuse under load

One million requests over 100,000 connections went from 81.41 to 9.48 MiB median final RSS, against 13.20 MiB for stock Go, and the last 500,000 requests added 0 to 40 KiB

![HTTP/1.1 server RSS for 100,000 connections](nogc-tcp.svg)

Medians of three trials per build from the [CSV](nogc-tcp.csv), where request reuse is [7ffd00ad](https://github.com/neevets/go-nogc/commit/7ffd00ad792d1ff9941f10a50431ebeaee12274b)

| Workload | Build | Requests/s | p50 µs | p99 µs | p99.9 µs | Halfway KiB | Final KiB | GC traces |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| rotate | Go 1.27.5 | 141,334 | 86.333 | 548.554 | 2,192.463 | 13,636 | 13,516 | 1,015 |
| rotate | Request reuse | 136,661 | 94.912 | 488.348 | 1,593.986 | 45,692 | 83,364 | 0 |
| rotate | TCP reuse | 141,290 | 94.060 | 416.201 | 1,484.245 | 9,668 | 9,708 | 0 |
| keep | Go 1.27.5 | 163,226 | 81.888 | 385.111 | 933.073 | 13,684 | 13,536 | 857 |
| keep | Request reuse | 158,223 | 90.441 | 288.546 | 965.320 | 7,380 | 7,404 | 0 |
| keep | TCP reuse | 159,060 | 89.513 | 284.874 | 858.134 | 7,324 | 7,368 | 0 |
| single | Go 1.27.5 | 16,143 | 243.783 | 6,528.169 | 11,438.990 | 13,348 | 13,296 | 139 |
| single | Request reuse | 19,149 | 239.653 | 6,304.414 | 12,355.215 | 45,824 | 83,520 | 0 |
| single | TCP reuse | 17,141 | 238.504 | 5,800.915 | 11,216.203 | 9,856 | 9,892 | 0 |

- **rotate**: one million GETs, a new connection every ten requests, 3.39% faster than request reuse
- **keep**: one million requests on fixed connections, 0.53% faster
- **single**: one connection per request for 100,000 requests, 10.49% slower, with results from 15,264 to 70,627 requests/s, so loopback noise is huge
- All 18,900,000 responses matched, and a three million request run stayed between 9,420 and 9,524 KiB
- A counted run saw 99,976 TCP handoffs and heap allocations fell from 1,502,201 to 2,462, but this is not a hard memory bound

### TCP validation and limitations

- 10,000 requests with Connection close kept exactly six open descriptors the whole time
- The race suite passed 640 tests, and processheap passed 621 of 624 net/http tests as before
- The socket tests passed five times in each mode, and only unix socket tests failed in this sandbox with EPERM, in both builds
- Vet reports an existing uintptr warning in syscall_unix.go that is there without the new file too

```sh
GOEXPERIMENT=processheap CGO_ENABLED=0 bin/go test -count=5 -tags=httpownershiptest -run='^TestHTTPAcceptTCP$' net
GOEXPERIMENT= CGO_ENABLED=1 bin/go test -race -count=5 -tags=httpownershiptest -run='^TestHTTPAcceptTCP$' net
sh src/cmd/compile/internal/test/testdata/nogc/httpownership.sh
```

### HTTP connection turnover

Older results, from before TCP storage reuse

- At one million requests over 100,000 connections, median final RSS fell from 432.32 to 81.28 MiB, against 13.28 MiB for stock Go
- **The heap still grew with the number of connections**, and the 7.26 MiB result only applies to 16 fixed connections
- The [server change](https://github.com/neevets/go-nogc/commit/4104da2c669adc7e45037b84348f92b46b629139) lets a Server keep up to 64 idle request slots for the next client, cleared before reuse

![One million GETs with 100,000 TCP connections](nogc-churn.svg)

Medians of three runs from the [raw samples](nogc-churn.csv), where the previous build is [74703f61](https://github.com/neevets/go-nogc/commit/74703f61f55e6a6a0498b1c6a7cc63566d7230bf)

| Workload | Build | Requests/s | p50 µs | p99 µs | p99.9 µs | Halfway KiB | Final KiB | GC traces |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| rotate | Go 1.27.5 | 140,232 | 87.420 | 546.594 | 1,251.937 | 13,340 | 13,600 | 1,012 |
| rotate | Previous | 136,500 | 95.216 | 449.491 | 1,307.495 | 225,280 | 442,692 | 0 |
| rotate | Handoff | 147,052 | 92.008 | 356.747 | 1,013.451 | 45,620 | 83,232 | 0 |
| keep | Go 1.27.5 | 157,004 | 83.209 | 403.141 | 1,354.880 | 13,496 | 13,572 | 862 |
| keep | Previous | 168,182 | 86.303 | 262.857 | 723.083 | 7,404 | 7,440 | 0 |
| keep | Handoff | 161,548 | 89.558 | 274.886 | 707.559 | 7,376 | 7,396 | 0 |
| single | Go 1.27.5 | 17,658 | 263.903 | 6,477.289 | 12,058.027 | 13,236 | 13,260 | 140 |
| single | Previous | 19,157 | 276.137 | 6,478.983 | 11,657.465 | 163,848 | 319,564 | 0 |
| single | Handoff | 15,068 | 236.197 | 6,181.168 | 11,414.032 | 45,928 | 83,512 | 0 |

- **rotate** got 7.73% faster, and memory still grew about 769 bytes per new connection
- **keep** got 3.94% slower and ended at 7.22 MiB
- **single** used 73.87% less memory and was 21.34% slower, with huge spread between runs

### Release checks without collection

- Three upstream transport tests force `runtime.GC` and wait for cleanups, so in processheap they fail or time out and still count as failures
- A separate [transport test](../src/net/http/requestslots_transport_linux_amd64_test.go) checks explicit closes, cancel maps and connection counters after broken and concurrent POSTs
- The [handoff tests](../src/net/http/requestslots_linux_amd64_test.go) passed 25 times in processheap and 20 times with the race detector

```sh
CGO_ENABLED=1 GOEXPERIMENT= bin/go test -race -short -count=1 -timeout=150s \
    -tags=httpownershiptest -gcflags='net/http=-d=httpownership=1' net/http
```

### Repeat the workload

Run on Linux/amd64 with procfs, this fork bootstrapped, stock Go 1.27.5 in STOCK and a clean http-echo checkout at the pinned revision in ECHO, both absolute paths

```sh
set -eu
export CGO_ENABLED=0 GOMAXPROCS=8 GOTOOLCHAIN=local GOEXPERIMENT= GOFLAGS=
root=$PWD
out=$(mktemp -d)
export GOCACHE="$out/cache"
test "$(git -C "$ECHO" rev-parse HEAD)" = 767bbd9c3d1905acb04891d5c5e208de17b34a71
test -z "$(git -C "$ECHO" status --porcelain)"
bin/go build -o "$out/load" misc/nogc/load/main.go
(
    cd "$ECHO"
    GOCACHE="$out/stock-cache" "$STOCK/bin/go" build -mod=readonly -trimpath -ldflags="-s -w" -o "$out/stock" .
    export GOEXPERIMENT=processheap
    "$root/bin/go" build -mod=readonly -trimpath -ldflags="-s -w" -o "$out/arena" .
    "$root/bin/go" build -mod=readonly -trimpath -tags=processheapstats -o "$out/stats" .
)
(
    cd misc/nogc/routefilter
    export GOEXPERIMENT=nogc
    "$root/bin/go" mod download
    "$root/bin/go" mod verify
    "$root/bin/go" build -mod=readonly -buildvcs=false -trimpath -ldflags="-s -w -buildid= -X=main.limit=4" -o "$out/route" .
    "$root/bin/go" build -mod=readonly -buildvcs=false -trimpath -tags=nogcstats -ldflags="-X=main.limit=4" -o "$out/route-stats" .
)
for run in 1 2 3; do
    "$out/load" -reference "$out/stock" -server "$out/stock"
    "$out/load" -reference "$out/stock" -server "$out/arena"
    "$out/load" -match -clients=4 -server "$out/route"
done
"$out/load" -match -clients=4 -server "$out/route-stats"
# "arena" is the current processheap release, including cross-connection reuse.
for run in 1 2 3 4; do
    "$out/load" -reference "$out/stock" -server "$out/stock" -n=1000000
    "$out/load" -reference "$out/stock" -server "$out/arena" -n=1000000
done
"$out/load" -reference "$out/stock" -server "$out/stats" -n=1000000
"$out/load" -reference "$out/stock" -server "$out/arena" -n=3000000
```

For the TCP comparison set PREVIOUS to the release built at 7ffd00ad, and for the older turnover test compare 74703f61 with 7ffd00ad

```sh
for bin in "$out/stock" "$PREVIOUS" "$out/arena"; do
    "$out/load" -reference "$out/stock" -server "$bin" -n=1000000 -reconnect=10 -alternate
    "$out/load" -reference "$out/stock" -server "$bin" -n=1000000
    "$out/load" -reference "$out/stock" -server "$bin" -n=100000 -reconnect=1 -alternate
done
"$out/load" -reference "$out/stock" -server "$out/stats" -n=1000000 -reconnect=10 -alternate
"$out/load" -reference "$out/stock" -server "$out/arena" -n=3000000 -reconnect=10 -alternate
```

For the older builds, bootstrap each linked revision in its own tree with its own empty cache, leave more than 2 GiB of free RAM for the earlier arena, and run the four servers in this order, where A is stock, B the earlier arena, C private requests and D private strings and logging

| Trial | First | Second | Third | Fourth |
| --- | --- | --- | --- | --- |
| text1 | A | B | D | C |
| text2 | B | C | A | D |
| text3 | C | D | B | A |
| text4 | D | A | C | B |

### Go regression checks

The [compatibility runner](../src/cmd/compile/internal/test/testdata/nogc/compatibility.sh) ran the same 144 top-level `// run` programs in each profile after the bounded slice change on top of `35d62ea8`

- The normal fork and hybridgc passed all 144
- Strict nogc passed 23, rejected 103 at compile time and 18 at link time, and none failed after linking
- Processheap passed 136: six failed GC or finalizer checks, `gc2.go` saw too many live objects, and `heapsampling.go` ran out of memory under the 2,500,000 KiB limit
- The runner checks those eight known failures, and any new failure fails the run

| Selection | Regular fork | processheap | Strict nogc |
| --- | ---: | ---: | ---: |
| Top-level upstream run recipes | 144/144 | 136/144 | 23/144 |
| Upstream net/http active top-level tests, short mode | 624/624 | 621/624 | Unsupported |
| Additional std packages with tests, short mode | 162/165 | 153/165 | Unsupported |

- The net/http row was rerun after the ownership changes, and the other rows are older
- In processheap TestTransportPersistConnLeakNeverIdle and TestTransportPersistConnContextLeakMaxConnsPerHost fail, and TestTransportGCRequest times out
- log/syslog, net and os failed in both modes because the sandbox restricts sockets
- Extra processheap failures came from running out of memory in encoding/gob, math/big and sync, and from GC-dependent tests in crypto/tls, io, reflect, time, unique and weak
- This is a sample, not a percentage of the whole Go language

```sh
set +e
export CGO_ENABLED=0 GOMAXPROCS=4 GOTOOLCHAIN=local GOEXPERIMENT=
dir=src/cmd/compile/internal/test/testdata/nogc
sh "$dir/compatibility.sh"
sh "$dir/processheap.sh"
sh "$dir/audit.sh" --require-no-gc
# Run failures independently so that a timeout does not hide later tests.
bin/go test -count=1 -short -timeout=120s net/http
GOEXPERIMENT=processheap bin/go test -count=1 -short -timeout=120s -skip='^TestTransportGCRequest$' net/http
GOEXPERIMENT=processheap bin/go test -count=1 -short -timeout=10s -run='^TestTransportGCRequest$' net/http
out=$(mktemp -d)
bin/go list std | grep -Ev '(^internal/|/internal/|^vendor/|^runtime(/|$)|^unsafe$|^nogcio$|^net/http$|^cmd/)' >"$out/paths"
cat > "$out/limit" <<'LIMIT'
#!/bin/sh
ulimit -v 2500000
ulimit -t 45
exec timeout -k 3 80 "$@"
LIMIT
chmod +x "$out/limit"
for mode in '' processheap; do
    GOEXPERIMENT="$mode" bin/go test -p=3 -count=1 -short -timeout=70s -exec="$out/limit" $(cat "$out/paths")
done
```
