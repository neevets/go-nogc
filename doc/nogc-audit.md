# Memory profile audits

The three profiles have different runtime contracts. This report covers
[hybridgc](#hybrid-gc-on-linuxamd64), the [standalone target](#standalone-packet-audit-on-linuxamd64)
and the [earlier third-party and processheap measurements](#third-party-load-audit).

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

The [native workflow](../.github/workflows/multiplatform-verify.yml) built the fork with Go 1.26.12 on
[five GitHub-hosted runners](https://github.com/neevets/go-nogc/actions/runs/50770902395). Each runner checked that the
host and target architectures matched. It inspected the map and packet
binaries for the expected hybrid memory helpers, then ran both probes.
It also built `api`, ran the `botapi` tests and sampled the worker once.
The build times below were measured separately on Linux/amd64.

All five targets support typed per-P map reuse. Only Linux/amd64 uses
the native HTTP/1 and TCP slot optimizations. The paired soak controller
reads Linux process statistics. The macOS and Windows builds expose
the worker only.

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

[All 40 builds](nogc-buildcost.csv) · [Measurement script](../misc/nogc/buildcost.py) · [Cross-build checks](../misc/nogc/cross-hybrid.sh)

The API median fell slightly in both cases. The larger dependency graph
showed a regression of 1.79 s cold and 127 ms warm. Both binaries grew
by less than 1%. These results do not support a blanket claim of negligible
build cost.

These are end-to-end wall times. Cold builds include dependencies and
linking. Warm builds may skip compilation entirely. Neither isolates the
time spent in escape analysis. Five trials on a shared host cannot establish
a universal millisecond overhead.

### Reproduction

Run from the fork root with a built toolchain and a separate official
Go 1.27.5 installation. The script prefetches modules before timing,
disables the module proxy during measurement, alternates toolchain
order by trial and creates a new GOCACHE per workload, toolchain and trial.
The OS page cache is left intact. Both builds use GOMAXPROCS=8,
GOAMD64=v1, CGO_ENABLED=0, `-trimpath -buildvcs=false` and default debug
information. The shared host reported an AMD EPYC 9V45 processor.

```sh
STOCK_GO=/opt/go1.27.5/bin/go python3 misc/nogc/buildcost.py > builds.csv
sh misc/nogc/cross-hybrid.sh
```

The cross-build script checks the map and byte-region helper symbols
in separate fixtures and rejects Linux/amd64 accept and OS-region helpers
in the portable API executables. Linux/amd64 validation covered
`hybridgc.sh`, `httpownership.sh`, race-instrumented tests and the independent
`audit.sh --require-no-gc` check for the standalone profile. Instrumented
builds disable raw borrowing, so race tests cover a different allocation path.

## Hybrid GC on Linux/amd64

`GOEXPERIMENT=hybridgc` keeps Go's scheduler, collector, stack maps and
write barriers. It adds opportunistic local and HTTP/1 reuse with no syntax
changes. It is mutually exclusive with `processheap` and `nogc`. The build
driver rejects a manual `goexperiment.hybridgc` tag. The compiler's full
version separates hybrid build artifacts in the cache.

### GC stress, fuzzing and self-hosting

These checks ran on Linux/amd64 with Go 1.27.5, `GOMAXPROCS=2` and
`CGO_ENABLED=0` except for the race build. The compiler sources were at [70215fac](https://github.com/neevets/go-nogc/commit/70215facaadcb644b5711e57a741cb73b88a6b81).
The tests below exercise specific workloads. They cannot rule out every
dangling pointer, stale read or source of nondeterminism.

| Check | Observation |
| --- | --- |
| GC stress | `encoding/json`, `misc/nogc/botapi`, the `hybridmap` executable and `net/http -short` passed with `GOGC=1` and `GODEBUG=gccheckmark=1,clobberfree=1,invalidptr=1`. The request arena retained 10,000 snapshots across 20,000 loans, 10,000 spills and 90 GC cycles. |
| Fuzzing | Three minutes per target with one worker. `FuzzUnmarshalJSON` completed 522,188 executions and `FuzzHybridJSONSlot` completed 65,338. Neither reported a failure. |
| Self-hosting | All four stage 2 and stage 3 executables matched byte for byte with both `sha256sum` and `cmp`. |
| Caddy | Caddy v2.11.9 handled 10,000 simultaneous reverse proxy requests. All replies matched, with no server panic or unexpected status. |

The [HTTP fuzz test](../src/net/http/requestjson_fuzz_linux_amd64_test.go)
sends two POSTs over one HTTP/1 connection. It compares the first response
with a decoder outside the handler, then checks the exact response to a
fixed request with missing fields. Counters check for slot reuse and
reject fallback. Seeds include malformed JSON, truncated arrays and
invalid UTF-8. The test covers bodies of 1–8,192 bytes with valid HTTP
framing. All seven seeds also passed under the GC settings below.
A separate race build passed the seeds, map traffic and JSON retention tests.

#### Reproducing the GC and fuzz tests

Run from the fork root with a built toolchain. The `-exec` wrapper applies
the GC settings to the test executables. The fuzz runs use normal GC
settings and the standard library module as their working directory.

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

Stage 1 used `src/make.bash` with the official Go 1.27.5 bootstrap and
an empty `GOEXPERIMENT`. Each subsequent build used the preceding
stage's driver, assembler, compiler and linker with `GOEXPERIMENT=hybridgc`.
Both builds forced recompilation with `-a` and used the same sources and
flags. Each build trace recorded 605 invocations of the preceding compiler.
The comparison covers complete executables, including Go build IDs.

| Binary | SHA-256 for stages 2 and 3 |
| --- | --- |
| `go` | `a0d45e7177c5fbfdbb14d684d59cd37e44828f05dc9fcb820898759bfbb396a2` |
| `compile` | `f9b899def416739a4b7a0230b23b297febb36d41cf6d8245d4bb3f071b541b89` |
| `asm` | `113da303a9e33531f7451cb422c3c2fae98364103fd00ce6f1830540ce4154d8` |
| `link` | `6d86b490d7fe9355c50dce5479cfdea1c0bc437137b84fe4a59821e2e7cc413b` |

To repeat in a clean checkout, set `GOROOT_BOOTSTRAP` to the absolute path
of a stock Go 1.27.5 installation. Run this in a fresh shell from the
repository root.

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

The [Caddy check](../misc/nogc/caddycheck/caddy_test.go) reads Go build
metadata before starting the server. The CLI printed `unknown`, so the
version came from the embedded main module
[`v2.11.9`](https://github.com/caddyserver/caddy/tree/v2.11.9)
with checksum `h1:bhZtcRKQOq0fuLvEgCdPYvUxXyGn9kzjG4lh2332DTE=`.
Stock Go ran the client and upstream on loopback. Caddy accepted HTTP/1
requests and forwarded them over cleartext HTTP/2. The upstream held
every response until it had 10,000 distinct requests active at once.
The client checked every status and JSON ID, plus Caddy's own JSON
response and a static file before and after the batch. The check also
examined server output for panics and required a clean shutdown.

Set `STOCK_GO` to an absolute path to the stock Go binary. The test
used a per-process file descriptor limit of 16,384. Run these commands
from the fork root.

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

* The compiler defaults to `nogcstack` and `nogcregion=2` for eligible
  application code. Only proven pointer-free byte storage and snapshots
  can use raw regions. The serving goroutine can borrow a lazy 64 KiB
  slab. A loan has its own cleanup token. Oversized requests use the
  function-scoped allocator. Child goroutines do not inherit the loan.
  Unproven objects stay on the ordinary GC heap.
* `httpownership=1` runs the existing handler analysis automatically.
  The runtime checks the actual handler entry and separately checks
  whether text can be reused. An unknown handler keeps a normal request
  and can retain the parsed data. A published string detaches its backing
  storage. TCP reuse, access log formatting and bounded body decoding
  keep their existing independent checks. See the [ownership rules](#http1-request-ownership)
  and [bounded POST limits](#bounded-post-and-json-decoding).
* A proven call to the supported JSON encoder or decoder borrows one
  typed scratch record from its HTTP/1 connection. The serving goroutine
  removes the record before I/O, so a reentrant writer cannot overwrite
  the in-flight value. The record stores the encoder, two decoder states,
  options and an addressable value. All pointers remain visible to the
  marker. The value is zeroed and reader references are detached before
  reuse. Oversized buffers above 64 KiB are dropped and errors discard the
  record. Decoded text uses a separate 4 KiB buffer cleared at request end.
  A dynamic handler cannot borrow that cache. Discarding an unproven
  request leaves the idle JSON state available to the next private route.
* This removes shared pool lookups for those scratch records without
  pinning a goroutine to a P. Go's standard `sync.Pool` already has a
  P-local fast path. Other pool and synchronization costs remain. The
  measurements below cover the combined profile and do not isolate the
  speed of the JSON change.

### Local JSON maps and Fiber

#### What the compiler can prove

On Linux/amd64, hybrid builds with JSON v2 enabled keep the existing
stack allocation for small maps whose address never escapes. The new
pass runs after escape analysis for optimized application code. It
recognizes up to four top-level definitions per function with a constant
hint from zero through eight. The key must be built-in string. The value
can be built-in int, string or bool, or a method-free record with exported
scalar or flat scalar slice fields that fits in a map slot. The ordinary
escape decisions for keys, values and slice backing arrays remain intact.

A candidate must be used only for indexing, length and synchronous
encoding with `encoding/json.Marshal` or `json.NewEncoder(w).Encode`.
The analysis also accepts a map field in an immediately encoded simple
record. It recognizes the inlined Marshal formal. Reassignment, returning
the map, aliases, captures, publication, deferred or asynchronous calls,
unknown consumers and methods on the map or element all prevent reuse.
The HTTP/1 proof additionally permits plain `map[string]int` and
`map[string]string` fields alongside slices for immediate encoding or a
bounded decode into a private destination. Preloaded or retained fields
invalidate the decode proof. Decoder-created maps remain GC allocations.

The compiler registers cleanup at entry with a zeroed two-pointer token.
A branch that never executes make has nothing to release. Each P holds
at most four idle single-group maps. Type hashes select a slot and exact
type identity guards reuse. The runtime takes the map out before returning
it and clears it with typed write barriers on release, including unwind.
A grown map returns to ordinary GC management. The P is pinned only
during each exchange. Clearing, encoding and user code run unpinned.
A goroutine can finish on a different P. No raw region holds Go pointers.

The [fixture](../src/cmd/compile/internal/test/testdata/nogc/hybridmap/main.go)
covers scalar maps, service values with slice fields, a literal wrapper,
a lookalike encoder, retained maps, goroutines, early return, nested writes,
a panic, GC and growth beyond eight keys. The regression script checks
the three accepted sites and linked helpers in release and race builds.
The HTTP tests exercise published and preallocated maps, duplicate keys,
null, empty, malformed and large inputs on a single keep-alive connection.

#### Why the earlier 22% gap was inconclusive

We repeated [the earlier comparison](#fiber-v380-and-disgo-v0200)
before changing the workload. Three 50,000-operation trials with the
original binaries measured 29.023 µs/op for Go and 27.943 for hybrid
on Gateway + Fiber. A third build with the application's HTTP proof
disabled measured 34.014. All three used 199 allocations/op. The sign
of the original gap reversed even with the original code. This control
cannot attribute that gap to HTTP proof checks. It does not turn off
regional lowering across the dependency graph.

There was measurable redundant work. In a separate intermediate profile,
`runtime.nogcRegionReleaseOS` accounted for 20 ms of 9.82 CPU seconds,
including calls from Disgo's snowflake decoder. Disassembly of
`(*ID).UnmarshalJSON` showed four stack defer registrations and four
release wrappers for comparisons in two inlined `bytes.Equal` calls.
Go already lowered those conversions to temporary views. The planner
now skips direct comparisons and read-only map lookups, leaving evaluation
order to Go. The remaining real snapshot uses the usual stack buffer up
to 32 bytes and a regional copy above it. The revised decoder has one
open-coded cleanup for that snapshot and no stack defer registrations.
Client-only gzip and connection-close headers bypass the check for a
private HTTP server response.

The Fiber handler still passes `cache.status()` to an opaque interface.
Its returned maps must remain valid in the caller. No map from this path
enters the P cache. Instead, deterministic encoding of exact string-to-int
and string-to-string maps uses typed lookups after sorting, preserving
the standard token and element encoders. Decoder allocation hints inspect
at most 64 buffered bytes for compact integer or string arrays of up to
four items. They consume no input and leave parsing and validation to
the existing decoder. Custom codecs retain the general path.

#### Paired benchmark results

The [reproduction commands](../misc/nogc/botapi/README.md#run-tests-and-benchmarks)
use real Fiber v3.8.0 and Disgo v0.20.0 with synthetic Gateway messages.
The original end-to-end handlers, event payloads, validation and timing
code are unchanged. Each build ran six fresh processes of 100,000
operations per benchmark with alternating build order, GOMAXPROCS=8,
GOGC=100, no memory limit and CGO disabled. These are per-column medians
on the same shared Linux/amd64 AMD EPYC 9V45 host. Gateway and GatewayFiber
use eight parallel workers. Time/op divides elapsed wall time by operations.
The percentiles measure individual operations including client validation.
Heap readings include the harness and timing array after two forced
collections outside timing. The new isolated benchmarks run serially.

| Workload | Build | ns/op | B/op | Allocations/op | Heap before → after, B | p50 µs | p99 µs | p99.9 µs |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Gateway | Go 1.27.5 | 3,810.5 | 3,346 | 22 | 1,311,368 → 1,343,304 | 10.975 | 385.1 | 1,602 |
| Gateway | hybridgc | 3,581 | 3,347 | 22 | 1,316,280 → 1,346,616 | 11.225 | 358.3 | 1,137.5 |
| Gateway + Fiber | Go 1.27.5 | 32,698.5 | 18,496.5 | 200 | 1,423,308 → 1,689,484 | 122.05 | 1,642.5 | 4,467 |
| Gateway + Fiber | hybridgc | 32,919.5 | 17,920.5 | 169.5 | 1,425,140 → 1,709,624 | 120.55 | 1,802.5 | 4,793 |

The combined workload saved 15.25% of allocations and 3.11% of allocated
bytes. Hybrid took 0.68% more time per operation, with three wins out of
six. Its p50 fell 1.23%, but p99 and p99.9 rose 9.74% and 7.30%. The
heap after collection was 20,140 bytes higher. Gateway by itself took
6.02% less time per operation at an unchanged 22 allocations.

| Serial workload | Go → hybrid ns/op | Go → hybrid B/op | Go → hybrid allocations/op |
| --- | ---: | ---: | ---: |
| Status snapshot + Marshal | 6,976.5 → 6,944 | 3,589 → 3,525 | 32 → 24 |
| Local map of counts + Marshal | 562.65 → 436.15 | 328 → 56 | 8 → 4 |
| Local map of services + Encode | 746.9 → 539.1 | 536 → 72 | 6 → 4 |

The status-only measurement removes network and client work and saves
eight allocations. The rest of the combined reduction includes client
decoding. In separate CPU and allocation profiles of 100,000 combined
operations, `reflect.growslice` fell from 35.86% to 23.82% of sampled
objects. Fiber `App.next` accounted for 14.62% versus 14.31% cumulative
CPU and Disgo `Message.UnmarshalJSON` for 11.91% versus 11.75%.
No region cleanup sample appeared in the final CPU profile. The absence
of samples cannot prove zero overhead.

#### Repeat with 200,000 operations

We ran six more pairs in a new session on the same CPU model, using
the same binaries and settings, with hybrid first in odd pairs. Keep
these results separate. The execution environment changed between series and absolute
times shifted substantially in both builds.

| Workload | Build | ns/op | B/op | Allocations/op | Heap before → after, B | p50 µs | p99 µs | p99.9 µs |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Gateway | Go 1.27.5 | 2,992.5 | 3,341 | 22 | 2,114,080 → 2,149,456 | 10.0525 | 285.15 | 1,318.5 |
| Gateway | hybridgc | 3,042.5 | 3,341 | 22 | 2,117,648 → 2,156,480 | 10.52 | 276.7 | 1,096.05 |
| Gateway + Fiber | Go 1.27.5 | 20,931 | 18,121 | 198 | 2,230,704 → 2,503,164 | 86.265 | 1,146.5 | 3,849 |
| Gateway + Fiber | hybridgc | 20,812.5 | 17,590 | 168 | 2,236,976 → 2,529,100 | 86.69 | 1,065.5 | 3,291.5 |

The combined workload again saved 15.15% of allocations and 2.93% of
bytes. Hybrid took 0.57% less time per operation, winning three of six
pairs. Its p50 rose 0.49%, p99 fell 7.06% and p99.9 fell 14.48%.
The heap after collection was 25,936 bytes higher. Gateway by itself
took 1.67% more time at an unchanged 22 allocations. Only the combined
allocation reduction was consistent across both series. These trials
do not establish a latency win or a long-term memory bound.

The final build passed `hybridgc.sh`, `httpownership.sh` and the separate
standalone `audit.sh --require-no-gc` gate. Race runs covered the bot
module, HTTP, JSON, map internals and the compiler fixture. The fixture
also passed with inlining disabled.

The [raw CSV](nogc-botapi.csv) labels the original results `5d17517`,
the three-way repeat `control`, two development builds `lookup` and
`skip-temporaries`, and the release measurements `maps` and `repeat`. The two intermediate
series isolate stages of development but ran at different times on a
shared host. Empty latency and heap fields identify serial microbenchmarks.
The median of even samples can include half an allocation. Compare heap
only across equal operation counts.

### Slice POSTs and bot workloads

The following slice and bot measurements are the baseline at `5d17517`.
See [the map results](#local-json-maps-and-fiber) for the later comparison.

In hybrid builds the compiler can now certify one level of unnamed
slices of built-in string, int and bool or simple records of these
scalars. Both record levels must contain only exported, non-embedded
fields, have no methods and occupy 1–256 bytes each. Pointer receivers,
named slices, nested slices, interfaces and pointers take the ordinary
path. Decode requires a local destination, a bounded MaxBytesReader and
an immediate Decode. Assigning a slice field before decoding could expose
borrowed strings through its original backing array. That case, retaining
a decoded field and capturing the destination all prevent reuse.

The slot caches the typed, addressable record. Assignment copies slice
headers. Reset drops the references without modifying user arrays. The
backing arrays keep their ordinary Go lifetime. A private, nonempty
decode starts a new slice with up to four elements, at most 64 bytes
of speculative space. Empty and null remain distinct. After a dynamic
handler the next input text slab uses 192 bytes instead of 1 KiB.
Overflow strings are copied and any potentially published slab is
detached. The collector, stack maps and write barriers stay active.

#### Serial POST and the EOF watcher

The [serial control](../misc/nogc/botapi/flat_test.go) uses a real
loopback server and one client in the same process, 30,000 verified
POSTs per run. It includes client allocations. The earlier 26.8 and
36.9 µs figures came from a different session. We reconstructed the
pre-tuning variant with the new slice proof before the reader and
JSON scratch changes. It is an intermediate build, not the previous
published compiler.

| Serial control | Trials | Median µs/op | B/op | Allocations/op |
| --- | ---: | ---: | ---: | ---: |
| Go 1.27.5 | 9 | 39.277 | 9,426 | 107 |
| hybridgc | 9 | 34.599 | 6,850 | 77 |
| hybridgc before tuning | 3 | 59.888 | 6,764 | 78 |
| hybridgc with handler proof disabled | 3 | 46.947 | 9,486 | 107 |

The [first three trials](nogc-serial.csv) measured 44.482 µs for Go
and 46.093 µs for optimized hybrid. That is a residual 1.611 µs gap
and a 13.795 µs improvement over the intermediate build. Six additional
alternating pairs brought the overall medians to 39.277 and 34.599 µs.
Hybrid won five of nine pairs. The median paired difference was −5.679
µs. The roughly 10 µs penalty did not persist, but the overlap is too
large to promise a serial speedup.

The initial slot-only JSON benchmark took 2,387 ns, 392 B and 9
allocations per operation. The revised slot took 2,628 ns, 352 B and 5
allocations, versus 2,798 ns, 1,090 B and 15 allocations on the ordinary
path in the same hybrid build. These are medians of three 250 ms runs.
The isolated slot time got worse despite fewer allocations. In an
exploratory A/B, restoring only the EOF watcher moved serial time from
52.149 and 63.452 µs to 45.733 and 45.770 µs. This points to the read
handoff as the larger effect. A bounded private POST now arms the
standard background read at EOF. finishRequest joins the reader before
reset. A concurrent disconnect and write failure share an atomic
cancellation flag.

#### Separate server and load generator

The `slices` rows of [nogc-hybrid.csv](nogc-hybrid.csv) are three pairs
of one million HTTP/1.1 POSTs per build. Each trial used one fresh
server, 16 persistent connections and a separate driver on the same
Linux/amd64 host. A third process served official Go 1.27.5 reference
responses. The driver rotated request values, including HTML-sensitive
text, checked the expected status and JSON and compared complete wire
responses against the reference for each path. All six million matched.
Each body contains two guild records, roles and integer codes. The
handler applies a 4 KiB input limit. Both binaries used CGO disabled,
GOMAXPROCS=8, GOGC=100, no memory limit, trimpath and stripped symbols.
Build order alternated. Values are per-column medians.

| Per million slice POSTs | Go 1.27.5 | hybridgc | Change |
| --- | ---: | ---: | ---: |
| Requests/s | 81,497 | 120,823 | +48.25% |
| p50 µs | 119.154 | 93.113 | −21.85% |
| p99 µs | 1,456.321 | 706.525 | −51.49% |
| p99.9 µs | 3,773.760 | 2,437.520 | −35.41% |
| GC cycles | 1,527 | 96 | −93.71% |
| Heap allocations | 44,846,533 | 5,994,781 | −86.63% |
| Allocated bytes | 3,694,104,216 | 273,142,288 | −92.61% |
| Heap after two collections, bytes | 554,736 | 630,552 | +13.67% |
| Final RSS KiB | 14,580 | 14,684 | +0.71% |

No collection was forced during timing. Hybrid retained 75,816 extra
bytes after the two post-run collections. Throughput ranged from
72,039 to 82,225 requests/s for stock and 101,480 to 145,740 for
hybrid. Host scheduling and client work affect these numbers.

#### Mixed traffic after tuning

One additional pair ran the original mixed workload for ten million
requests per server without restarting. The CSV identifies these rows
as `mixed-recheck`. The builds ran sequentially, stock first. All
20 million responses matched and neither server forced a collection
during the load.

| 10M mixed | Requests/s | p50 µs | p99 µs | p99.9 µs | NumGC | Final RSS KiB |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Go 1.27.5 | 139,435 | 87.725 | 555.664 | 2,268.323 | 11,816 | 14,596 |
| hybridgc | 146,684 | 87.185 | 473.977 | 2,012.881 | 3,609 | 14,788 |
| Change | +5.20% | −0.62% | −14.70% | −11.26% | −69.46% | +1.32% |

Hybrid used 9,016,533,944 allocated bytes versus 28,366,386,040
and retained 625,912 bytes versus 559,016 after two collections.
Hybrid RSS ranged from 14,472 to 14,788 KiB after the first million.
The previous +37.28% p99.9 regression did not recur here. Both absolute
p99.9 values exceeded the old measurements. A single new pair on a
shared host cannot isolate the cause or establish a durable improvement.

#### Fiber v3.8.0 and Disgo v0.20.0

The [isolated module](../misc/nogc/botapi) uses Disgo's Gateway
decoder with synthetic MESSAGE_CREATE events, a synchronized cache
and a real Fiber listener. The combined workload also reads a nested
status response over TCP and validates its maps, counts and slices.
There is no live Discord connection. These routes use Fiber's own
dispatch. They do not inherit net/http handler certification.

[Three trials](nogc-botapi.csv) of 50,000 operations per build used
eight parallel workers. The table shows medians. Time/op is elapsed
wall time divided by the operation count. The percentiles measure
individual worker latency. The retained heap includes the in-process
client, server and timing array after two forced collections.

| Workload | Build | ns/op | B/op | Allocations/op | Heap before → after, B | p50 µs | p99 µs | p99.9 µs |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Gateway | Go 1.27.5 | 4,261 | 3,347 | 22 | 909,728 → 937,256 | 11.43 | 505.1 | 2,212 |
| Gateway | hybridgc | 4,883 | 3,346 | 22 | 913,680 → 941,448 | 11.58 | 664.9 | 2,415 |
| Gateway + Fiber | Go 1.27.5 | 33,295 | 18,364 | 199 | 1,017,440 → 1,281,744 | 116.9 | 2,141 | 4,748 |
| Gateway + Fiber | hybridgc | 40,633 | 18,428 | 199 | 1,020,832 → 1,356,560 | 132.7 | 2,545 | 6,069 |

The combined workload used the same median allocation count and took
22.04% more time per operation on hybrid. The ranges overlapped. Separate
100,000-operation CPU profiles put Disgo's Message.UnmarshalJSON at
12.00% cumulative in both builds. Fiber App.next accounted for 12.70%
in stock and 12.56% in hybrid. In the hybrid allocation profile,
reflect.growslice, io.ReadAll and cache.status contributed 16.42%,
12.96% and 12.10% of sampled bytes directly. This includes client work.

#### Soak kit and regression coverage

[Run the paired test](../misc/nogc/botapi/README.md#paired-24-hour-soak)
with `STOCK_GO=/opt/go1.27.5/bin/go sh misc/nogc/soak.sh -csv soak.csv`.
It defaults to 24 hours, one sample per minute, 16 clients and a target
of 1,000 requests/s **per build**. Both servers run concurrently with
a separate stock driver. The five routes cover certified GET and POST,
dynamic JSON, Gateway ingestion and Fiber status. The controller checks
each response, samples memory over pipes and reads process RSS from procfs.

The [published 24-hour run](nogc-soak.csv) built `0aa9008` and ran both servers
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

The short race-instrumented server check used a separate CSV.

The module built with CGO disabled under both toolchains. The concurrent
integration and histogram tests passed three times with the race detector.
A separate race build returned 100,000 exact slice POST responses with
99,984 slot reuses and zero fallbacks. Tests cover preloaded or retained
slices, unsupported methods and field types, null, empty, duplicate or
malformed JSON, oversized text and pipelining across a half-close.
The hybrid, ownership and standalone no-GC regression scripts passed.

### Mixed HTTP results

The following mixed-traffic tables, graph and regression counts describe
the earlier build at `439bc3b`. The first 20 CSV rows belong to that
baseline. See the [new results](#slice-posts-and-bot-workloads) for the
slice and mixed recheck runs.

Each [server](../misc/nogc/api/main.go) ran in one process per trial on
Linux/amd64. The [load driver](../misc/nogc/load/main.go) used 16 local
HTTP/1.1 clients. Each connection interleaved three authorized GETs,
three POSTs limited to 4 KiB and two dynamic GETs per eight requests.
The dynamic route captures the request in a closure, grows a slice and
encodes a `map[string]any` through an interface. The compiler certified
the GET, POST and their wrappers and left the dynamic handler unproven.

![RSS, GC activity and allocation volume for mixed traffic](nogc-hybrid.svg)

| Traffic | Server | Requests/s | p50 µs | p99 µs | p99.9 µs | NumGC | Final RSS MiB |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 100k mixed | Go 1.27.5 | 128,011 | 88.792 | 695.041 | 2,324.701 | 113 | 13.78 |
| 100k mixed | hybridgc | 133,035 | 99.574 | 424.337 | 1,002.055 | 38 | 13.80 |
| 1M mixed | Go 1.27.5 | 147,819 | 84.747 | 466.566 | 1,416.251 | 1,154 | 14.04 |
| 1M mixed | hybridgc | 156,446 | 85.497 | 392.585 | 1,326.679 | 402 | 14.03 |
| 1M mixed | Change | +5.84% | +0.88% | −15.86% | −6.32% | −65.16% | −0.06% |
| 1M dynamic only | Go 1.27.5 | 153,703 | 81.212 | 503.932 | 1,491.633 | 1,225 | 14.16 |
| 1M dynamic only | hybridgc | 160,291 | 80.349 | 440.251 | 1,081.362 | 1,153 | 13.86 |
| 1M mixed, 100k connections | Go 1.27.5 | 113,783 | 100.681 | 744.340 | 2,165.163 | 1,317 | 14.26 |
| 1M mixed, 100k connections | hybridgc | 132,294 | 89.268 | 649.855 | 2,218.877 | 791 | 14.07 |
| 10M mixed | Go 1.27.5 | 159,836 | 80.991 | 427.667 | 1,283.824 | 11,765 | 14.37 |
| 10M mixed | hybridgc | 150,897 | 88.387 | 404.324 | 1,762.378 | 4,111 | 14.48 |
| 10M mixed | Change | −5.59% | +9.13% | −5.46% | +37.28% | −65.06% | +0.76% |

The first two pairs are per-column medians of three trials with alternating
build order. The other pairs are single runs. Release builds used
`-trimpath -ldflags="-s -w"`, `CGO_ENABLED=0`, `GOMAXPROCS=8`, `GOGC=100`
and `GOMEMLIMIT=off`. The host reported an AMD EPYC 9V45. The binaries
were 6,680,736 and 6,738,080 bytes respectively. Each timed request
includes the exchange and any reconnect. Client and server shared the
machine. The ranges for one million mixed requests overlapped at
137,944–154,188 requests/s for Go and 150,947–165,126 for hybridgc.
The 100k p50 increased 12.14% and the 100k-connection p99.9 increased
2.48%. Treat throughput differences as local observations.

### Allocation traffic and retained memory

| Median at 1M mixed | Go 1.27.5 | hybridgc | Change |
| --- | ---: | ---: | ---: |
| Heap allocations | 33,658,559 | 10,021,077 | −70.23% |
| Total allocated bytes | 2,835,568,344 | 1,037,506,128 | −63.41% |
| HeapAlloc at stop, bytes | 1,526,384 | 2,855,056 | +87.05% |
| HeapAlloc after two collections, bytes | 526,904 | 572,696 | +8.69% |
| Heap objects after two collections | 1,505 | 1,531 | +1.73% |

The server samples `runtime.MemStats` before listening and again after the
clients close. The table uses deltas for NumGC, Mallocs and TotalAlloc.
HeapAlloc at stop includes uncollected garbage. Two forced collections
after the timed work and the last RSS sample age both generations of
`sync.Pool` before reading retained memory. The server is still running
at that point. The hybrid build retained 45,792 more bytes at 1M.
Fewer heap allocations do not establish an 80–90% arena hit rate.

RSS comes from the server's `/proc/PID/smaps_rollup` before traffic and
after each tenth of the run. The median hybrid curve after 100k requests
stayed between 13.71 and 14.06 MiB through 1M. On dynamic-only traffic,
RSS was 13.80–14.07 MiB after warm-up and GC cycles fell just 5.88%.
In the separate 10M mixed run, the hybrid process stayed between 13.92
and 14.51 MiB from the first million through the tenth. It retained
597,968 bytes after the two collections compared with 557,648 for Go.
Neither curve shows sustained growth at these sampling points. Finite
runs with a fixed set of inputs cannot rule out leaks or predict memory
use with unbounded cardinality. The longer run also reversed the
throughput and p99.9 gains, despite a similar drop in NumGC.

All 32,600,000 responses across the first 20 CSV rows matched byte for byte.
The driver checked each complete response against a dictionary from a
separate live Go 1.27.5 process for the same case, including Date, header
order and framing. It also checked the reference status, content type
and expected body. No collection was forced during these loads.

The [raw results](nogc-hybrid.csv) include two diagnostic million-request
runs. With `-gcflags='-d=httpownership=0'` for the application, the server
allocated 2,727,438,448 bytes and took 1,111 GC cycles. With proof reporting
and `-tags=processheapstats`, it counted 1,000,000 snapshots and zero
raw region loans or spills. Typed request and JSON reuse account for the
main change in this workload. The raw byte path has its own stress test.

### Regression checks

| hybridgc net/http selection | Upstream passed | Fork passed | Skipped | Failed |
| --- | ---: | ---: | ---: | ---: |
| Short | 624 | 1 | 8 | 0 |
| Full | 629 | 1 | 3 | 0 |
| Full, race detector and httpownershiptest | 629 | 23 | 3 | 0 |

Counts use top-level tests from `go test -json -count=1`. The previous
624-test denominator was the active short suite. The full runs skipped
`TestHeaderWriteSubsetAllocs`, `TestLinuxSendfile` and
`TestTransportPoolConnHTTP2StrictMaxConcurrentRequests`.
The three [processheap failures](#go-regression-checks) now pass in all
three selections. They are `TestTransportGCRequest`,
`TestTransportPersistConnLeakNeverIdle` and
`TestTransportPersistConnContextLeakMaxConnsPerHost`.

The [regression script](../src/cmd/compile/internal/test/testdata/nogc/hybridgc.sh)
also checked JSON compatibility and reentrant writes, request retention,
the runtime layout and live symbols for barriers, marking and sweeping.
An instrumented server returned 100,000 exact mixed replies over 10,000
connections with no race report. Automatic raw regions are disabled under
race, ASan and MSan instrumentation. Separate release stress with
`GOGC=10` and `GODEBUG=gccheckmark=1,clobberfree=1,invalidptr=1` exercised
20,000 loans, 10,000 spills and retained values over 10,000 requests.
There were 283 GC cycles at the last request snapshot. The final retention
check passed. The existing `httpownership.sh` and strict no-GC audit passed.

A second-stage build using hybrid versions of `go`, `asm`, `compile`,
`link` and `preprofile` rebuilt all 230 compiler dependencies including
`cmd/compile` and excluding `unsafe`. Both trimmed compilers were byte
identical. The whole tool set must agree on the experiment for the
`-goversion` check.

A separate [unmodified http-echo checkout](https://github.com/hashicorp/http-echo/tree/767bbd9c3d1905acb04891d5c5e208de17b34a71)
returned 100,000 exact responses on alternating paths, wrote 50,000
verified access records and ended at 7,688 KiB RSS. Its output contained
no GC trace lines. This uninstrumented third-party program did not
report NumGC. The new [Fiber and Disgo workload](../misc/nogc/botapi)
adds local integration tests. Database clients and Sentry remain untested.

### Reproduce hybridgc

Start from the [normal bootstrap](nogc.md#build-and-try-it). Set
`STOCK_GO` to the absolute path of a separate official Go 1.27.5 binary.
The race checks require a C compiler. Run from the repository root.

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

The [packet](../src/cmd/compile/internal/test/testdata/nogc/packet/main.go),
[library](../src/cmd/compile/internal/test/testdata/nogc/stdpacket/main.go)
and [maps and text](../src/cmd/compile/internal/test/testdata/nogc/standalone/text.go)
probes in the README used the same two toolchains with
`-trimpath -ldflags="-s -w -buildid="` and `CGO_ENABLED=0`.
The fork used `GOEXPERIMENT=nogc` here. Output matched byte for byte
in each pair.

| Executable size in bytes | Go 1.27.5 | nogc |
| --- | ---: | ---: |
| Packet | 1,216,636 | 28,796 |
| Library | 1,228,924 | 28,796 |
| Maps and text | 1,245,308 | 53,372 |

## Standalone packet audit on Linux/amd64

`GOEXPERIMENT=nogc` builds the [packet probe](../src/cmd/compile/internal/test/testdata/nogc/packet/main.go)
as a static executable with one thread, a fixed 1 MiB stack and no Go
collector code. The program still uses a small part of the Go runtime.
The supported input is a `main` package plus checked pure Go application
dependencies with static initialization and
[reviewed library operations](#reviewed-standard-library-operations).
Ordinary builds and `GOEXPERIMENT=none` retain the GC.
The [processheap experiment](processheap.md) has a separate runtime
contract and is excluded from the standalone audit.

## Reproduce

[Bootstrap the fork](nogc.md#build-and-try-it) with `GOEXPERIMENT` empty.
Use a fresh build cache when changing compilers. Run these commands from
the checkout root on Linux/amd64. Only the target build uses `nogc`.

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

Both programs print `187290` to standard error. The probe parses a decimal
string at run time, with a default of 1,500 bytes and a limit of 1 MiB.
Use `-ldflags=-X=main.size=131073` to exercise a large uncached mapping.
The expected sum there is `16711680`.

The first audit retains the normal runtime while enabling the three
package flags. It expects to find the collector. The second audit selects
the standalone target without any compiler flags. Both commands should
exit successfully. The stricter audit requires `timeout`, an address-space
limit via `ulimit -v`, Python 3.8+, loopback TCP and unstripped Go executables.

## What changes in the target

1. **Build configuration.** [buildcfg](../src/internal/buildcfg/exp.go)
   recognizes the literal `nogc` before applying the `no` prefix rule.
   `nonogc` turns it off. Only Linux/amd64 and the Windows/amd64 console
   target are recognized. Other OS and architecture pairs fail early.
   The canonical experiment string participates in the existing Go build
   cache keys. The audit checks three distinct `internal/goexperiment`
   build IDs in one cache. The go command rejects a tag-only selection,
   which would leave the assembler and compiler in different modes.
2. **Entry and exit.** The [Linux entry stub](../src/runtime/rt0_linux_amd64.s)
   initializes TLS, `g0`, `m0`, the fixed stack and a 4 KiB guard reserve.
   [schedinit](../src/runtime/proc.go) sets the 4 KiB page size. The
   standalone `runtime.main` calls `main.main` and exits. This path skips
   `mallocinit`, `gcinit`, `gcenable`, the standard scheduler and GC workers.
   It consumes no argv or environment strings. Stack overflow exits 70
   directly from `morestack`. There is no stack growth or relocation.
3. **Storage and cleanup.** The [compiler](../src/cmd/compile/internal/base/flag.go)
   enables `-d=nogcstack,nogcregion=2,nogcstrict=2` for application code.
   Eligible byte buffers use stack storage, the 1 MiB static pool or
   [anonymous mappings](../src/runtime/nogcregion_linux_amd64.go).
   [sysAlloc and sysFree](../src/runtime/mem.go) bypass `memstats` and
   `gcController.mappedReady`. Release returns slots and mappings to their
   owners. The three four-entry mapping caches retain at most 784 KiB.
   Larger mappings go straight to `munmap`. Mapping failure is fatal.
4. **Control flow and pointers.** The compiler disables open-coded
   defers for this target. Both experiments disable the SSA write-barrier
   pass. The compiler keeps
   escape analysis and stack maps. A [compiler check](../src/cmd/compile/internal/walk/nogctarget.go)
   requires a static function or closure for each stack defer. The
   [defer runner](../src/runtime/panic.go) removes a record before calling
   it, so a second panic cannot invoke it twice. User defers can read a
   borrowed slice before the hidden release runs. Supported panics drain
   the records, print a fixed message and exit 2. There is no recovery.
5. **Link check.** After the normal reachability traversal reaches a fixed
   point, the [linker](../src/cmd/link/internal/ld/nogc.go) checks the
   entry point, linking mode, init tasks, reachable text and data references.
   Only compiler-generated Go application code and explicitly reviewed
   support routines are accepted. This includes the assembler helpers.
   The linker rejects collector and barrier state, unreviewed runtime code
   and indirect call relocations outside `runtime.nogcRunDefers`
   and the optional, checked `runtime.nogcRunWorker` callback. Diagnostics include the path from the root
   for rejected reachable symbols. Stripping the output cannot bypass this check.

The ordinary runtime still initializes its heap, starts GC services and
emits pointer write barriers. Disabling barriers in that runtime would
be unsafe. The standalone program has no concurrent collector, no movable
stack and no general Go heap. The allocator exposes only pointer-free
byte storage. The checks rely on the fork's own compiler, assembler and
runtime. They do not certify arbitrary object files.

## Evidence

A clean bootstrap using Go 1.26.12 built Go 1.27.5 on Linux/amd64.
The [audit script](../src/cmd/compile/internal/test/testdata/nogc/audit.sh)
passed in both modes.

- All 11 checksums matched at 0, 32, 33, 64, 65, 1,500, 2,048, 2,049,
  65,536, 65,537 and 131,073 bytes. The normal, `none` and `nogc` builds
  also produced the same default checksum.
- The standalone symbol table and disassembly had no `gcStart`,
  `gcBgMarkWorker`, `bgsweep`, `sweepone`, `writeBarrier`, `gcWriteBarrier`
  or Go heap allocator. The binary still carries pointer metadata such as
  `runtime.gcbits.*`, `gcdata`, `gcbss` and `gcmask.*`. These data describe
  layouts. There is no executable marking or sweeping routine to use them.
- Disassembly showed direct calls to `sysMmap` and `sysMunmap` and one
  indirect `CALL AX` in `nogcRunDefers`. A global pointer store retained
  `runtime.writeBarrier` in the normal control. The standalone version
  produced the same value without a barrier even with `-wb=true`.
- Under a 16 MiB address-space limit the [cleanup probe](../src/cmd/compile/internal/test/testdata/nogc/standalone/cleanup.go)
  ran 128 batches, with 513 simultaneous 1,500-byte slices and separate
  batches of 17 × 64 KiB, 9 × 65,537 bytes and 2 × 131,073 bytes. It
  checked zeroing, aliasing and cleanup order on return, panic, nested
  panic, invalid length and bounds failure. Induced mapping failure exited
  2 and stack exhaustion exited 70.
- The negative cases rejected `fmt`, `unsafe`, an escaping slice, dynamic
  initialization, a heap-backed integer slice, application assembly, an
  indirect function call, an indirect defer, a loop defer, `recover` and
  an unsupported goroutine.

### Process measurements

The [comparison script](../src/cmd/compile/internal/test/testdata/nogc/compare.py)
uses the same unmodified source and unstripped binaries for both builds.
One run at commit `b84513f6`, before the signal-stack and mapping
instrumentation work, gave the following results.

| Target | File bytes | RSS at println | Threads | Median launch to exit |
| --- | ---: | ---: | ---: | ---: |
| Normal | 1,900,730 | 1,860 KiB | 5 | 662.5 µs |
| `nogc` | 65,841 | 52 KiB | 1 | 126.6 µs |

Timing includes process creation, startup, one packet, output capture and
exit. It uses 101 runs per executable in alternating order after five
warmups. The script separately takes five RSS samples using Linux
`/proc/PID/smaps_rollup` while the final write is blocked on a full pipe.
It requires readable thread `wchan` files. RSS is a snapshot after the
packet returns. It excludes untouched pages of the reserved stack and
pool. File sizes vary with paths and build information. These measurements
cannot predict service throughput, peak memory or isolated GC cost.

## Mapping accounting and faults

Build the [cleanup probe](../src/cmd/compile/internal/test/testdata/nogc/standalone/cleanup.go)
with the optional `nogcstats` tag on the standalone target.

```sh
GOEXPERIMENT=nogc ./bin/go build -tags=nogcstats -o "$out/cleanup" "$dir/standalone/cleanup.go"
"$out/cleanup"
```

The single thread counts actual slot acquisitions and releases, successful
mappings, cache hits, returns and unmaps. Live capacity counts entire slots
and page-rounded loans. Cached bytes are separate. Reusing the same token
does not create another loan. After user defers and hidden releases,
the [debug finalizer](../src/runtime/nogcstats_on.go) checks the real
occupancy masks, drains all cached mappings and checks the balances.
An imbalance exits 71. Ordinary builds omit the counters and cache drain.

The audit checks the exact totals independently of the address-space limit.
All five normal and panic cases produced 33,792 slots and releases, 33,932
mappings and unmaps, 1,525 hits, 1,537 cache returns, peak live capacity
1,576,960 bytes and final live and cached capacities of zero. These totals
cover regional backing storage only. They exclude the stack, executable,
initial static pool reservation and resources held by the OS.

The [Linux signal entry](../src/runtime/nogcfault_linux_amd64.s) installs
a separate 64 KiB signal stack before the first Go call, unblocks the four
handled signals and exits 72 if installation fails. The fatal handler
attempts a single fixed diagnostic to standard error and calls `exit_group`
directly. It never resumes the failing instruction or unwinds Go frames.

| Signal | Exit status |
| --- | ---: |
| SIGILL | 132 |
| SIGBUS | 135 |
| SIGFPE | 136 |
| SIGSEGV | 139 |

[The nil pointer test](../src/cmd/compile/internal/test/testdata/nogc/standalone/fault.go)
checks the exact diagnostic, exit code and absence of a deferred print.
A signal is distinct from a compiler-generated bounds or divide panic.

## Returning a byte slice on Linux/amd64

The first ownership transfer uses destination passing. For example, the
[constructor test](../src/cmd/compile/internal/test/testdata/nogc/standalone/owner.go)
uses ordinary Go syntax.

```go
func crearBuffer(n int) []byte {
    b := make([]byte, n)
    b[0] = 7
    return b[:4]
}
```

The [compiler pass](../src/cmd/compile/internal/walk/nogcowner.go) keeps
eligible constructors out of the inliner and checks their direct uses in
the closed application package. Before escape analysis it moves `make` to
the call site and replaces the internal length argument with the full
destination slice. The expression for `n` runs once. Only a slice header
crosses the function boundary in each direction. The caller owns a local
three-word token from the start, including when the constructor panics.
[Region planning](../src/cmd/compile/internal/walk/nogcregion.go) registers
the caller's cleanup before any user defer that can see the returned view.

For a single backing, the length is one `int` parameter used once.
A direct `[]byte` result can also be wrapped in a struct with a single byte slice and any number
of scalar fields. For structs, other scalar parameters and literal values
may initialize those fields directly. Only the length parameter changes
in the private ABI. The [growth test](../src/cmd/compile/internal/test/testdata/nogc/standalone/packet_owner.go)
checks field values and a nonzero view offset across multiple growths.
The body may initialize individual elements with
constant indices and literal or scalar parameter values. It can return
the buffer or a constant-bound view. A direct `return make([]byte, n)`
also works. Functions used as values, additional aliases, nested
forwarding and surviving loop aliases
are outside this subset. The normal escape analysis follows the moved
allocation through every caller use. A global slice or interior pointer
fails the strict check. Each backing consumes one of four tokens per frame.
An empty slice owns no storage.

The audit compares stdout and stderr together with normal Go, including a
run with inlining disabled. It exercises four simultaneous results, offsets,
full-slice capacity limits, sizes from 0 to 131,073 bytes, side effects in
the length and panics in either frame. The observed balance was 12 slot
loans and returns, 9 mappings and unmaps and zero outstanding bytes.
The constructor disassembly contains no regional allocation, slice copy
or cleanup call. A [leaking constructor](../src/cmd/compile/internal/test/testdata/nogc/standalone/owner_escape.go)
and caller-side escapes must fail to compile.

## Bounded text and string maps on Linux/amd64

These operations use ordinary Go syntax with compiler and runtime support
in the standalone experiment. The [text fixture](../src/cmd/compile/internal/test/testdata/nogc/standalone/text.go)
combines all of them. The application cannot import the underlying
allocating implementations as general library functions.

- A private `make(map[string]int64)` uses [region storage](../src/runtime/nogccollections_linux_amd64.go).
  Each entry stores the key length and up to 64 bytes, including embedded
  zeroes. Lookups compare the complete key after hashing. Insertion over
  the limit panics. Longer lookups miss and longer deletes do nothing.
  Delete clears the copied key and recycles its index. Growth copies all
  live key records before releasing the old table. Deterministic hashing
  makes this unsuitable for adversarial input. Sharing and iteration
  remain unsupported.
- The [constructor pass](../src/cmd/compile/internal/walk/nogcowner.go)
  recognizes a final `return string(b)` or a constant-bound view of a
  freshly initialized local byte slice. No writable alias can survive.
  The caller supplies the backing and retains the cleanup token. The
  read-only view carries the same escape edges as the input. A direct
  struct literal can instead contain two to four independent byte slices
  and scalar fields. Each slice must use a distinct int parameter once,
  in parameter order, with no omitted or nil backing. Arguments after
  the first length must be plain names or literals. An escaping field
  disqualifies the transfer.
- The [text pass](../src/cmd/compile/internal/walk/nogctext.go) lowers
  direct `strconv.Itoa` and `strconv.FormatInt` calls to a signed formatter
  using up to 65 bytes of stack scratch. Bases 2 through 36 work,
  including the minimum int64. A private zero-value `bytes.Buffer` or
  `strings.Builder` gets 4,096 stack bytes and a two-byte cursor.
  The supported methods are Write, WriteString, WriteByte, Len, Reset
  and String. Writes past capacity panic. String snapshots the live
  prefix into separate storage so Reset and later writes cannot change it.
  The proof rejects aliases, pointer publication and unsupported methods.
- There are still four region sites per frame, shared by maps, slice
  backings and snapshots. An extra site that still needs a heap call
  fails the linker audit. The standalone tool version includes
  `nogctext=1` to distinguish cached packages.

The audit compared complete output with ordinary Go, with and without
application inlining. It checked the unstripped binaries with nm and
objdump, then ran the stripped executable and enforced an 80 KiB limit.
The release file was **53,372 bytes**. The instrumented runs both reported

```text
collections grows=0 deletes=100000 reused=100000 rehashes=7
nogcstats slots=17 releases=17 mmap=4 hits=2 returns=5 munmap=4 peak=393216 live=0 cached=0
```

Escaping constructor results, a published map or builder and Buffer.Bytes
were rejected. Oversized keys, buffer overflow and an illegal base all
exited with status 2 and a zero balance. These counters measure outstanding
region capacity after cleanup. They do not measure RSS.

## Reviewed standard library operations

The Linux/amd64 standalone application can use the following operations
from the standard library. The [bounded text operations](#bounded-text-and-string-maps-on-linuxamd64)
use specialized lowering. The other functions use standard library code.
These packages also contain
code that requires initialization, allocation or runtime services.
Admission is per object, even for calls that would be inlined away.

| Package | Reviewed operations | Example outside this subset |
| --- | --- | --- |
| `bytes` | `Equal`, `HasPrefix`, `HasSuffix`, `CutPrefix`, `CutSuffix`, bounded Buffer | Buffer growth, error globals |
| `strings` | `HasPrefix`, `HasSuffix`, `CutPrefix`, `CutSuffix`, bounded Builder | `Clone` and Grow |
| `encoding/binary` | `BigEndian` and `LittleEndian` with `Uint16/32/64` and `PutUint16/32/64` | Reflection, interfaces and appending writes |
| `net/http` | `StatusText` and constants | `ListenAndServe`, clients and transports |
| `math` | `Abs`, `Float64bits`, `Float64frombits`, `Signbit`, `IsInf`, `IsNaN` | Functions using CPU dispatch state |
| `unicode/utf8` | `RuneStart`, `RuneLen`, `ValidRune`, `DecodeRune`, `DecodeLastRune`, both string decoders and `EncodeRune` | `AppendRune` |
| `strconv` | `FormatBool`, direct `Itoa` and `FormatInt` | `FormatUint` and parsing error paths |

Constants from these packages are also accepted. Prefix and suffix cuts
return views of the input. They confer no extra lifetime on its storage.

1. The [importer](../src/cmd/compile/internal/noder/import.go) admits
   these seven paths, the nogcio wrappers and application dependencies
   with a dotted domain followed by a slash. Each application dependency
   must pass the same strict checks as main. The
   [object check](../src/cmd/compile/internal/noder/nogc.go) uses resolved
   types before inlining, so aliases and dot imports cannot bypass the
   [shared list](../src/cmd/internal/objabi/nogc.go). Blank imports fail.
2. These operations need no dynamic initialization or mutable state.
   The [init task builder](../src/cmd/compile/internal/pkginit/init.go)
   omits only application edges to the reviewed standard packages. Their
   full init graphs are not run. This deliberately limits the standalone
   language subset. User initialization tasks remain visible and are
   rejected by the linker. Ordinary builds keep the full init graph.
3. The linker checks the remaining text, indirect calls and named writable
   package data. The only approved standard variables are the two
   zero-sized byte-order markers and the static UTF-8 decoder tables
   `first` and `acceptRanges` of 256 and 32 bytes respectively.
   The audit builds a nested application dependency and rejects
   transitively imported fmt, unsafe, strings.NewReplacer and dynamic
   initialization. Reachable application assembly remains forbidden.
   Read-only compiler metadata can be
   deduplicated across packages. The call graph and generated code must
   be re-audited when updating the Go sources.

The [packet example](../src/cmd/compile/internal/test/testdata/nogc/stdpacket/main.go)
checks a frame prefix, reads a code point and a signed reading in big-endian
order, and encodes a little-endian reply. It formats three JSON booleans
using `strconv.FormatBool`. The built-in `print` writes the prepared pieces
to standard error. There is no general file or console API in this subset.

```sh
dir=src/cmd/compile/internal/test/testdata/nogc
CGO_ENABLED=0 GOEXPERIMENT=nogc ./bin/go build -trimpath -ldflags="-s -w -buildid=" -o /tmp/stdpacket "$dir/stdpacket/main.go"
/tmp/stdpacket
sh "$dir/audit.sh" --require-no-gc
```

```json
{"accepted":true,"overLimit":false,"truncated":false}
```

On Linux/amd64 the stripped standalone executable measured 20,604 bytes
and the ordinary build with identical flags measured 1,228,924 bytes.
These are file sizes for this example. The audit compares both outputs,
checks unstripped builds with `nm` and `objdump`, requires actual calls
to the original six packages with application inlining disabled, and exercises the
[reviewed functions](../src/cmd/compile/internal/test/testdata/nogc/standalone/leaves.go).
It also checks the [local collection example](nogc.md#local-collections-on-standalone-linuxamd64)
for surviving heap, collector, barrier and ordinary map or growth helpers.

## Blocking I/O on Linux/amd64

The standalone [nogcio package](../src/nogcio/io_linux_amd64.go) exposes
nine operations. Read and Write take an existing descriptor and a byte
slice. Socket, Bind, Port, Listen, Accept, Send and Close support an IPv4
TCP listener on loopback. Bind with port zero requests a kernel-selected
port. Calls return a descriptor, byte count, port or zero on success and a
negative Linux errno on failure. Read, Write, Send and Accept retry EINTR.
Writes can be short. Send suppresses SIGPIPE on disconnected sockets.
Close never retries. Blocking calls stall the entire thread.

The linker allows the raw syscall primitive only as a direct call from a
reviewed, non-inlined wrapper. There is no user-selectable syscall number.
Application imports of os, net, syscall and unsafe remain rejected.

The [echo program](../src/cmd/compile/internal/test/testdata/nogc/echo/main.go)
accepts one client, reads into a regional Packet payload and returns the
stream until EOF. It writes the chosen port and final byte count in binary
to stdout. The [driver](../src/cmd/compile/internal/test/testdata/nogc/echo/check.py)
uses real TCP, sends binary inputs of 0, 1 and 262,177 bytes, half-closes
the connection and checks every echoed byte. Each instrumented run used
one 131,072-byte mapping for a 65,537-byte buffer, returned it to the cache
and unmapped it at exit with zero live and cached bytes.

```sh
dir=src/cmd/compile/internal/test/testdata/nogc
GOEXPERIMENT=nogc CGO_ENABLED=0 ./bin/go build -tags=nogcstats -o /tmp/echo-server "$dir/echo/main.go"
timeout 20 python3 "$dir/echo/check.py" /tmp/echo-server stats
```

## Nonblocking TCP and the HTTP probe

The [epoll wrappers](../src/nogcio/poll_linux_amd64.go) add nonblocking
IPv4 TCP listeners and accepted sockets, a close-on-exec epoll descriptor,
level-triggered read and write interest, and a monotonic millisecond clock.
Use SocketNonblock and AcceptNonblock together. The latter sets flags on
the new connection only. Read and Send may return Again or a short count.
PollWait reports one event and a 64-bit application tag, zero on timeout
and a negative errno on failure. Interrupted lets the caller recompute its
deadline. The kernel copies the tag without retaining a Go address.

The [HTTP probe](../src/cmd/compile/internal/test/testdata/nogc/pollhttp/main.go)
runs one event loop on 127.0.0.1. Start it with the following commands
and use the printed URL. The default process serves until interrupted.

```sh
dir=src/cmd/compile/internal/test/testdata/nogc
GOEXPERIMENT=nogc CGO_ENABLED=0 ./bin/go build -trimpath -ldflags="-s -w -buildid=" -o /tmp/pollhttp "$dir/pollhttp/main.go"
/tmp/pollhttp
```

The example accepts a deliberately small HTTP/1.1 subset. GET on / and
/health returns 200. It requires a Host field, rejects body framing, and
closes after one request. It has no TLS, keep-alive or general header
parser. The application uses net/http constants and StatusText. The
parser, event loop and writes belong to this example. The full net/http
archive builds, but linking the standard ListenAndServe or DefaultClient
remains unsupported. The audit checks both the archive and the executable
and requires a real call to net/http.StatusText in the disassembly.

One 128 KiB mapping supplies 16 disjoint 8 KiB blocks. Each slot tracks
its generation, input length and write offset. A stale event cannot index
a later owner's data. The event loop takes at most one socket operation
per dispatch and removes the listener while full. Accepting resumes when
a slot opens. The request and response each have an absolute 30 second
deadline. No blocking I/O is performed on the network descriptors.

The [loopback test](../src/cmd/compile/internal/test/testdata/nogc/pollhttp/check.py)
uses two finite modes selected with the linker's -X option. Audit mode
processes 40 connections. It fills all 16 slots and checks that another
client receives a reply while an 8 MiB test response remains unread.
The extra /large route is available only in that mode. Expiry mode shortens
the deadline to one second and verifies that the seventeenth client can
make progress after 16 incomplete requests expire. Both instrumented
modes finish with one mmap, one munmap and zero live or cached bytes.
The default service holds the mapping while running.

### Remaining dependencies

* `sync` needs rules for contended locks, semaphore waits, scheduler
  interaction and ownership of shared values.
* `io` needs reviewed concrete read and write paths. General interfaces
  introduce indirect calls, and error values may require initialization.
* `time` needs a clock backend and a policy for initialized data. Timers
  and sleeps additionally depend on scheduling and wakeups.

## Bounded channel ownership on Linux/amd64

The [pipeline](../src/cmd/compile/internal/test/testdata/nogc/pipeline/main.go)
has one producer in main and one to four goroutines running the same
named consumer on one OS thread. The queue holds 1 to 64 messages.
This cooperative scheduler cannot run two cores in parallel or preempt
a compute loop. Blocking calls in nogcio stall every goroutine.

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

The [compiler pass](../src/cmd/compile/internal/walk/nogcpipe.go) runs
before inlining and escape analysis. It checks the queue declaration,
the compiler-generated go wrapper, the integer range loop and the final
close as a group. Each iteration creates a fresh byte slice and ends
with its only send. The consumer ranges directly over the channel.
Length, capacity and byte indexing are permitted. Slice aliases, interior
pointers, captures, receiver escapes and uses after transfer fail compilation.
Arbitrary goroutines, select, unbuffered channels, distinct consumer functions,
struct messages and forwarding are outside the subset.

The [worker group](../src/cmd/compile/internal/test/testdata/nogc/workers/main.go)
replaces the single launch with a constant integer range. The launch must
be the only statement in the loop. The compiler rejects variable bounds,
iteration variables, captures and counts outside 1 to 4.

```go
const workers = 4
for range workers {
    go consume(q)
}
```

The [runtime](../src/runtime/nogcpipe_linux_amd64.go) uses the existing
static region classes and mapping cache. A send moves the header and
three-word token into the FIFO, clears both sender fields and schedules
consumers when the queue fills. No payload bytes are copied. Each receive
takes the head entry and clears that slot. At the end of each iteration,
the worker releases its token. A single worker drains an entire batch.
Groups yield after each message and resume in round-robin order across
batch boundaries. In this subset close drains the final batch and joins
all workers. Ordinary Go close does not provide a join. Programs requiring
different interleavings or general synchronization must not rely on this
extension.

The [amd64 switch](../src/runtime/nogcpipe_linux_amd64.s) saves SP and BP
at a call boundary and restores the active g in TLS, R14 and m.curg. Each
worker has a fixed 256 KiB stack with a 4 KiB guard reserve. The first
stack is static. Each additional stack uses a separate uncached mapping.
Stack defers unwind independently. A worker panic transfers control back
to the producer. On panic the producer resumes each parked worker for
cancellation and unwinding on its own stack. The producer's final defer
releases the extra stacks and any unsent, queued or in-flight tokens.
The worker entry has one indirect call to the compiler-checked function.
The audit disassembles both builds and permits just that call and the
existing defer callback.

```sh
dir=src/cmd/compile/internal/test/testdata/nogc
GOEXPERIMENT=nogc CGO_ENABLED=0 ./bin/go build -tags=nogcstats -o /tmp/pipeline "$dir/pipeline/main.go"
/tmp/pipeline
sh "$dir/audit.sh" --require-no-gc
```

The mixed-size trace covers 1,500, 4,096 and 65,537 byte messages.
It checks sequence numbers, payload sentinels, zeroing and the final
digest. The instrumented run at capacity eight produced

```text
100000 1176745484902952359
pipeline sent=100000 received=100000 runs=12501 high=8
nogcstats slots=99899 releases=99899 mmap=1 hits=100 returns=101 munmap=1 peak=208896 live=0 cached=0
```

The 101 mapping loans reused one mapping. The peak covers borrowed
regional capacity only. The audit checks the same digest at capacities
one and 64, empty and partial final batches, both panic directions and
rejected ownership violations. A [second probe](../src/cmd/compile/internal/test/testdata/nogc/standalone/pipe_edges.go)
alternates empty messages with 131,073-byte buffers. All 150 uncached
mappings were unmapped. Its stack exhaustion case exits 70 without
unwinding. No standard channel, Go heap, GC worker or barrier code is
allowed in the linked probe. Type metadata remains.

The group audit checks per-worker sequences and sums for two, three and
four workers with a queue of seven. A private scratch mapping in each
worker stays live across yields. With four workers, each handled 25,000
messages. The reported peak includes the three extra stacks and excludes
the static stack. The audit also checks empty and partial batches, panic
in the producer and panic in one worker while the other workers are parked.
All these paths finished with zero live and cached bytes.

```text
pipeline sent=100000 received=100000 runs=100004 high=7
nogcstats slots=99899 releases=99899 mmap=8 hits=100 returns=104 munmap=8 peak=1454080 live=0 cached=0
```

## Cooperative network I/O on Linux/amd64

The [worker echo example](../src/cmd/compile/internal/test/testdata/nogc/workerecho/main.go)
uses the same bounded stacks as the channel example. It runs one handler
per accepted TCP connection. The [dispatcher](../src/runtime/nogcnet_linux_amd64.go)
uses level-triggered epoll on one OS thread. No payload is copied by the
scheduler. A handler can suspend in a nested function with its buffer and
defer records still on its own stack.

```sh
dir=src/cmd/compile/internal/test/testdata/nogc
GOEXPERIMENT=nogc CGO_ENABLED=0 ./bin/go build -trimpath -ldflags="-s -w -buildid=" -o /tmp/workerecho "$dir/workerecho/main.go"
/tmp/workerecho
```

The example prints a loopback port to standard error. The release build
measured 45,180 bytes. A direct call to
`nogcio.Serve(listener, workers, limit, timeoutMS, handler)` borrows a
nonblocking listener. The caller closes it. Supply one to four workers,
a connection count or zero to serve indefinitely, and a positive timeout
in milliseconds. The compiler requires a named local function of type
`func()`. The handler gets access to its own client through
`nogcio.Receive` and `nogcio.Reply`. The latter may write fewer bytes than
requested. Both return negative errno on failure and `nogcio.TimedOut`
when the absolute deadline from acceptance expires.

The dispatcher closes the accepted descriptor after the handler returns.
An EAGAIN parks only the current stack. Generation tags distinguish
recycled slots. Full occupancy suspends acceptance. On panic, parked
handlers unwind on their own stacks before the dispatcher releases the
stacks and descriptors. The listener remains usable after a finite run.
A channel group and Serve cannot share the dispatcher concurrently.
A blocking syscall or a handler that keeps computing without yielding
can still stall every worker. Deadlines do not preempt application code.

The [socket test](../src/cmd/compile/internal/test/testdata/nogc/workerecho/check.py)
holds an 8 MiB response unread while three other clients complete their
echoes. It also checks listener reuse, four timed-out clients followed by
a successful fifth request and cancellation during a handler panic. Each
case used three additional stacks and four buffer mappings. All seven
mappings were released. The peak of 1,310,720 bytes excludes static
storage. The audit checks the non-inlined and optimized executables for
heap and collector code and counts the indirect calls in the defer runner,
worker trampoline and checked handler.

## Limits and next checks

The standalone target excludes other imports, dynamic initialization, cgo, general goroutines,
arbitrary assembly, instrumentation and unaudited indirect calls. Even
valid import-free Go can need an unreviewed helper and fail to link.
Fatal hardware faults, allocation failure and stack overflow exit without
unwinding or a debug balance report. Standard panic values and stack traces are unavailable.

A clean final balance cannot prove the absence of a premature release.
Keep the alias and zeroing tests when introducing caller-owned storage.

## Windows console probe

Windows/amd64 supports a narrow console target for an import-free
[Hello World](../src/cmd/compile/internal/test/testdata/nogc/hello/main.go).
Build the fork with an ordinary host compiler. From the root on Linux,
run the following commands.

```sh
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 GOEXPERIMENT=nogc ./bin/go build \
  -trimpath -ldflags="-s -w -buildid=" -o hello.exe \
  src/cmd/compile/internal/test/testdata/nogc/hello/main.go
sh src/cmd/compile/internal/test/testdata/nogc/windows.sh
```

From PowerShell in the output directory run `.\hello.exe`. Go's built-in
`println` sends `Hello, World!` and a newline to standard error.

The [Windows entry stub](../src/runtime/rt0_windows_amd64.s) keeps the
OS thread stack, reserves 16 KiB in a 64 KiB window, establishes TLS
and calls the standalone Go entry. The linker checks the Win64 calls
against the import load and the exact assembly helper. The console uses
only `TlsAlloc`, `GetStdHandle`, `WriteFile` and `ExitProcess` from
`kernel32.dll`. Windows uses the compiler's stack path. The Linux pool
overflow backend, caller-owned constructor pass, mapping statistics and
signal handler are unavailable. Dynamic unbounded byte slices fail strict
compilation.

The [cross-build check](../src/cmd/compile/internal/test/testdata/nogc/windows.sh)
uses GNU binutils to check the PE32+ console header, imports, and identical
`.text` contents in the symbol-bearing and stripped links. It checks the
symbol table and disassembly for collector and heap paths. The verified
release was 12,800 bytes. Wine was unavailable on the Linux build host,
so native Windows console behavior remains unverified.

## Third-party load audit

The [results and RSS plot](nogc.md#http-request-storage-and-third-party-workloads)
cover two different servers. The strict target runs an application
that imports [tidwall/match v1.2.0](https://github.com/tidwall/match/tree/afc69bce52e08c02e78156a7697bd808fc868ec5).
The HTTP target runs the upstream [hashicorp/http-echo command](https://github.com/hashicorp/http-echo/tree/767bbd9c3d1905acb04891d5c5e208de17b34a71)
unchanged. Strict compilation of http-echo still fails on the fmt
import in version/version.go. All HTTP measurements of the fork use
the process-lifetime heap and the regular Go scheduler.

### Earlier measurements

Linux/amd64, AMD EPYC 9V45, GOMAXPROCS=8, CGO_ENABLED=0. The ordinary
HTTP control used a separate toolchain built from the unmodified
[go1.27.5 tag](https://github.com/golang/go/commit/f5502b774a978526436e7e00b1ddcdd37467d183).
The three processheap builds used the
[original branch](https://github.com/neevets/go-nogc/commit/73f868b4eafc3f6765e7d7619541e818aef62c31),
[local recycling](https://github.com/neevets/go-nogc/commit/3f1c42f590298d9d0b861f58528d39f51b9ce47b)
and the [request arena](https://github.com/neevets/go-nogc/commit/8fc36fd48146c1d56f6c05cfe177bd0ab65291ec).

| Target | Operations per run | Exact replies per run | Ops/s | p50 µs | p99 µs | p99.9 µs | Start RSS KiB | End RSS KiB | GC cycles |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Stock HTTP | 100,000 | 100,000 | 135,267 | 94.220 | 498.287 | 1,381.651 | 6,384 | 13,524 | 84 |
| Original processheap | 100,000 | 100,000 | 158,477 | 86.129 | 307.208 | 897.423 | 7,016 | 254,456 | 0 |
| Local recycling | 100,000 | 100,000 | 152,925 | 85.056 | 312.831 | 695.893 | 6,492 | 253,948 | 0 |
| Request arena | 100,000 | 100,000 | 167,288 | 80.340 | 293.648 | 788.265 | 6,172 | 209,768 | 0 |
| Strict routefilter | 100,000 | 100,000 | 123,330 | 28.162 | 93.690 | 251.210 | 220 | 236 | 0 |
| Request arena, extended | 1,000,000 | 1,000,000 | 165,966 | 80.961 | 309.221 | 734.991 | 6,120 | 2,025,904 | 0 |

All 100,000-operation rows use the median of three fresh processes
per column. The extended row is a single uninterrupted process.
The [CSV](nogc-load.csv) includes each trial, all eleven RSS samples
per server and separate diagnostics. No statistical confidence interval
is implied. Throughput on stock Go varied from 130,697 to 164,983
requests/s. The load generator and reference shared the same host.

The [driver](../misc/nogc/load/main.go) opens all connections first.
Each client writes one request, reads the entire reply and then sends
the next request. The clock includes loopback I/O and client parsing.
Nearest-rank percentiles start just before writing and end after reading
the reply. Throughput includes client bookkeeping but excludes startup,
shutdown and reading /proc/PID/smaps_rollup at ten equal batch boundaries.
These are samples of server RSS, not a continuous peak measurement.

- **HTTP** used 16 persistent connections, half GET / and half GET /health.
  The handlers set app headers and the root handler still formats its
  access log. Stdout goes to the null device. A separate stock server
  answers the same two requests before, during and after the run. The
  driver samples both paths every 5 ms, counts exact byte strings for
  each path and requires every measured reply to be in the corresponding
  reference set. This checks status, header order, Date, CRLF, length and
  payload without normalization. It checks equality against a set of
  stock responses, with no one-to-one pairing of timestamps. Upstream
  http-echo exits with status 2 after its normal SIGTERM shutdown.
- **Routefilter** used four persistent TCP clients and four cooperative
  workers. The [server](../misc/nogc/routefilter/main.go) applies
  MatchLimit to two wildcard patterns. Six inputs cover priorities,
  archive paths, misses, Unicode and a long topic. The expected two-byte
  replies are fixed independently in the driver. This measures a full
  TCP exchange rather than the isolated cost of a match.
- **Collection** used GODEBUG=gctrace=1 with GOGC=100 and GOMEMLIMIT=off
  in each server. A diagnostic processheap build also reported zero
  NumGC. The unstripped processheap executable retained mallocgc and
  initProcessHeap. There were no collector start, mark worker, sweep
  or gcWriteBarrier entry points in the checked set. The standalone
  executable has no collector to trace. Both nm and objdump of its
  unstripped build passed the forbidden symbol checks. Its text included
  github.com/tidwall/match.match and runtime.nogcByteString.

### Independent rebuild of the earlier targets

A bootstrap from a fresh source archive reproduced the release
executables byte for byte. The original local module archive used
for the timing runs lacked a workflow file. The pinned go.sum uses
the complete upstream tag, including that file. After verifying the
complete module, the strict executable's text and disassembly were
identical to the timed code. A fresh run using the complete module
returned 100,000 correct replies and ended at 236 KiB RSS.
A separate replay of the commands below also matched all one million
HTTP responses with zero collection traces and ended at 2,026,540 KiB
RSS. These verification runs are excluded from the three-run medians.

### Earlier balances and limits

| Separate diagnostic workload | Measured result |
| --- | --- |
| 100,000 strict topics | 100,008 slot acquisitions and releases, 3 mappings and unmaps, 1,312,768 peak bytes on loan, live=0 cached=0 |
| 100,000 HTTP responses | 100,000 private snapshots, 0 byte loans, 0 spills, 2,300,497 cumulative heap allocations, 193,429,368 bytes HeapAlloc, NumGC=0 |
| 10,000 synthetic HTTP requests | 10,000 snapshots, 20,000 byte loans, 10,000 oversized spills, retained data intact, NumGC=0 |

The [runtime arena](../src/runtime/requestarena_linux_amd64.go) opens
on the serving goroutine before ServeHTTP and closes after finishRequest.
A connection defer covers panic, Goexit and hijack. The runtime refuses
to release a region that still has live tokens. Each negative size in
the third token word denotes an arena view. Each site releases its view
after user defers. The backing allocation returns to the ordinary
region pool or mapping cache once, at request end. The
[private header copy](../src/net/http/requestarena_linux_amd64.go)
uses typed storage. The sorter drops aliases before pooling and the
response detaches the copy before the pool can reissue it.

The [ownership check](../src/cmd/compile/internal/test/testdata/nogc/requestarena/main.go)
verifies copies after mutation, zeroing, oversize allocations, concurrent
handlers and requests, headers, slices and strings retained globally or
through a channel. It also checks user defers on three exceptional exits
after the accounting checkpoint. The compiler does not attempt to reclaim
arbitrary maps, interface values or references passed to unknown code.

**The RSS plateau check failed.** The extra million-request process
rose from 209,656 KiB at 100,000 to 1,017,320 KiB at 500,000 and
2,025,904 KiB at 1,000,000. The last 100,000 alone added 201,628 KiB.
The gain comes from reusing private header copies. There is no evidence
of 90% general recycling. A separate profiling build added an allocation
profile at shutdown through a temporary source overlay. It used a
16 KiB sampling rate and was excluded from the timing tables. Flat
allocation estimates included 24.00% in net/textproto.readMIMEHeader,
20.27% in MIMEHeader.Set, 16.49% in net/http.readRequestLimit and
16.00% in conn.readRequest. A handler can retain the parsed request or
the map returned by Header. Reusing these objects on return without
proving their lifetime would invalidate ordinary Go programs.

### HTTP/1 request ownership

The [compiler pass](../src/cmd/compile/internal/escape/httpownership.go)
runs after escape analysis on Linux/amd64 processheap builds. A heap
leak of the request pointer rules out reuse. A clean escape summary alone
cannot prove that a slice loaded from a map dies with its owner. The
pass checks uses of both arguments, including nonescaping closures, and
follows direct calls and known sets of functions from the reassignment
oracle. All destinations must be proven. Cycles, missing bodies, unknown
interface calls on either root, goroutine launches, publication to a
channel or cache, field addresses and exposed header slices fail closed.

The recognized entry is a concrete HandlerFunc. The proof permits
scalar fields, independent string values, string fields of URL, UserAgent,
Header.Get, synchronous writes and a narrow logging adapter with one
writer and integer counters. Header.Set on the writer and fmt printing
to it have explicit rules. A new arbitrary middleware type needs its own
proof. A retained string keeps its original backing store. Neither string
bytes nor application objects are invalidated at handler return.

The runtime checks the actual function entry and its compiler flag.
The object writer separates certified and uncertified copies of inlined
closures even when their machine code is identical. Their captured
handlers may differ. The processheap tool version includes
`httpownership=4` for cache separation on this release branch. The
ordinary release tool ID is unchanged.

The [HTTP/1 server](../src/net/http/requestslots_linux_amd64.go) uses
one typed slot per eligible connection. It contains Request, URL,
response, two maps, eight initial input values and eight output Set
values. The ordinary parsers still enforce header limits and validation.
Only the verified response map can draw Set values from the serving
goroutine. An unrelated map, repeated input values beyond the first and
excess output writes use ordinary storage. Each Set gets a fresh slice
with capacity one, even for the same key. Pointer-bearing storage stays
separate from the raw byte arena.

A ServeMux needs the parsed URL to dispatch. The server parses into a
valid heap slot, resolves the handler once and checks that exact target.
For an unproven target the server drops its ownership before invoking
user code. The heap slot can then live indefinitely. This speculative
allocation may cost more than the original path for a mux with many
unproven requests. The fallback is deliberate.

The server accepts bodyless GET and HEAD requests as well as
[bounded POST](#bounded-post-and-json-decoding) for reuse. All three
require at most eight input keys. On plain TCP with default context
and connection hooks, the
server may postpone creating a cancellation context and starting the
disconnect reader. A proven handler cannot observe either. Other
handlers get both before dispatch. The private Set binding is restored
by defer. Only normal keep-alive completion after flush, pending read
completion and clearing curReq authorizes a reset. Panic, Goexit,
hijack and excess response keys cannot authorize reuse. HTTP/2 keeps its
existing path.

### Reusing HTTP input strings and logging arguments

The [second proof](../src/cmd/compile/internal/escape/httplog.go)
checks each use of the string fields separately from ownership of the
request and maps. All resolved callees must qualify. A string field or
accessor result can be consumed directly by a supported print or by
[these additional uses](#dynamic-routes-and-json). Storing
it in a global, passing it to unknown code, taking an untracked local
alias or using a format outside the subset prevents input reuse. Some
inlined accessors also lose this proof. The object writer distinguishes
the three closure classes even when their machine instructions match.

The first request uses ordinary immutable strings. After a successful
proof, the next parse can copy the line, uncommon header names and values
into a private 1 KiB buffer. The parser still validates input and reuses
interned names. Overflow uses independent strings. The parser advances a
slice passed by value. Passing its address across the package boundary
in an earlier prototype cost one 24-byte allocation per request.

Routing can switch to a different handler on the very next request.
If its string proof fails, the server detaches the entire input buffer
before calling the handler. Published strings keep their bytes. The
typed slot remains eligible for reuse only if the original object proof
holds. Unproven objects still lose the whole slot. This means that
alternating between proven and retaining handlers can allocate new
buffers. No string refers directly to the network reader's mutable buffer.

For certified handlers the compiler recognizes direct Fprintf calls
with constant formats, exact scalar types and up to 16 compiler-created
variadic operands. Supported conversions are %s and %v for strings,
%d and %v for int and %v for time.Duration. Flags, width, indexing,
escaped percent signs, custom formatters and explicit argument slices
use ordinary fmt. Primitive Fprintln operands can use stack boxes with
the original printer. The logging adapter can move to the stack only
after checking its methods and verifying that a downstream adapter
cannot retain it.

The [private formatter](../src/net/http/requestlog_linux_amd64.go)
writes a complete line once. Only a concrete `*os.File` can borrow the
512-byte output buffer. Other writers get independent output. One
immediately consumed Time.Format can use 64 bytes of timestamp storage
per request. Extra timestamps use Time.Format and larger output grows
normally. The lazy buffers live outside the fields reset at completion.
The server clears both maps and zeros the transient fields once. It
preserves the map handles and skips a redundant response initialization.

### CPU and reset measurements

In a separate million-request CPU profile before the reset change,
requestSlots.finish accounted for 0.45% of cumulative samples, including
map clearing. Syscall6 and futex accounted for 29.49% and 19.55% flat.
This does not establish a cause for the earlier 7.92% throughput loss.

A single-CPU microbenchmark populated one incoming and two outgoing map
entries before each reset. Seven 250 ms samples gave medians of 50.32 ns
for the whole-slot assignment and 47.88 ns for the grouped fields.
Both paths measured zero allocations. The old reset was supplied by a
temporary test overlay. The new benchmark can be repeated from GOROOT.

```sh
CGO_ENABLED=0 GOEXPERIMENT=processheap bin/go test -tags=httpownershiptest \
    -run='^$' -bench='^BenchmarkHTTPPrivateReset$' -cpu=1 -count=7 -benchtime=250ms net/http
```

### Ownership regression checks

Run `sh src/cmd/compile/internal/test/testdata/nogc/httpownership.sh`
from GOROOT. The [original nine tests](../src/net/http/requestslots_linux_amd64_test.go)
cover retained maps, slices, URL pointers and field addresses, an external
cache, a channel, an unknown interface, an asynchronous reader, an
escaped writer map, and 128 further requests on the same connection.
They also cover pipelined disconnect cancellation, repeated and excess
Set calls, unrelated maps, panic cleanup and closures with different
captured handlers. Reuse and fallback counters ensure that disabling the
optimization cannot silently pass these tests. The string tests switch
from a proven route to a global store, then check the saved URL, host,
method, protocol, request URI and header strings over 128 changing
requests. They exercise oversized and duplicate headers, unsupported
formats, a writer retaining its input, and file log equality with fmt
including a 700-byte path and two timestamps.

The script runs each case five times in processheap and five times under
the race detector. The latter uses ordinary Go with the same compiler
proof and typed slot code enabled by the httpownershiptest tag and
`-gcflags='net/http=-d=httpownership=1'`. The race runtime needs cgo.
The processheap linker requires an internal link without cgo. This leaves
the processheap allocator itself outside race instrumentation.

### Earlier million-request comparison with private storage

Linux/amd64, AMD EPYC 9V45, GOMAXPROCS=8, CGO_ENABLED=0. The fork was
bootstrapped from a source archive with an empty build cache. A separate
fresh-cache build of stock http-echo was byte-identical to the earlier
control. All timed binaries used the same unchanged http-echo revision.
The earlier arena executable was replayed on the same host. The private
build includes the [compiler proof](https://github.com/neevets/go-nogc/commit/e72bce092685515ec5b947b530b40e8b7998f90c)
and [HTTP storage](https://github.com/neevets/go-nogc/commit/df4e05e3ec3cf9433120ac7dc2892b3619ec4239).

Each million-request trial used one uninterrupted server process with
16 persistent connections. The [driver](../misc/nogc/load/main.go)
compared every raw reply with the per-path set sampled from a separate
Go 1.27.5 process, including Date and header order. Each measured server
received one million requests. No normalization or handler changes were
used. Three independent runs per build rotated the execution order.
The [CSV](nogc-load.csv) keeps all trials and eleven RSS samples per
process. The earlier private run remains in the CSV as processheap-owned, extra.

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

Medians are per column across three separate runs of the indicated
length. Each long median includes the first run. Against the earlier
arena replay the new long median lost 7.92% throughput and p99.9 rose
46.53%. That percentile varied widely across trials. Against stock,
the throughput difference was only +1.65%, inside the observed run-to-run
spread. These measurements do not establish a general speed advantage.

**RSS did not stabilize.** Final RSS dropped 91.95% from the historical
2,025,904 KiB to 163,160 KiB. In that private process, RSS rose from
22,908 KiB at 100,000 requests to 85,216 KiB at halfway. The last
100,000 added 15,536 KiB. Growth after the first checkpoint averaged
159.6 resident bytes per additional request. The stock process ended
at 13,916 KiB after 859 collection traces. The private server still
requires a bounded lifetime.

A separate processheapstats run completed a million exact responses.
It reported one million private completions and snapshots, 999,984
reuses after 16 initial slots, zero dispatch fallbacks, zero raw byte
loans, zero spills, 9,001,937 cumulative Mallocs, 152,694,864 bytes
HeapAlloc and NumGC=0. At 100,000 requests it recorded 901,613 Mallocs
versus 2,300,497 in the earlier instrumented run, a reduction of
60.81%. Counters include startup. The RSS change does not measure
the fraction of objects recycled.

A separate 100,000-request profile used the same shutdown overlay and
16 KiB sampling interval as before. Estimated flat shares of allocated
bytes were 42.46% in the deferred access log, 19.62% in readMIMEHeaderInto,
12.25% in Reader.ReadLine and 10.90% in the outer logging handler.
Storage for independent strings and escaped formatting arguments still
accumulates. The profile and counter builds are excluded from timings.

### Million-request comparison with string and log reuse

The [updated implementation](https://github.com/neevets/go-nogc/commit/e0cd1cdf708a49a49c634758ce3d399bfc479931)
was built from a clean bootstrap on Linux/amd64, AMD EPYC 9V45, with
GOMAXPROCS=8 and CGO_ENABLED=0. All four executables used the same
unmodified http-echo revision above. The previous private-request build
was [87b14f4d](https://github.com/neevets/go-nogc/commit/87b14f4d3055dad8283354e9c73e15c444fda859).
The first three controls were replayed from the earlier builds.

Each row reports per-column medians across four runs of 1,000,000
requests. For four observations this averages the middle two. Each
server ran uninterrupted on 16 persistent connections, half to / and
half to /health. Every one of the 16 million measured replies matched
the raw reference set for its path, including Date and header order.
The [CSV](nogc-load.csv) records each trial as text1 through text4.
The [plot](nogc-rss.svg) uses text1 from each displayed build, so each
line represents one process. Times are end-to-end loopback latencies.

| Build | Requests/s | p50 µs | p99 µs | p99.9 µs | Start KiB | Halfway KiB | Final KiB | GC traces |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Go 1.27.5 | 153,804.0 | 83.2280 | 434.8480 | 2,075.7035 | 6,418 | 13,552 | 13,728 | 862.5 |
| Earlier request arena | 161,738.0 | 80.6575 | 326.5690 | 1,660.9255 | 6,216 | 1,017,388 | 2,026,594 | 0.0 |
| Private requests | 156,693.0 | 89.1280 | 297.7760 | 1,621.9175 | 6,200 | 85,310 | 163,316 | 0.0 |
| Private strings and logging | 158,051.0 | 88.8920 | 289.0575 | 1,261.2955 | 6,302 | 7,388 | 7,438 | 0.0 |

Final median RSS fell 95.45% against the private-request replay.
The four changes over the final 500,000 requests were
+24, +68, +32, +48 KiB. Median throughput changed by
+0.87% against private requests, -2.28% against the earlier
arena and +2.76% against stock. Trial order was balanced, but the
client, server and reference shared one host. The timings do not prove
a general speedup.

An additional release process served 3,000,000 exact replies without
a restart or collection trace. RSS measured 7,412 KiB after 300,000,
7,420 KiB after 1,500,000 and 7,444 KiB at completion. The previous
roughly 160 resident bytes per request did not persist on this workload.
RSS measurements still show small changes. Sampling at batch boundaries
cannot establish a hard bound or exclude peaks.

A separate processheapstats build served 1,000,000 matching replies.
It reported 999,984 typed reuses and 999,984 input-buffer uses after 16
cold requests, zero dispatch fallbacks, 1,000,000 snapshots and zero
loans from the general byte arena. NumGC was zero. Cumulative Mallocs
were 1,991, down from 9,001,937 in the earlier diagnostic.
HeapAlloc ended at 705,288 bytes. The last half still added
89 allocations and 10,080 heap bytes. Counts include runtime activity.
A flat-looking curve on two fixed routes does not make processheap
safe for indefinitely running services. Connection churn, retained
strings, other handlers, larger inputs and fallback paths can still
grow the process-lifetime heap.

### Bounded POST and JSON decoding

**Median final RSS fell from 303.41 to 7.74 MiB at 100,000 POSTs.**
At a million POSTs the median was 7.96 MiB. Every regular POST reply
matched the stock Go 1.27.5 reference byte for byte. This is the Linux/amd64
processheap experiment. The [standalone text fixture](#bounded-text-and-string-maps-on-linuxamd64)
has a different runtime and does not serve this API.

![Server memory during bounded JSON POSTs](nogc-api.svg)

#### Which requests qualify

The [compiler proof](../src/cmd/compile/internal/escape/httpdecode.go)
recognizes the following pattern from the [API fixture](../misc/nogc/api/main.go).

```go
var v item
if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&v); err != nil {
    w.WriteHeader(http.StatusBadRequest)
    return
}
v.ID = r.PathValue("id")
json.NewEncoder(w).Encode(v)
```

- The limit must be a positive constant up to 64 KiB. The destination
  must be a local, method-free record of at most 256 bytes with exported
  builtin string, int or bool fields. The proof checks every reference.
  It permits zero initialization, that single address use, direct field
  writes and immediate encoding by value. Publishing a field, address,
  reader or decoder, capturing a variable, using a custom codec or passing
  the value to an unknown helper fails the proof.
- On plain HTTP/1 TCP with default hooks, the [server](../src/net/http/requestslots_linux_amd64.go)
  can reuse a typed body, LimitedReader and MaxBytesReader in the same
  slot as the headers. A positive Content-Length up to 64 KiB is required.
  Expect, chunked framing, larger bodies and unproven targets keep the
  ordinary request lifetime. Dispatch restores the EOF watcher for an
  unproven handler. A failed or aborted request cannot return a slot
  before normal response completion.
- The [JSON bridge](../src/encoding/json/httpencode_linux_amd64.go)
  copies the initial record into a typed temporary and copies it back
  after Decode, preserving partial assignment on errors. Successful
  calls recycle the record, the v1 wrapper and the jsontext streaming
  decoder with its read buffer. The slot supplies 4 KiB of append-only
  space for decoded strings. Excess values use ordinary storage.
  Reset clears the borrowed bytes. Errors detach the string storage
  and discard the failed decoder and temporary. Repeated bad requests,
  large values and persistent fallback allocations can still grow RSS.

#### Release measurements

The [27 trials](nogc-post.csv) cover 10,800,000 successful exchanges. Each trial
kept its server running between samples. The [driver](../misc/nogc/load/main.go)
used 16 local clients and sampled server RSS via /proc/PID/smaps_rollup
before traffic and after each tenth. The eight regular POST cases
exercise different paths, JSON strings and HTML escaping. Their entire
wire images, including Date and header order, must match a concurrently
sampled stock response for the same case. The separate post-unique
control verifies each expected body byte and compares status and headers
against an equal-length stock template. It uses a different tag on every
request. The rotating control opens a new connection every ten requests.

The rows show independent medians of three trials per metric, except
for the single rotation and unique-tag controls. The 100,000-request
trials rotated the order of the three builds. For the million-request
pairs the updated server ran first. GC counts are server gctrace lines.
Previous means d0dcfd6. The earlier 303.22 MiB result also measured
100,000 POSTs. There was no million-POST baseline for that revision.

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

The new server used 97.45% less resident memory than d0dcfd6 in the
short POST comparison, but throughput fell 7.17% and p99.9 rose from
1.13 to 2.62 ms. Mixed GET throughput fell 2.58% and its p99.9 also
increased. At one million POSTs the updated build delivered 8.57% more
requests per second than stock Go with a higher median latency and
lower p99 and p99.9. Small samples and local scheduling limit these
comparisons. The data do not establish a general speedup.

At one million regular POSTs, final RSS across the three updated runs
ranged from 7,896 to 8,212 KiB. Median RSS stayed at 8,156 KiB from
300,000 onward. One trial gained 12 KiB after the halfway point.
Rotating connections added 36 KiB over the last half. All updated
release samples stayed below 15 MiB.

A separate processheapstats run matched one million replies. It reported
999,984 reuses, 16 cold requests, zero dispatch fallbacks, one million
snapshots, zero raw arena loans and NumGC zero. Between 500,000 and
1,000,000 requests, Mallocs rose from 1,627 to 1,647 and HeapAlloc from
720,944 to 722,704 bytes. This includes runtime activity. The sample
plateau does not prove a permanent memory bound. The stripped API server
was 6,385,824 bytes. The 80 KiB limit applies only to the standalone
example.

#### Regression checks and reproduction

The normal bootstrap used Go 1.26.12. The processheap self-build
recompiled 230 packages and produced byte-identical compilers.
The short JSON suites passed for encoding/json, v2, jsontext and
internal/jsonopts. All 22 HTTP ownership tests passed five times in
both processheap and a race-enabled ordinary runtime. The latter is
necessary because processheap excludes cgo. An additional race build
matched 100,000 POSTs across 10,000 TCP connections with no race report.
The [POST tests](../src/net/http/requestjson_linux_amd64_test.go) cover
retained strings and readers, changes of handler, early rejection,
duplicate fields, partial errors, over-limit input and chunked fallback.

The ordinary short net/http run passed 624 active top-level tests.
The race run with ownership checks passed 646. Processheap passed
621 of 624 upstream tests and its additional snapshot test. The two
transport leak checks failed again and TestTransportGCRequest timed out
separately. See the [regression breakdown](#go-regression-checks).

Run from the root of a bootstrapped checkout. Set STOCK_GO to the
official Go 1.27.5 executable. Use a separate checkout at d0dcfd6 for
the previous server. Repeat the regular trials three times for medians.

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

**Earlier results at d0dcfd6.** With the same public fixture
token, router and local clients, the updated server ended 100,000 mixed
GETs at 7.61 MiB and 100,000 POSTs at 303.22 MiB. Only the GETs used
the private request path. That version accumulated POST data
on the process-lifetime heap. These results concern processheap on
Linux/amd64. The strict nogc executable has a different runtime.

![Earlier dynamic JSON route comparison](nogc-get.svg)

#### Ownership boundary

- The [compiler](../src/cmd/compile/internal/escape/httpjson.go) recognizes
  direct string equality, inequality and length, including PathValue,
  Header.Get and UserAgent results. An inlined accessor must have the
  expected compiler-recorded callee, formal binding and inline mark.
  Saving a capture in a channel still prevents reuse of its input bytes.
- The [router](../src/net/http/routing_tree.go) can refill a previous
  wildcard slice. Only a successfully finished private slot keeps a
  capacity of at most four. Reset clears the entire capacity because a
  failed branch can write past the length of the successful match.
  Larger slices are dropped. A trailing-slash probe uses separate storage.
  Normal ServeMux calls start with nil scratch space.
- With JSONv2 enabled, the only new writer pattern is
  `json.NewEncoder(w).Encode(T{...})` on the handler's own writer.
  T must be a nonempty struct up to 256 bytes with no methods or
  embedded fields and only exported builtin string, bool and int fields.
  Saved encoders, pointers, maps, interfaces, named scalars, custom
  marshalers and opaque forwarding remain outside this rule. The
  compiler records transformations first and applies them after proving
  the handlers. The tool version now separates these builds from
  `httpownership=2`.
- The [JSON helper](../src/encoding/json/httpencode_linux_amd64.go)
  copies the transient argument into addressable typed storage before
  calling the ordinary encoder. A sync.Pool per compiled literal type
  holds cleared pointers. Errors and panics bypass the pool return.
  Nested writes cannot reuse the active value. This pool is separate
  from the HTTP slot. A direct out-of-line constructor is folded into a
  helper when it has no attached statements. For unindented JSON,
  processheap also keeps buffer capacity gained when the final newline
  forces an append. The indented path keeps its own buffer.
- An intermediate 100,000-request mixed GET profile attributed 75.40%
  of sampled allocation bytes to NewEncoder and 19.64% to Encode.
  The latter was the newline append on an exact buffer boundary.
  Profiles used a separate binary with a temporary shutdown overlay
  and a memory profile rate of 1,024 bytes. They are excluded from timings.

#### Release comparisons

The [local service](../misc/nogc/api/main.go) routes eight changing IDs
through a HandlerFunc wrapper. Its public token only exercises control
flow. It is unsuitable for authenticating users. Allowed requests send
a fixed test token. Denied requests omit it or send a different value.
Mixed traffic alternates the two outcomes equally. Tags include HTML
characters. POST decodes a bounded body through MaxBytesReader.

The [driver](../misc/nogc/load/main.go) checks the expected status,
content type and JSON body independently on the reference. It compares
the entire measured response, including header order, CRLF and Date,
with observed stock replies for the same input. It samples server RSS
from smaps_rollup before traffic and after each tenth of the run.
The reference is a separate process. All clients, the reference and the
server share a host. GOMAXPROCS was 8, with 16 clients, CGO disabled,
GOGC=100, GOMEMLIMIT=off and gctrace enabled. Each trial starts a fresh
server and keeps it running through all ten batches.

The [45 trials](nogc-api.csv) include two diagnostic runs. All 11,700,000
measured replies matched. The first table shows per-column medians of
three release trials of 100,000 requests each. Build order rotated across
trials. Previous refers to the fork at `5f8690a`. Updated uses
`1fd7023`. Both ran the identical fixture source.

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

Mixed GET reduced final RSS by 96.77% versus the previous fork.
Throughput rose 4.00% on mixed GET and fell 6.88% on allowed-only GET.
Mixed p99.9 rose 24.17% versus the previous fork. Denied-only p99.9
ranged from 690 to 2,050 µs on the updated build. Three local trials
cannot establish a general speedup or a stable tail latency.

Each row below represents one million requests. The first row shows
medians of three trials. The other rows are single trials. Rotation
opens a new connection after each ten requests per client.

| Workload | Build | req/s | p50 µs | p99 µs | p99.9 µs | Final RSS MiB | GC traces |
|---|---|---:|---:|---:|---:|---:|---:|
| GET mixed, 16 connections | Updated | 159,079 | 90.100 | 290.848 | 1,052.159 | 7.62 | 0 |
| GET mixed, 100,000 connections | Updated | 139,408 | 89.263 | 656.539 | 1,812.533 | 9.93 | 0 |
| http-echo, file log | Go 1.27.5 | 153,824 | 85.111 | 419.707 | 1,123.986 | 12.98 | 859 |
| http-echo, file log | Previous | 152,095 | 94.186 | 302.441 | 914.323 | 7.27 | 0 |
| http-echo, file log | Updated | 152,426 | 93.949 | 298.705 | 877.043 | 7.23 | 0 |

Median RSS on the updated keep-alive run measured 7,768 KiB at 10%,
7,784 at 50% and 7,804 at 100%. Each of the last five samples was
7,804 KiB by column median. The individual final values were 7,784,
7,840 and 7,804 KiB. Sampling cannot exclude transient peaks or prove
a permanent bound. During the rotating trial RSS grew 24 KiB from
halfway to completion.

A separate processheapstats run recorded 1,000,000 private dispatches,
999,984 reuses, 999,984 input-buffer uses, zero dispatch fallbacks and
NumGC zero. Mallocs rose from 1,447 to 1,450 in the last half and
HeapAlloc from 632,264 to 632,952 bytes. The POST control reported
3,013,899 cumulative allocations and 293,839,576 heap bytes after
100,000 requests. Its separate allocation profile attributed 38.20%
to requestSlots.take, 12.48% to MIMEHeader.Set, 11.92% to
readMIMEHeaderInto and 11.02% to jsontext.NewDecoder, all flat shares.

For http-echo, all three binaries came from unmodified revision
`767bbd9c3d1905acb04891d5c5e208de17b34a71`. The clients alternate
`/` and `/health`. Only the root route logs. The driver created a new
file per server and verified all 500,000 records in each file after
shutdown. It checks the count, fixed fields, timestamp and duration
syntax. Ports, times and durations naturally differ across processes.
The new build was 0.91% slower than stock in this single trial.

#### Verification and reproduction

A clean make.bash bootstrap with Go 1.26.12 passed. The strict
`audit.sh --require-no-gc` run passed, including negative import tests.
The processheap self-build compiled 230 packages and produced a
byte-identical second compiler. The unstripped JSON executable contained
both HTTP encoding helpers and runtime.initProcessHeap. The same nm
exclusion list used by processheap.sh found no collector entry points.

The 19 private HTTP tests passed five times each in processheap and in
the ordinary race build. The [new cases](../src/net/http/requestjson_linux_amd64_test.go)
exercise type rejection, a capture sent to a channel across 128 more
requests, escaped slashes, oversized headers, wildcard backtracking and
overflow. They also passed with inlining disabled and with checkptr=2.
The [encoder test](../src/encoding/json/httpencode_linux_amd64_test.go)
covers nested writes, invalid UTF-8, tags and writer errors. The short
encoding/json suite passed under processheap and race. A separate race
server matched 100,000 mixed replies over 10,000 connections. The
ordinary race runtime ran 49 collections in that check. The legacy
nojsonv2 control fell back and matched 1,600 replies.

The short net/http race suite passed 643 active tests, including the 19
private cases. The regular build passed all 624 active upstream cases.
Processheap passed 621 of 624 upstream cases and the extra arena test.
TestTransportPersistConnContextLeakMaxConnsPerHost and
TestTransportPersistConnLeakNeverIdle still failed. TestTransportGCRequest
timed out separately at eight seconds. The existing collection-dependent
tests are unchanged. The reset microbenchmark from the CPU section
measured 44.49 ns/op median and zero allocations in seven new samples.

Use the same STOCK and ECHO roots as in [Repeat the workload](#repeat-the-workload).
Build the previous server with the updated fixture file and a separate
GOROOT at `5f8690a` to reproduce the previous column.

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

**One unproven request disqualifies the whole connection.** A later
private request can still return its own request slot. It cannot grant
permission to recycle the connection. The [connection tests](../src/net/http/connreuse_linux_amd64_test.go)
switch from a private route to a retaining handler and back, then
check the saved request, local address, peer string, server context and
cancellation after 64 other clients.

The [HTTP code](../src/net/http/connreuse_linux_amd64.go) uses the
following rules on Linux/amd64 in processheap.

- Start only on a native TCP listener with a verified HandlerFunc or a
  standard ServeMux, the default context chain and no connection hooks.
  TLS, listener wrappers and unencrypted HTTP/2 stay on ordinary paths.
- Delay the connection context while the handler cannot observe it.
  Before a background read, body processing or an unproven dispatch,
  install the ordinary local address and cancellation chain, propagating
  any earlier I/O failure. This connection stays outside the cache.
- A private IPv4 peer string can use 22 private bytes. Losing the
  string proof permanently prevents TCP reuse, including when a handler
  saves only RemoteAddr. The request input buffer still has its own
  independent lifetime.
- Require a completed private response, cleared request state, no write
  error, a successful close and removal from the active connection map.
  Panic during dispatch, hijack, incomplete parsing and server shutdown
  cannot authorize a handoff. Clear the reader, HTTP connection fields,
  peer bytes and parent context before returning the owner. The per-server
  cache holds up to 64 idle TCP owners in addition to the request slots.
  An accept in progress can hold an owner outside this cache.

The [network path](../src/net/httpaccept_linux_amd64.go) recycles the Go
storage of a closed TCPConn and netFD. Each accept acquires a new OS
socket. The old poll descriptor must have closed and Sysfd must be -1.
The server initializes a fresh poll registration, resets deadlines and
applies the listener's ordinary TCP options. The [IPv4 helper](../src/syscall/httpaccept_linux_amd64.go)
returns socket addresses by value. RawRead supplies the listener lock
and readiness wait. IPv6 uses the standard address conversion path.
The [socket tests](../src/net/httpaccept_linux_amd64_test.go) exercise
peer and local addresses, nonblocking and close-on-exec flags, expired
deadlines, reads after reuse, listener timeouts and closed listeners.

### TCP reuse under load

In the million-request workload with 100,000 TCP connections,
median final RSS dropped 88.35% from 81.41 to 9.48 MiB. Stock Go used
13.20 MiB. The updated server used 7.20 MiB with 16 fixed connections.
Across the three rotating trials the last 500,000 requests added
0, 8, 40 KiB respectively.

![HTTP/1.1 server RSS for 100,000 connections](nogc-tcp.svg)

The [CSV](nogc-tcp.csv) records three rotating-order trials of each
release build on each workload, a separate diagnostic and an extended
release run. Each row in the table gives the median of three trials per
column. The graph shows the first rotate trial for each build. Request
reuse is [7ffd00ad](https://github.com/neevets/go-nogc/commit/7ffd00ad792d1ff9941f10a50431ebeaee12274b).
The unchanged http-echo source, 16 clients, host settings and wire
checks are the same as in the turnover comparison below.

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

- **rotate** ran one million GETs, alternating / and /health and
  reconnecting after every ten requests. Median throughput changed by
  +3.39% relative to request reuse.
- **keep** used one million requests with fixed connections and one
  route per client. Median throughput changed by +0.53%.
- **single** opened a TCP connection for each of 100,000 requests.
  Median throughput changed by -10.49%. Individual TCP reuse results
  ranged from 15,264 to 70,627 requests/s. This much variation on shared
  loopback limits conclusions about speed.

The 27 release trials matched all 18,900,000 wire responses against
the sampled stock reference per path. A separate uninterrupted extended
run on the updated release matched another 3,000,000 replies over
300,000 connections with zero collection traces. RSS was 9,420 KiB
at 300,000 requests, 9,524 KiB halfway and 9,504 KiB at the end.
Measurements between batches can miss temporary peaks.

The processheapstats rotate run matched all one million replies.
It reported 99,976 TCP handoffs, zero connection context promotions,
999,979 request storage reuses, 1,000,000 snapshots and NumGC zero.
Cumulative Mallocs fell from 1,502,201 in the earlier turnover
diagnostic to 2,462. HeapAlloc increased by 23,000 bytes and Mallocs
increased by 155 in the final half. The data support a large reduction
on these two IPv4 routes. They do not prove a memory bound. Retaining
handlers, TLS, large inputs and connection failures can still grow the
process heap.

### TCP validation and limitations

In an independent IPv4 check, a fresh release process served one warmup
and 10,000 sequential GETs with Connection set to close. The client
read each response through EOF. Sampling /proc/PID/fd after warmup and
after each 1,000 requests found six descriptors including one listening
socket in all eleven samples. The native IPv4 helper bypasses the
poll.Accept4Func test hook, so the net test harness's accept counter
does not measure all of these accepts.

The full short race suite passed 640 active top-level tests, including
16 HTTP ownership tests. The ordinary runtime supplied race detection.
The processheap build still passed 621 of 624 active upstream HTTP
tests. The same three collection-dependent cases failed or timed out.
The standalone audit and the 230-package self-build passed.

The IPv4 and IPv6 socket tests passed five times in each mode. The
broader network selection hit EPERM for unix and unixpacket in
TestCloseRead, TestCloseWrite and TestListenerClose in both normal
and processheap builds. With only these six subtests excluded, 26
top-level tests passed and four skipped in each build, including passes
for all three TCP subtests. The selected syscall tests passed. Vet passed
for net and net/http. In processheap with the ownership test tag, vet
reported the existing uintptr conversion at syscall/syscall_unix.go
line 62. Removing the new syscall file with an overlay reproduced the
identical warning.

```sh
GOEXPERIMENT=processheap CGO_ENABLED=0 bin/go test -count=5 -tags=httpownershiptest -run='^TestHTTPAcceptTCP$' net
GOEXPERIMENT= CGO_ENABLED=1 bin/go test -race -count=5 -tags=httpownershiptest -run='^TestHTTPAcceptTCP$' net
sh src/cmd/compile/internal/test/testdata/nogc/httpownership.sh
```

### HTTP connection turnover

The following measurements predate TCP storage reuse.

Changing clients exposed a growth pattern hidden by the persistent
connection benchmark. At one million requests over 100,000 TCP
connections, median final RSS fell from 432.32 to 81.28 MiB, down
81.20%. Stock Go used 13.28 MiB. **The process heap still grows with
connection count.** The previous 7.26 MiB result applies to 16
persistent connections.

![One million GETs with 100,000 TCP connections](nogc-churn.svg)

The [server change](https://github.com/neevets/go-nogc/commit/4104da2c669adc7e45037b84348f92b46b629139)
lets a Server cache up to 64 idle request slots. Active keep-alive
requests continue to use connection-local storage. The cache lock
protects removal and return. A full cache discards the extra reference.
In processheap, discarded heap objects stay allocated. The limit applies
only to idle slots, not to the total memory used by a server.

- The parser consumes the reuse permission before reading any input.
  Only a proven handler followed by response completion can renew it.
  The plain TCP path requires the default context chain, no connection
  hooks and an eligible bodyless GET or HEAD.
- At connection teardown the server requires a reset slot and no current
  response. Both maps and the typed fields have been cleared. It drops
  the method reference and scrubs the private input, timestamp and log
  arrays before publishing the slot. The next client gets exclusive
  use. A handler allowed to retain strings still detaches the input
  buffer before dispatch.
- The tests cover idle EOF and explicit Connection close. Unknown
  handlers, unfinished requests, panic during dispatch and hijack cannot
  authorize reuse. Connection objects, descriptors and cancellation
  contexts keep their ordinary lifetimes. The connection reader creates
  its condition variable only if an abort needs to wait for a read.

The [raw samples](nogc-churn.csv) cover 27 release runs and one separate
diagnostic. Each release row below shows independent column medians
over three runs. All 18,900,000 release responses matched the reference
wire images for their path, including Date and header order. The graph
uses the first rotate trial per build. Each process ran uninterrupted.
The server, load generator and separate stock Go reference used the
same Linux/amd64 host with GOMAXPROCS=8. All servers used the unmodified
http-echo revision above. The previous binary rebuilt from
[74703f61](https://github.com/neevets/go-nogc/commit/74703f61f55e6a6a0498b1c6a7cc63566d7230bf)
matched the prior release byte for byte.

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

- **rotate** ran one million GETs with 16 clients alternating between
  / and /health. Each client renewed its TCP connection every ten
  requests. Throughput rose 7.73% over the previous median. Across the
  last 50,000 new connections the median RSS growth was about 769 bytes
  per connection.
- **keep** repeated the original one million GETs on 16 fixed connections,
  one route per client. Median throughput fell 3.94% against the previous
  build. Median final RSS was 7.22 MiB.
- **single** alternated routes with a new connection per GET for 100,000
  requests. Final RSS fell 73.87% from 312.07 to 81.55 MiB. Median
  throughput fell 21.34%. The updated server ranged from 10,350 to
  70,346 requests/s. All three builds ran substantially faster in trial
  three. Connection setup and any dial retries are included after the
  initial 16 connections. These data cannot isolate a throughput change
  in the server from loopback and client effects.

A separate rotate run with processheapstats matched all 1,000,000
responses. It counted 999,979 reuses, including 99,979 cross-connection
handoffs, 21 cold slots, zero dispatch fallbacks and NumGC zero.
HeapAlloc grew from 37,375,080 to 73,801,624 bytes in the last half.
The final cumulative allocation count was 1,502,201. A sampled allocation
profile on a separate 100,000-request rotate run put Server.newConn,
net.newFD, socket address conversions and context allocation among
the remaining costs. This profile used a temporary instrumentation
overlay. The release runs had no overlay.

### Release checks without collection

The three upstream transport tests below register runtime.AddCleanup
callbacks and force runtime.GC. In processheap, GC returns immediately.
The tests still fail or time out even when the network resources are
closed. They remain in the denominator. The separate
[transport test](../src/net/http/requestslots_transport_linux_amd64_test.go)
checks explicit close calls, the pending cancellation map, host
connection counters and wait queues after 32 broken POSTs and 64
concurrent POSTs with MaxConnsPerHost set to one. This check cannot
prove object unreachability.

The [handoff tests](../src/net/http/requestslots_linux_amd64_test.go)
verify the idle bound, buffer scrubbing, single ownership and saved
headers across clients. Eight concurrent clients half-close 128 TCP
connections and verify their individual responses. The four additions
passed 25 repetitions under processheap and 20 under the ordinary race
runtime. The earlier short race run passed all 637 active top-level tests,
including 13 ownership tests, with eight skips.

```sh
CGO_ENABLED=1 GOEXPERIMENT= bin/go test -race -short -count=1 -timeout=150s \
    -tags=httpownershiptest -gcflags='net/http=-d=httpownership=1' net/http
```

### Repeat the workload

Run on Linux/amd64 with procfs, an ordinary bootstrap of this fork,
a stock Go 1.27.5 installation in STOCK, and a clean checkout of
http-echo at the pinned revision in ECHO. Both environment variables
must be absolute directories. The routefilter module needs its pinned
dependency in the module cache or access to a Go module proxy.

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

To repeat the TCP comparison, set PREVIOUS to the release built at
7ffd00ad. For the earlier turnover comparison, compare 74703f61 with
7ffd00ad. Use the same binaries and directories as above. The CSV
records the actual execution order, including the diagnostic between
the first and second keep and single rounds.

```sh
for bin in "$out/stock" "$PREVIOUS" "$out/arena"; do
    "$out/load" -reference "$out/stock" -server "$bin" -n=1000000 -reconnect=10 -alternate
    "$out/load" -reference "$out/stock" -server "$bin" -n=1000000
    "$out/load" -reference "$out/stock" -server "$bin" -n=100000 -reconnect=1 -alternate
done
"$out/load" -reference "$out/stock" -server "$out/stats" -n=1000000 -reconnect=10 -alternate
"$out/load" -reference "$out/stock" -server "$out/arena" -n=3000000 -reconnect=10 -alternate
```

For the intermediate controls, bootstrap the linked revisions in
separate trees and use their bin/go in the processheap build command.
Use a separate empty build cache for each toolchain. Allow more than
2 GiB free RAM for a replay of the earlier arena. For the full comparison,
replace the four-run loop with four sequences, using the same stock
reference for every measured server. Here A is stock, B is the earlier
arena, C is private requests and D is private strings and logging.

| Trial | First | Second | Third | Fourth |
| --- | --- | --- | --- | --- |
| text1 | A | B | D | C |
| text2 | B | C | A | D |
| text3 | C | D | B | A |
| text4 | D | A | C | B |

### Go regression checks

After the bounded slice change on top of `35d62ea8`, the Linux/amd64
[compatibility runner](../src/cmd/compile/internal/test/testdata/nogc/compatibility.sh)
ran the same 144 top-level `// run` programs in each profile. One AIX
program was skipped. The normal fork and hybridgc passed all 144.
Strict nogc passed 23, rejected 103 during compilation and rejected 18
at link time. No standalone executable failed after linking in this set.

Processheap passed 136. Six programs panicked on GC or finalizer assertions,
`gc2.go` reported too many live objects and `heapsampling.go` ran out of
memory under the 2,500,000 KiB virtual memory limit. In `init1.go` the
program kept replacing one global slice with a fresh 1 MiB copy. It
measured a rise of about 1,000 MiB in runtime Sys and zero collections.
Sys includes reserved memory and differs from resident memory. The runner
reports these eight known failures and checks their diagnostics. Unexpected
failures, including panics in strict programs, fail the run.

The following table records the earlier checks.

| Selection | Regular fork | processheap | Strict nogc |
| --- | ---: | ---: | ---: |
| Top-level upstream run recipes | 144/144 | 136/144 | 23/144 |
| Upstream net/http active top-level tests, short mode | 624/624 | 621/624 | Unsupported |
| Additional std packages with tests, short mode | 162/165 | 153/165 | Unsupported |

After the ownership changes the net/http rows were rerun, including the
separate timeout below. The broader package and recipe rows are historical.
The new checks also passed fmt, net/url and net/textproto in both standard
and processheap builds, runtime.TestSizeof in both, the compiler IR and
base packages, the linker, internal/abi, cmd/internal/obj and objabi,
and the selected nogc, escape, makeslice and append testdir cases.

The [compatibility runner](../src/cmd/compile/internal/test/testdata/nogc/compatibility.sh)
skipped one platform-specific program in all three modes. The HTTP
suite skipped eight top-level tests. The additional processheap-only
snapshot test passed and is excluded from the upstream denominator.
TestTransportPersistConnLeakNeverIdle and
TestTransportPersistConnContextLeakMaxConnsPerHost failed.
TestTransportGCRequest timed out in a separate 8-second run.
The [self-build check](../src/cmd/compile/internal/test/testdata/nogc/processheap.sh)
rebuilt 230 packages and compared both compilers byte for byte.
The standalone audit passed with --require-no-gc.

The std run used 175 paths, including ten without tests. The same three
packages failed in both modes with restricted sockets and network
interfaces in the test environment. They were log/syslog, net and os.
Additional processheap failures included memory exhaustion in encoding/gob,
math/big and sync, collection-dependent tests in crypto/tls, io, reflect
and time, a killed unique test process after failed canonicalization
checks and a timeout in weak. The ordinary runtime suite passed after
excluding TestUsingVDSO, whose strace helper was denied ptrace. The
processheap runtime size assertion now includes the 56-byte per-G cost.
This selection is not a percentage of the entire Go language.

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
