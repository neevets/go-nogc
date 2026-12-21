# go-nogc compiler experiments

There are three profiles and you use one at a time, so leave GOEXPERIMENT empty while you build the toolchain

- [hybridgc](nogc-audit.md#hybrid-gc-targets) is the place to start for services: the compiler reuses memory it can prove is private and the normal collector handles the rest
- [processheap](processheap.md) keeps the Go heap until the process exits, so only use it for short jobs with a known memory budget
- nogc builds small Linux/amd64 programs with no collector and few imports, checked by the [standalone audit](nogc-audit.md)

You can also turn on the buffer reuse flags for a single package and keep the normal Go runtime, as shown below

## Build and try it

The base is [Go 1.27.5](https://github.com/golang/go/commit/f5502b774a978526436e7e00b1ddcdd37467d183), and we bootstrapped with Go 1.26.12 on Linux/amd64

Run this from the root of the `exp/nogc` checkout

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

Use a fresh build cache when you switch compiler versions, and inside your own module turn the flags on like this

```sh
"$FORK_GO" build -gcflags='-d=nogcstack,nogcregion,nogcreport' .
```

## What changes

**`-d=nogcreport`** tells you, for each byte slice made with `make`, whether it can end up on the Go heap and why

- Returned views, interior pointers, escaping closures and channel sends can keep a buffer alive
- A quiet report does not prove the package or its dependencies never allocate

**`-d=nogcstack`** lets small byte buffers with a known upper size live on the stack

```go
func packet(size int) byte {
    n := size & 2047
    b := make([]byte, n)
    header := b[:4]
    b[0] = 7
    return header[0] + b[n-1]
}
```

- Here the mask means the buffer is at most 2,047 bytes, so on amd64 there is no call to `runtime.makeslice`
- It understands a uint8 size, a constant mask and a constant limit in `min`
- All new buffers in one function share 4,096 bytes of stack, and each one is cleared up to its capacity
- Bounds checks and panics stay the same
- The runtime, `//go:nosplit` functions and `-N` builds skip it

### Dynamic byte slices

**`-d=nogcregion`** handles local byte slices whose size is only known at run time

```go
func packet(n int) byte {
    b := make([]byte, n)
    header := b[:4]
    b[0] = 7
    return header[0] + b[n-1]
}
```

- Up to four sites per function can use it, each with its own small token on the stack
- Small sizes up to 64 bytes go on the stack, and the cleanup runs last on return, panic or `runtime.Goexit`
- Bigger ones come from a 1 MiB static pool: 256 chunks of 2 KiB, plus 8 blocks for sizes from 2,049 to 65,536 bytes
- The two size classes are separate so small buffers can never block a large one, but spare room in one class cannot serve the other
- Each block is guarded by an atomic mask, and a search can miss under heavy contention

### When the pool is full

| Flag | Above 64 KiB or no free slot |
| --- | --- |
| `-d=nogcregion` | Falls back to normal `runtime.makeslice` |
| `-d=nogcregion=2` | Uses a zeroed OS mapping, Linux/amd64 only, and fails hard if mapping fails |

- In OS mode a loop can reuse the same mapping until the function returns
- Freed mappings go to small free lists of 4, 64 and 128 KiB that keep at most 784 KiB, and the rest is unmapped
- Only pointer-free bytes qualify, and this memory does not show in `HeapAlloc` or `allocs/op`
- The race detector cannot fully cover raw mappings, so lifetime and races need their own tests
- Escaping slices, returned views and `append` past capacity still use normal Go allocation

### Diagnostics and rejection

- `-d=nogcreport` prints file, line and column for every byte slice that might hit the heap, with the reason
- `-d=nogcstrict` turns those risks into build errors for the package
- `-d=nogcstrict=2` also rejects imports other than the [reviewed operations](nogc-audit.md#reviewed-standard-library-operations) and checked app packages
- These checks cover byte slice `make` only, not `append`, maps, closures, imports or the whole program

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

Run this on Linux/amd64 with the fork you built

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

For an extra compile and run check, use a fresh cache

```sh
export GOCACHE="$(mktemp -d)"
STOCK_GO=/opt/go1.27.5/bin/go python3 misc/nogc/compilerstress.py
sh src/cmd/compile/internal/test/testdata/nogc/compatibility.sh
```

- [compilerstress.py](../misc/nogc/compilerstress.py) generates 512 functions and checks 17 sizes up to 131,073 bytes, and every profile must give the same checksum three times
- The [compatibility results](nogc-audit.md#go-regression-checks) count compiler and linker rejections as failures
- The static pool test holds 256 small and 8 large buffers at once and saw zero heap allocations in 20 runs in a row
- The dynamic test ran ten million buffers from 0 to 2,047 bytes with zero allocations and zero GC cycles
- The overflow test saw one 16-byte allocation in its first batch only, and we have not found where it comes from

## Packet microbenchmarks

Run the first line with Go 1.27.5, the second with both fork versions and the third with the current fork only

```sh
file=src/cmd/compile/internal/test/nogc_test.go
./bin/go test -cpu=1 -count=7 -run='^$' -bench=NoGCPacket -benchtime=120ms "$file"
./bin/go test -cpu=1 -count=7 -run='^$' -bench=NoGCPacket -benchtime=120ms -gcflags=-d=nogcstack,nogcregion "$file"
./bin/go test -cpu=1 -count=7 -run='^$' -bench=NoGCPacket -benchtime=120ms -gcflags=-d=nogcstack,nogcregion=2 "$file"
```

Median of seven runs on one CPU of a shared AMD EPYC 9V45, shown as ns per op / heap allocations per op, against the [previous fork](https://github.com/neevets/go-nogc/commit/093972cfb29fba51d48630ba872dd858a7329c0a)

| Capacity | Bytes | Go 1.27.5 | Previous fork | Current pool | Current OS mode |
| --- | ---: | ---: | ---: | ---: | ---: |
| Dynamic | 32 | 1.22 / 0 | 3.06 / 0 | 1.71 / 0 | 2.41 / 0 |
| Dynamic | 33 | 14.71 / 1 | 15.76 / 0 | 1.69 / 0 | 1.97 / 0 |
| Dynamic | 1,500 | 119.70 / 1 | 21.75 / 0 | 22.40 / 0 | 20.91 / 0 |
| Bounded | 32 | 1.39 / 0 | 2.14 / 0 | 1.69 / 0 | 1.73 / 0 |
| Bounded | 33 | 14.41 / 1 | 2.19 / 0 | 1.70 / 0 | 1.73 / 0 |
| Bounded | 1,500 | 123.50 / 1 | 10.28 / 0 | 10.59 / 0 | 10.35 / 0 |

- Normal Go still wins at 32 bytes, where it already uses the stack
- From 33 bytes up the fork avoids the heap, and 1,500-byte buffers get 5 to 12 times faster
- Reusing a buffer by hand in normal Go took 7.54 ns at 1,500 bytes
- These are small synthetic tests, not real application speed

### Simultaneous use

```sh
tests=src/cmd/compile/internal/test
./bin/go test -cpu=8 -run='^$' -bench=NoGCPressure/mixed -count=5 -benchtime=120ms -gcflags=-d=nogcregion,nogcstack "$tests/nogcregion_test.go"
./bin/go test -cpu=1,4,8 -run='^$' -bench=NoGCParallel -count=5 -benchtime=120ms -gcflags=-d=nogcregion,nogcstack "$tests/nogc_test.go" "$tests/nogcparallel_test.go"
```

Keeping 40 buffers of 1,500 bytes and 8 of 65,536 bytes alive together gave zero allocations in all five runs

## Local collections on standalone Linux/amd64

With `GOEXPERIMENT=nogc` the [rate limiter example](../src/cmd/compile/internal/test/testdata/nogc/limiter/main.go) keeps a ring of the last 4,096 ticks, a counter per client and a reusable buffer, and denies the fourth attempt in a window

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

- A constructor can return a struct with one byte slice and some numbers, as in the [TCP echo server](nogc-audit.md#blocking-io-on-linuxamd64), and the caller owns the cleanup
- [Constructors](nogc-audit.md#bounded-text-and-string-maps-on-linuxamd64) can also return a string or a struct with two to four byte slices
- `b = append(b, ...)` grows in regions only when the compiler proves the slice is private
- Local `map[uint64]int64` and `map[string]int64` work with reads, writes, `++`, `len` and `delete`, with string keys up to 64 bytes, and iteration and sharing are not supported
- The map hash is fixed, so do not use it with keys an attacker controls
- `strconv.Itoa`, `strconv.FormatInt` and private `strings.Builder` or `bytes.Buffer` up to 4,096 bytes also work, see the [example](../src/cmd/compile/internal/test/testdata/nogc/standalone/text.go)
- Maps, slices and strings share the limit of four sites per function, and none of this applies to normal Go or Windows

```sh
dir=src/cmd/compile/internal/test/testdata/nogc
GOEXPERIMENT=nogc CGO_ENABLED=0 ./bin/go build -tags=nogcstats -o /tmp/limiter "$dir/limiter/main.go"
/tmp/limiter
sh "$dir/audit.sh" --require-no-gc
```

A million operations gave the same result as normal Go, with and without inlining, and every region was handed back

```text
1000000 900000 100000 3526 15637535672256569824
collections grows=29 deletes=856474 reused=856473 rehashes=8
nogcstats slots=34 releases=34 mmap=3 hits=2 returns=4 munmap=3 peak=397312 live=0 cached=0
```

## HTTP on loopback

The [nonblocking HTTP probe](nogc-audit.md#nonblocking-tcp-and-the-http-probe) serves 16 connections at once with epoll on Linux/amd64, while full net/http serving, TLS and clients are still out of scope for nogc

## HTTP request storage and third-party workloads

These results use processheap on Linux/amd64

### Dynamic routes and JSON

- 100,000 mixed GETs on the [JSON service](../misc/nogc/api/main.go) went from **235.21 to 7.61 MiB**
- 100,000 bounded JSON POSTs went from 303.41 to **7.74 MiB**, and one million POSTs ended at **7.96 MiB** with zero GC
- Every response matched normal Go byte for byte
- In exchange short POST runs were 7.17% slower and their slowest requests got slower
- It only works with plain HTTP/1, small bounded bodies and handlers the compiler can prove, and errors or larger values can still grow memory

![RSS during bounded JSON POSTs](nogc-api.svg)

[POST details](nogc-audit.md#bounded-post-and-json-decoding), [raw POST runs](nogc-post.csv) and [earlier GET results](nogc-audit.md#dynamic-routes-and-json)

### TCP storage reuse

- One million requests over 100,000 connections went from **81.41 to 9.48 MiB**, against 13.20 MiB for normal Go
- A longer run of three million responses over 300,000 connections also matched every reply
- It needs a plain listener and handlers the compiler can prove for the whole connection

![HTTP/1.1 server memory with TCP reuse](nogc-tcp.svg)

[TCP details](nogc-audit.md#tcp-storage-reuse) and [raw data](nogc-tcp.csv)

### Earlier request storage comparison

Older results, from before TCP reuse

- One million GETs over 100,000 connections went from 432.32 to 81.28 MiB by reusing request storage between clients
- Normal Go used 13.28 MiB, and the same build used 7.22 MiB with 16 fixed connections

![RSS during one million GETs on 100,000 connections](nogc-churn.svg)

[Turnover details](nogc-audit.md#http-connection-turnover) and [raw samples](nogc-churn.csv)

### Earlier persistent connection comparison

Older results for http-echo on 16 fixed connections, median of four runs of one million requests

| Build | Requests/s | p99 µs | Final RSS MiB |
| --- | ---: | ---: | ---: |
| Go 1.27.5 | 153,804.0 | 434.85 | 13.41 |
| Earlier request arena | 161,738.0 | 326.57 | 1,979.10 |
| Private requests | 156,693.0 | 297.78 | 159.49 |
| Private strings and logging | 158,051.0 | 289.06 | 7.26 |

Reusing input strings and log arguments removed the old growth of about 160 bytes per request on these two routes

![RSS during one million requests, before and after string and log reuse](nogc-rss.svg)

[Details](nogc-audit.md#million-request-comparison-with-string-and-log-reuse)

### Earlier short runs

Older results, median of three runs of 100,000 requests, one request at a time per connection, with the [method](nogc-audit.md#third-party-load-audit) and [raw samples](nogc-load.csv)

| Workload and build | Clients | Ops/s | p50 µs | p99 µs | p99.9 µs | Final RSS | GC cycles |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| http-echo, stock Go 1.27.5 | 16 | 135,267 | 94.220 | 498.287 | 1,381.651 | 13.21 MiB | 84 |
| http-echo, processheap before changes | 16 | 158,477 | 86.129 | 307.208 | 897.423 | 248.49 MiB | 0 |
| http-echo, processheap with local byte sites | 16 | 152,925 | 85.056 | 312.831 | 695.893 | 248.00 MiB | 0 |
| http-echo, processheap with request arena | 16 | 167,288 | 80.340 | 293.648 | 788.265 | 204.85 MiB | 0 |
| http-echo, stock Go 1.27.5 replay | 16 | 146,688 | 88.641 | 500.094 | 1,275.391 | 12.92 MiB | 83 |
| http-echo, processheap with private requests | 16 | 158,719 | 89.362 | 283.453 | 771.560 | 22.54 MiB | 0 |
| routefilter using tidwall/match, strict nogc | 4 | 123,330 | 28.162 | 93.690 | 251.210 | 236 KiB | 0 |

### Which storage can be reused

- Local byte slices and byte to string copies can use stack or OS regions, with at most four cleanup tokens per function
- During an HTTP/1 handler the serving goroutine borrows from a lazy 64 KiB region, child goroutines never inherit it and it costs 64 bytes per goroutine
- The same region works outside net/http: net/rpc runs each call as one unit of work, and other loops such as WebSocket readers and queue consumers wrap each message in [`scope.Run`](../src/scope/doc.go)
- `scope` exists only with hybridgc and processheap, the region only on Linux/amd64, a nested call joins the outer unit and a panic ends it cleanly
- The [scope check](../src/cmd/compile/internal/test/testdata/nogc/scope/main.go) runs 10,000 messages and 10,000 RPC calls with 20,000 loans each and no spills, under GOGC=10 with checkmark
- A typed pool keeps a private copy of response headers for up to 8 keys and 16 values
- A [compiler proof](nogc-audit.md#http1-request-ownership) lets the server reuse the Request, URL, response, header maps and small slices on the same connection, and anything unproven keeps normal storage
- A second proof reuses input bytes in a 1 KiB buffer plus small log and timestamp buffers, following these [rules](nogc-audit.md#reusing-http-input-strings-and-logging-arguments)
- In a counted run of one million requests, storage was reused 999,984 times and heap allocations fell from 9,001,937 to 1,991
- The [retention tests](../src/net/http/requestslots_linux_amd64_test.go) check that saved data survives later requests

## Next milestone

- Done so far: the [standalone audit](nogc-audit.md), [mapping balances](nogc-audit.md#mapping-accounting-and-faults), [returning a byte slice](nogc-audit.md#returning-a-byte-slice-on-linuxamd64), the [bounded channel](nogc-audit.md#bounded-channel-ownership-on-linuxamd64) and the [worker echo server](nogc-audit.md#cooperative-network-io-on-linuxamd64)
- Next in processheap: measure memory growth with bad requests, chunked uploads and bigger JSON before reusing more of the body
- Compare TLS and plain HTTP separately
