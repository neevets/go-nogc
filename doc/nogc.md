# go-nogc compiler experiments

For a service with mixed object lifetimes, start with
[`GOEXPERIMENT=hybridgc`](nogc-audit.md#hybrid-gc-targets) on a supported target.
It turns on compiler-proven reuse and keeps the ordinary Go collector,
stack maps and write barriers for the general heap. The three target profiles
are mutually exclusive. Leave the experiment unset during bootstrap.

The first target is a packet handler that reuses local byte buffers without
changing Go syntax. The package flags below retain the normal Go runtime.
The separate [standalone target and binary audit](nogc-audit.md) use
`GOEXPERIMENT=nogc` for a Linux/amd64 executable with a restricted set of imports.

The [processheap experiment](processheap.md) can rebuild cmd/compile
and run the ordinary net/http server on Linux/amd64. It keeps heap
allocations until process exit. Use it only for short-lived work with a
known memory budget.

## Build and try it

The base is [Go 1.27.5](https://github.com/golang/go/commit/f5502b774a978526436e7e00b1ddcdd37467d183).
The reference build used Go 1.26.12 as the bootstrap compiler on Linux/amd64.
Run these commands from the root of the `exp/nogc` checkout with a compatible
Go compiler on your path.

```sh
export GOEXPERIMENT=
export GOROOT_BOOTSTRAP="$(go env GOROOT)"
export GOTOOLCHAIN=local
export GOCACHE="$(mktemp -d)"
(cd src && ./make.bash)
export FORK_GO="$PWD/bin/go"
./bin/go version
./bin/go tool compile -d help | grep nogc
./bin/go tool compile -o /dev/null -d=nogcreport test/nogc_report.go
./bin/go tool compile -o /dev/null -d=nogcreport,nogcstack test/nogc_stack.go
```

Use a fresh build cache when switching compiler revisions. From an
application module, enable the optimizations and diagnostics for the selected
package with the following command.

```sh
"$FORK_GO" build -gcflags='-d=nogcstack,nogcregion,nogcreport' .
```

## What changes

**`-d=nogcreport`** reports the lifetime inferred for each slice made with
`make`. A returned view, an interior pointer, an escaping closure or a send
can keep the backing array alive. A local slice can still allocate if its
capacity is only known at run time. A second diagnostic lists selected
allocation helpers and unresolved indirect calls that survive SSA optimization.
A conditional call may never execute. Silence does not prove that the package
or its dependencies are allocation-free.

**`-d=nogcstack`** raises the stack allowance at individual non-escaping byte
slice sites. It recognizes a uint8 capacity, a nonnegative constant bitmask,
and a constant upper limit in `min`. The compiler can follow a local variable
with a single definition. With an explicit capacity, the capacity determines
the storage requirement.

```go
func packet(size int) byte {
    n := size & 2047
    b := make([]byte, n)
    header := b[:4]
    b[0] = 7
    return header[0] + b[n-1]
}
```

The example assumes an existing 11-bit size field. Adding a mask to arbitrary
input would change the program. With this field the maximum capacity is 2,047
bytes. On amd64 the optimized function has no call to `runtime.makeslice`.
With this flag alone, an unbounded `make([]byte, size)` uses the usual Go path.
Returning `header` also keeps the ordinary escape behavior.

- The new buffers share a 4,096-byte budget per function, subject to the
  compiler's implicit stack size limit. Padding and other locals are extra.
- The existing capacity guard and panic paths remain. Each new buffer is
  cleared up to its requested capacity, including bytes beyond its length.
- Runtime compilation, `//go:nosplit` functions and `-N` skip this optimization.
  Larger frames can still increase stack growth costs in deeply nested calls.

For standalone `nogc`, a selected bounded buffer such as
`make([]byte, n, min(c, 1500))` cannot need a larger backing array.
The compiler checks both capacity and length before slicing. Invalid
sizes take the standalone panic path, which runs defers and exits.
Keeping a call to `runtime.makeslice` on that branch used to make the
linker reject even valid calls. The other profiles keep the ordinary
Go panic diagnostics.

### Dynamic byte slices

**`-d=nogcregion`** changes the allocation path for local byte slices whose
capacity is unknown at compile time. With both optimizations enabled, the
bounded stack path takes precedence. Consider the following ordinary Go
function, called with a run-time packet length of at least four.

```go
func packet(n int) byte {
    b := make([]byte, n)
    header := b[:4]
    b[0] = 7
    return header[0] + b[n-1]
}
```

1. The compiler selects up to four non-escaping local byte slice sites per
   function. Each site has its own stack token. At the default 32-byte Go
   threshold the experiment extends the stack fast path to 64 bytes.
   Bounded stack buffers also use a fixed short clear to avoid calling
   `memclr` for small requests. The array can be larger than the user slice.
   Clearing never changes the visible length or capacity.
2. With one site, no loops, no `goto` and no user defers, the compiler
   registers cleanup only when taking the slow branch. In other functions it
   registers cleanup once per site before user defers, ensuring cleanup runs
   last on return, panic or `runtime.Goexit`. Repeated executions of the same
   site reuse storage only under the lifetime rule for stack temporaries.
3. The static pool reserves 1 MiB plus bookkeeping when linked. Eight
   64 KiB blocks hold 256 independent 2 KiB chunks. Eight other blocks
   serve requests of 2,049 to 65,536 bytes. A site switches classes by
   releasing its old slot. Each request is cleared up to its full capacity,
   including bytes visible through a later reslice.
4. An atomic mask protects each block. Separate cache lines limit sharing,
   and each goroutine picks a starting offset from its ID. Search tries each block at most once and can miss under
   contention. A long-running function can retain a slot until it exits.

With the previous shared layout, one small live chunk in each of 16
blocks could prevent even a single large request from succeeding. Dedicated
classes prevent that fragmentation. The tradeoff is lower single-size
capacity. A small-only workload previously had 512 slots, and a large-only
workload had 16. Spare capacity in one class cannot satisfy the other.

### Overflow policies

| Flag | If capacity exceeds 64 KiB or no slot is acquired |
| --- | --- |
| `-d=nogcregion` | Use ordinary `runtime.makeslice`. The 257th small buffer or ninth large buffer can allocate on the Go heap. |
| `-d=nogcregion=2` | Use a zeroed OS mapping on Linux/amd64. Reject the option on other targets. Failure to map memory is fatal. |

The second mode uses a three-word stack token for the pool slot or a mapping
address and length. It calls `sysAlloc` with `memstats.other_sys`. A loop
can reuse a sufficiently large mapping until the function returns. A larger
request releases the previous mapping before obtaining a new one. On exit,
ownership returns to a bounded free list or `sysFree` unmaps the entire
allocation. Each free list retains at most four mappings, with classes of
4, 64 and 128 KiB. Together they retain at most 784 KiB in addition to
the static buffers. Active mappings are extra and have no aggregate cap.

Only pointer-free byte storage is eligible. The lists contain raw OS
addresses. Reused storage is cleared through capacity. New mappings use
the OS zero-fill guarantee. External memory is outside `HeapAlloc` and
`allocs/op`. Its lifetime and races require separate tests. The race
detector cannot provide complete coverage of raw mappings.

The compiler skips functions with tail calls or stack-to-heap slice
promotion, runtime code, wrappers, `//go:nosplit`, `-N`, ASan and MSan.
In ordinary Go, eligible functions use regular byte-slice growth so the no-alias helper
cannot eagerly free borrowed storage. An `append` beyond capacity can
still allocate. Escaping slices and returned views still use normal Go
allocation unless rejected by a strict check.

### Diagnostics and rejection

`-d=nogcreport` prints the source file, line and column of a byte slice
`make` with possible Go heap backing. It distinguishes escape, an allocation
too large for the stack, an unproved bound and an unavailable region. For
static pool sites it distinguishes capacity above 65,536 bytes from an
exhausted or contended pool when a bound is known. A compile-time report
cannot tell which run-time event will happen. OS mode reports the mapping
helper separately from ordinary heap calls.

`-d=nogcstrict` rejects those heap risks in the package being compiled.
`-d=nogcstrict=2` also rejects explicit imports except for the
[reviewed operations](nogc-audit.md#reviewed-standard-library-operations)
and checked application packages with domain-qualified paths in a
Linux/amd64 standalone build.
These checks cover byte slice makes before lowering.
They can conservatively reject dead sites. They do not certify `append`,
maps, closures, runtime allocation, imported packages, indirect calls or
the entire executable.

```sh
# Show both ordinary heap risks and regional alternatives.
./bin/go tool compile -l -o /dev/null -d=nogcregion,nogcreport test/nogc_report.go
# Expected to fail at unbounded and escaping makes.
./bin/go tool compile -l -o /dev/null -d=nogcstack,nogcregion,nogcstrict test/nogc_strict.go
# Linux/amd64 only. Check an import-free target using OS overflow.
target=src/cmd/compile/internal/test/testdata/nogc/packet/main.go
./bin/go build -o /dev/null -gcflags=-d=nogcstack,nogcregion=2,nogcstrict=2 "$target"
```

## Verification

Run the following on Linux/amd64 with the fork built above. Most flags
apply only to the named packages. The two `all=` commands explicitly
include dependencies.

```sh
tests=src/cmd/compile/internal/test
./bin/go test -count=1 -short cmd/compile/...
./bin/go test -count=1 cmd/internal/testdir -run='^Test$/^(nogc_|escape|makeslice|append).*go$'
./bin/go test -count=2 -race -gcflags=-d=nogcregion=2,nogcstack "$tests/nogc_test.go" "$tests/nogcregion_test.go" "$tests/nogcparallel_test.go"
./bin/go build -gcflags=all=-d=nogcregion=2,nogcstack std
./bin/go test -count=1 -short -gcflags=all=-d=nogcregion=2,nogcstack bytes strings slices bufio encoding/binary encoding/json net/http
./bin/go run -gcflags=-d=nogcregion test/nogc_region.go
./bin/go run -gcflags=-d=nogcregion=2,nogcstrict test/nogc_os.go
./bin/go run -gcflags=-d=nogcregion=2,nogcstrict,noopendefer=1 test/nogc_os.go
stress="$tests/testdata/nogc/stress.go"
GOMAXPROCS=1 ./bin/go run -gcflags=-d=nogcstack,nogcregion=2,nogcstrict "$stress" -dynamic
GOMAXPROCS=1 ./bin/go run -gcflags=-d=nogcstack,nogcregion=2,nogcstrict "$stress" -overflow
sh "$tests/testdata/nogc/audit.sh"
```

For an additional compile and run check, use a fresh build cache after
rebuilding a compiler with the same release version. Run from the fork root.

```sh
export GOCACHE="$(mktemp -d)"
STOCK_GO=/opt/go1.27.5/bin/go python3 misc/nogc/compilerstress.py
sh src/cmd/compile/internal/test/testdata/nogc/compatibility.sh
```

[compilerstress.py](../misc/nogc/compilerstress.py) generates 512 functions
with signed limits, masks, dynamic buffers and string snapshots. It checks
17 sizes through 131,073 bytes, including stack and region boundaries.
Each of the four fork profiles must produce the same checksum three times.
Set `STOCK_GO` to include an independent Go installation. Only the standalone
executable runs under a 16 MiB address-space limit. This limit does not
measure RSS or apply to the build tools.

The compatibility script compares upstream top-level `// run` programs
against the ordinary fork. Compiler and linker rejections are listed
separately from panics, signals and memory exhaustion. A rejection still
counts against the pass rate. See [the results and scope](nogc-audit.md#go-regression-checks).

The recursive static-pool test holds 256 small buffers and eight 64 KiB
buffers simultaneously. Its 25 iterations count as one measured batch, so
integer averaging cannot hide a single heap allocation. The whole batch
recorded zero heap allocations in 20 consecutive executions. It checks
each class at its limit and one beyond it. The OS test holds 513 live
1,500-byte slices and separately exercises 17 whole blocks, oversized
requests, stale tails, panic messages, user defer order and goroutine exit.

After warmup, the final dynamic test checked ten million buffers from
0 to 2,047 bytes with zero process-wide allocations and zero GC cycles.
The overflow run performed 1,000 sequences. Each sequence held 513 small,
then 17 large, then five oversized buffers, and touched a 131,073-byte
buffer. In six runs of the final binary, the first batch recorded one
16-byte process-wide allocation. The other nine batches recorded none.
All ten batches recorded zero GC cycles. Sampled `OtherSys` stayed at
1,165,455 bytes. The counter includes unrelated runtime memory and does
not measure peak RSS or the cost of system calls. The source of the
16-byte allocation has not been isolated. The separate recursion test
measured zero allocations over ten calls as a single batch.

## Packet microbenchmarks

Use the same file with Go 1.27.5, the
[previous fork](https://github.com/neevets/go-nogc/commit/093972cfb29fba51d48630ba872dd858a7329c0a)
and the current fork. Run the first command on stock Go, the second on both
fork revisions and the third only on the current fork.

```sh
file=src/cmd/compile/internal/test/nogc_test.go
./bin/go test -cpu=1 -count=7 -run='^$' -bench=NoGCPacket -benchtime=120ms "$file"
./bin/go test -cpu=1 -count=7 -run='^$' -bench=NoGCPacket -benchtime=120ms -gcflags=-d=nogcstack,nogcregion "$file"
./bin/go test -cpu=1 -count=7 -run='^$' -bench=NoGCPacket -benchtime=120ms -gcflags=-d=nogcstack,nogcregion=2 "$file"
```

Median ns/op across seven 120 ms samples on a shared Linux/amd64 AMD EPYC
9V45 host. The measurement rotated prebuilt binaries pinned to one logical
CPU. Each cell gives ns/op followed by Go heap allocations/op. The OS
column enables the OS overflow policy. These packet sizes fit the stack
or pool, so it does not measure `sysAlloc` latency.

| Capacity | Bytes | Go 1.27.5 | Previous fork | Current pool | Current OS mode |
| --- | ---: | ---: | ---: | ---: | ---: |
| Dynamic | 32 | 1.22 / 0 | 3.06 / 0 | 1.71 / 0 | 2.41 / 0 |
| Dynamic | 33 | 14.71 / 1 | 15.76 / 0 | 1.69 / 0 | 1.97 / 0 |
| Dynamic | 1,500 | 119.70 / 1 | 21.75 / 0 | 22.40 / 0 | 20.91 / 0 |
| Bounded | 32 | 1.39 / 0 | 2.14 / 0 | 1.69 / 0 | 1.73 / 0 |
| Bounded | 33 | 14.41 / 1 | 2.19 / 0 | 1.70 / 0 | 1.73 / 0 |
| Bounded | 1,500 | 123.50 / 1 | 10.28 / 0 | 10.59 / 0 | 10.35 / 0 |

Stock Go still won at 32 bytes. Dynamic 33-byte packets benefited most
from avoiding an atomic claim. The 1,500-byte dynamic pool case was about
3% slower than the previous fork in this run. The OS variant was about
4% faster. Small differences may reflect host noise. Manual reuse on
stock Go measured 7.54 ns/op for 1,500 bytes. These synthetic results do
not establish end-to-end application performance.

### Simultaneous use

```sh
tests=src/cmd/compile/internal/test
./bin/go test -cpu=8 -run='^$' -bench=NoGCPressure/mixed -count=5 -benchtime=120ms -gcflags=-d=nogcregion,nogcstack "$tests/nogcregion_test.go"
./bin/go test -cpu=1,4,8 -run='^$' -bench=NoGCParallel -count=5 -benchtime=120ms -gcflags=-d=nogcregion,nogcstack "$tests/nogc_test.go" "$tests/nogcparallel_test.go"
```

The mixed benchmark keeps 40 buffers of 1,500 bytes and eight of 65,536
bytes live together using a barrier. All five samples reported zero
allocations per batch. One showed 4 B/op of process-wide overhead.
Benchmark counters round down. The deterministic nested test separately
checks both classes without scheduling noise. Parallel benchmark time is
wall time divided by total operations across workers. It cannot establish tail latency.

## Local collections on standalone Linux/amd64

With `GOEXPERIMENT=nogc` the [sliding-window limiter](../src/cmd/compile/internal/test/testdata/nogc/limiter/main.go)
uses a ring for the last 4,096 ticks, a counter per client and a reusable
decision buffer. One attempt arrives per tick. The fourth and subsequent
attempts by a client in the window are denied. Denied attempts also count.

```go
type BufferHolder struct { datos []byte }

func newBuffer(n int) BufferHolder {
    return BufferHolder{datos: make([]byte, n)}
}

func example() {
    h := newBuffer(1)
    h.datos = append(h.datos, 7)
    counts := make(map[uint64]int64)
    counts[42]++
    delete(counts, 42)
}
```

* A direct byte constructor can return a holder with one byte slice and
  scalar metadata, as in the [TCP echo server](nogc-audit.md#blocking-io-on-linuxamd64). The compiler
  puts the region token in the caller's frame. Cleanup runs on function
  return or supported panic, after user defers. It does not run at the end
  of an inner block. The token is not part of the Go struct layout.
  [Direct constructors](nogc-audit.md#bounded-text-and-string-maps-on-linuxamd64)
  can also return an immutable string or a literal with two to four
  separately backed byte slices. Each backing consumes one token.
* Only a proven exclusive local byte slice or holder field can use
  `b = append(b, ...)` with region growth. Indexing, length, capacity
  and resetting the length with `b = b[:0]` are supported. A new backing
  receives the live prefix before the old slot or mapping is released.
  Shared views, captured owners, copying the holder and self-append
  prevent this optimization. The linker rejects remaining heap paths.
  Capacity growth uses nextslicecap without Go heap class rounding.
* The map prototype accepts local `make(map[uint64]int64)` or
  `make(map[string]int64)` with an
  optional int hint. It supports reads, comma-ok lookups, writes, addition,
  subtraction, increment, decrement, len and delete. One pointer-free
  region contains the header, chain heads and entries. Delete clears an
  entry and returns it to the table's free list. A full table doubles and
  rehashes before retiring the old region. The table retains its high-water
  capacity until cleanup. Hashing is deterministic and is unsuitable for
  adversarial keys. Insertion copies up to 64 bytes per string key
  and panics above that limit. Iteration and sharing remain unsupported.
* Direct `strconv.Itoa` and `strconv.FormatInt` calls and selected methods
  on private zero-value `strings.Builder` and `bytes.Buffer` are available.
  The buffers accept up to 4,096 bytes. See the [strict example](../src/cmd/compile/internal/test/testdata/nogc/standalone/text.go).
* The four-site limit per function includes maps, slice backings and
  string snapshots. These extensions do not apply to ordinary Go or Windows.

```sh
dir=src/cmd/compile/internal/test/testdata/nogc
GOEXPERIMENT=nogc CGO_ENABLED=0 ./bin/go build -tags=nogcstats -o /tmp/limiter "$dir/limiter/main.go"
/tmp/limiter
sh "$dir/audit.sh" --require-no-gc
```

The million-operation trace matched normal Go, including the decision
digest, with and without application inlining. A measured run yielded

```text
1000000 900000 100000 3526 15637535672256569824
collections grows=29 deletes=856474 reused=856473 rehashes=8
nogcstats slots=34 releases=34 mmap=3 hits=2 returns=4 munmap=3 peak=397312 live=0 cached=0
```

The balance counts region capacity on loan and cached mappings after the
final drain. It does not measure total process memory. A second fixture
forces growth through 20,000 distinct keys and checks panic cleanup.

## HTTP on loopback

The [nonblocking HTTP probe](nogc-audit.md#nonblocking-tcp-and-the-http-probe)
serves 16 concurrent connections using epoll on Linux/amd64. It exercises
net/http.StatusText and constants. General net/http serving, TLS and
client transports remain outside the audited subset.

## HTTP request storage and third-party workloads

### Dynamic routes and JSON

For 100,000 mixed GETs on a local [JSON service](../misc/nogc/api/main.go),
median final RSS fell from **235.21 to 7.61 MiB**. Three uninterrupted
runs of one million mixed GETs each matched every wire response from
stock Go. Median final RSS was 7.62 MiB with zero collection traces.
The unmodified http-echo server also matched one million replies while
writing 500,000 checked access records to disk.

**Bounded JSON POSTs now reuse request storage.** On the same API,
100,000 POSTs ended at a median **7.74 MiB**, down from 303.41 MiB in
a rerun of d0dcfd6. All three million-request runs matched every stock
reply and reported zero GC traces. Median final RSS was **7.96 MiB**.
The short POST trials lost 7.17% throughput and p99.9 increased.
The processheap optimization requires plain HTTP/1, bounded input and a
proven private handler. Larger values, errors and unproven handlers can
still grow memory. General net/http remains outside strict nogc.

![RSS during bounded JSON POSTs](nogc-api.svg)

See the [POST analysis](nogc-audit.md#bounded-post-and-json-decoding),
[raw POST trials](nogc-post.csv) and [earlier GET measurements](nogc-audit.md#dynamic-routes-and-json).

### TCP storage reuse

**TCP storage reuse reduced median final RSS from 81.41 to 9.48 MiB**
for one million requests over 100,000 IPv4 connections. Stock Go used
13.20 MiB. A separate run matched all three million responses over
300,000 connections. Some heap allocations remain. The optimization
requires a plain listener and private handlers throughout the connection.
See the [TCP audit](nogc-audit.md#tcp-storage-reuse) and [raw data](nogc-tcp.csv).

![HTTP/1.1 server memory with TCP reuse](nogc-tcp.svg)

### Earlier request storage comparison

Before TCP reuse, with 100,000 TCP connections
serving one million GETs, reusing cleared HTTP/1 request storage between
clients reduced median final RSS from 432.32 to 81.28 MiB. Stock Go used
13.28 MiB. The same updated binary used 7.22 MiB with 16 fixed connections.
See the [turnover audit](nogc-audit.md#http-connection-turnover) and
[raw samples](nogc-churn.csv) for the workload and throughput tradeoffs.

![RSS during one million GETs on 100,000 connections](nogc-churn.svg)

### Earlier persistent connection comparison

**HTTP/1 input and log reuse reduced median final RSS to
7.26 MiB in http-echo.** Across four uninterrupted million-request runs,
all four million replies matched the stock reference and the server
recorded zero collections. The previous roughly 160 bytes of RSS growth
per request disappeared on these two fixed routes. Small residual heap
allocations remain. Keep a memory budget and a finite process lifetime.

| Build at one million requests | Median requests/s | Median p99 µs | Median final RSS MiB |
| --- | ---: | ---: | ---: |
| Go 1.27.5 | 153,804.0 | 434.85 | 13.41 |
| Earlier request arena | 161,738.0 | 326.57 | 1,979.10 |
| Private requests | 156,693.0 | 297.78 | 159.49 |
| Private strings and logging | 158,051.0 | 289.06 | 7.26 |

The [persistent comparison](nogc-audit.md#million-request-comparison-with-string-and-log-reuse)
uses four runs per executable in rotating order. The graph shows the
first matching trial per build. Every point on a line comes from the
same server process.

![RSS during one million requests, before and after string and log reuse](nogc-rss.svg)

### Earlier short runs

The [load driver](../misc/nogc/load/main.go) measured one request and
reply at a time per connection on Linux/amd64. Each result below is the
median of three independent runs of 100,000 operations. Percentiles use
microseconds. The columns are medians of the individual run statistics.
RSS is the server's resident memory at the last sample, before shutdown.
See the [full method and checks](nogc-audit.md#third-party-load-audit)
and [raw samples](nogc-load.csv).

| Workload and build | Clients | Ops/s | p50 µs | p99 µs | p99.9 µs | Final RSS | GC cycles |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| http-echo, stock Go 1.27.5 | 16 | 135,267 | 94.220 | 498.287 | 1,381.651 | 13.21 MiB | 84 |
| http-echo, processheap before changes | 16 | 158,477 | 86.129 | 307.208 | 897.423 | 248.49 MiB | 0 |
| http-echo, processheap with local byte sites | 16 | 152,925 | 85.056 | 312.831 | 695.893 | 248.00 MiB | 0 |
| http-echo, processheap with request arena | 16 | 167,288 | 80.340 | 293.648 | 788.265 | 204.85 MiB | 0 |
| http-echo, stock Go 1.27.5 replay | 16 | 146,688 | 88.641 | 500.094 | 1,275.391 | 12.92 MiB | 83 |
| http-echo, processheap with private requests | 16 | 158,719 | 89.362 | 283.453 | 771.560 | 22.54 MiB | 0 |
| routefilter using tidwall/match, strict nogc | 4 | 123,330 | 28.162 | 93.690 | 251.210 | 236 KiB | 0 |

These short trials predate the string and log changes. They include
both client and server overhead. The routefilter protocol, payloads and
concurrency differ from HTTP.

### Which storage can be reused

- On Linux/amd64, processheap now enables stack and OS region lowering
  for eligible application code. The compiler shares at most four
  cleanup tokens per function across selected sites, with one distinct
  token per site. Dynamic non-escaping byte slices take priority over
  non-escaping byte-to-string copies. These copies must preserve Go
  snapshot semantics if the caller changes the original bytes.
- During an HTTP/1.x handler and response flush, the serving goroutine
  can borrow from a lazy 64 KiB region. Each loan is eight-byte aligned.
  A site can reuse its own space after its previous result dies.
  Oversized or excess loans use the existing function-scoped allocator.
  A child goroutine never inherits the region. The extra state costs
  64 bytes per goroutine in processheap, including non-HTTP goroutines.
- The same region now serves units of work outside net/http. net/rpc
  runs each call as one unit of work. Other loops, such as WebSocket
  readers and queue consumers, wrap each message in
  [`scope.Run`](../src/scope/doc.go). The package exists only under
  hybridgc and processheap, and the region itself only on Linux/amd64.
  A nested call joins the outer unit of work. A panic ends the unit
  after every loan has been dropped. The
  [scope check](../src/cmd/compile/internal/test/testdata/nogc/scope/main.go)
  runs 10,000 messages and 10,000 RPC calls with 20,000 loans each
  and no spills, under GOGC=10 with checkmark enabled. Typed request
  slots and the ownership proofs for handler state remain specific to
  net/http.
- A separate typed pool holds a private response header snapshot for
  up to eight keys and sixteen values. Larger copies take the ordinary
  path.
- A [compiler proof](nogc-audit.md#http1-request-ownership) lets the
  HTTP/1 server reuse a typed Request, URL, response, two header maps
  and small value slices on the same keep-alive connection. The server
  checks the exact HandlerFunc after route selection. Unknown calls,
  retained maps, slices or pointers, asynchronous uses and unproven
  middleware keep process-lifetime storage. HTTP/2 stays on its existing
  path.
- A second proof allows input bytes to be reused in a 1 KiB buffer.
  The server detaches the buffer before invoking a handler that could
  retain a string. Direct scalar formatting can use stack boxes, a
  64-byte timestamp and a 512-byte file log buffer. The
  [lifetime rules](nogc-audit.md#reusing-http-input-strings-and-logging-arguments)
  describe the fallback paths.
- In the instrumented run, 16 connections reused typed and input storage
  999,984 times across 1,000,000 private completions. All used private
  header snapshots. There were zero general byte loans. The runtime
  reported 1,991 cumulative heap allocations including startup, down
  from 9,001,937. The [retention tests](../src/net/http/requestslots_linux_amd64_test.go)
  check that saved data survives changes in subsequent requests.

## Next milestone

The [standalone packet audit](nogc-audit.md) now passes on Linux/amd64.
Keep both its normal and standalone controls in regression testing.
The [mapping audit](nogc-audit.md#mapping-accounting-and-faults) now checks
the balances on normal and panic exits. Simple byte constructors can
[return a view](nogc-audit.md#returning-a-byte-slice-on-linuxamd64) to
their direct caller. The [bounded channel example](nogc-audit.md#bounded-channel-ownership-on-linuxamd64)
moves byte buffers from one producer to one to four cooperative workers
running the same consumer on a single thread.
The [worker echo server](nogc-audit.md#cooperative-network-io-on-linuxamd64)
now parks individual handlers on epoll and closes their connections on
return. In processheap, quantify fallback growth for malformed requests,
chunked uploads and larger JSON values before extending body reuse.
Compare TLS and plaintext separately.
