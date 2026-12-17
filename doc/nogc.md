# go-nogc compiler experiments

The first target is a packet handler that reuses local byte buffers without
changing Go syntax. Programs built with this fork still include the GC.
The dynamic reuse experiment adds two runtime helpers.

## Build and try it

The base is [Go 1.27.5](https://github.com/golang/go/commit/f5502b774a978526436e7e00b1ddcdd37467d183).
The reference build used Go 1.26.12 as the bootstrap compiler on Linux/amd64.
Run these commands from the root of the `exp/nogc` checkout with a compatible
Go compiler on your path.

```sh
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
application module, enable all three flags for the selected package with
the following command.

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

1. The compiler considers up to four eligible `make` sites per function.
   Each needs a non-escaping backing store. Each gets an independent token
   on the stack. The usual small-slice path still handles up to 32 bytes
   with the default compiler settings.
2. On the slow path the runtime searches 16 process-wide blocks of 64 KiB.
   Requests up to 2,048 bytes take one of 32 chunks in a block. Larger
   requests need a whole empty block. An atomic mask enforces exclusive
   ownership. The runtime clears the entire requested capacity before each
   use. The same site can reuse the storage in a loop under the same
   lifetime rule that permits a stack temporary. A request that outgrows a
   chunk releases it before trying to acquire a block.
3. The compiler registers a deferred release before user defers. It therefore
   runs after them on return, panic or `runtime.Goexit`. No slot is acquired
   when a branch skips the allocation, but the cleanup still has a cost.
4. Requests above 65,536 bytes and unsuccessful searches use the ordinary
   allocator. Each search attempts at most one claim per block. It can fail
   under contention even with free space. Invalid lengths and capacities
   keep Go's checks. Returning a slice or a view keeps the ordinary escape
   behavior.

The buffers reserve 1 MiB of static space when linked, plus bookkeeping.
This storage is outside the heap counters. At most 512 small buffers or 16
whole blocks fit. With mixed sizes, one live chunk in each block can prevent
any whole-block allocation. A function can hold storage until it exits. A
zero-allocation benchmark cannot establish the absence of a collector.

The compiler skips functions with tail calls or stack-to-heap slice
promotion, runtime code, wrappers, `//go:nosplit`, `-N`, ASan and MSan.
Eligible functions use ordinary byte-slice growth instead of the no-alias
helper that can eagerly free a backing array. An `append` that grows beyond
capacity can still allocate. The report includes possible allocation via
`runtime.nogcRegionSlice` and may show the hidden cleanup as an indirect call.

## Verification

```sh
./bin/go test -count=1 -short cmd/compile/...
./bin/go test -count=1 cmd/internal/testdir -run='^Test$/^(nogc_|escape|makeslice|append).*go$'
file=src/cmd/compile/internal/test/nogc_test.go
./bin/go test -count=1 -race -gcflags=-d=nogcregion,nogcstack "$file" src/cmd/compile/internal/test/nogcregion_test.go
./bin/go build -gcflags=all=-d=nogcregion,nogcstack std
./bin/go test -count=1 -short -gcflags=all=-d=nogcregion,nogcstack bytes strings slices bufio encoding/binary encoding/json net/http
./bin/go run -gcflags=-d=nogcregion test/nogc_region.go
stress=src/cmd/compile/internal/test/testdata/nogc/stress.go
GOMAXPROCS=1 ./bin/go run -gcflags=-d=nogcstack "$stress"
GOMAXPROCS=1 ./bin/go run -gcflags=-d=nogcregion,nogcstack "$stress" -dynamic
```

The dynamic stress test passes lengths from 0 to 2,047 across a non-inlined
function boundary. In one run all ten million zeroing checks passed after
warm-up. The first million operations recorded one process-wide
allocation of 16 bytes. The next nine batches recorded zero allocations.
Heap and stack usage stayed flat at the sample points. The runtime performed
zero collections during measurement. It still linked and enabled the GC.

## Packet microbenchmark

Run five samples per configuration. An unmodified Go 1.27.5 compiler can
also run the first two commands after the file assignment.

```sh
file=src/cmd/compile/internal/test/nogc_test.go
./bin/go test -cpu=1 -count=5 -bench=NoGCPacket -benchtime=120ms "$file"
./bin/go test -cpu=1 -count=5 -bench=NoGCPacket -benchtime=120ms -gcflags=-d=variablemakethreshold=2047 "$file"
./bin/go test -cpu=1 -count=5 -bench=NoGCPacket -benchtime=120ms -gcflags=-d=nogcstack "$file"
```

Median nanoseconds per operation on a shared Linux/amd64 AMD EPYC 9V45 host.
The first three columns use the same bounded function. The last column uses
an explicit buffer allocated once and cleared for each operation. Each cell
shows time followed by heap allocations per operation.

| Bytes | Go 1.27.5 | Go with 2,047-byte threshold | Fork with nogcstack | Go with manual reuse |
| ---: | ---: | ---: | ---: | ---: |
| 32 | 1.39 / 0 | 16.73 / 0 | 2.26 / 0 | 2.16 / 0 |
| 33 | 15.43 / 1 | 16.37 / 0 | 2.38 / 0 | 2.63 / 0 |
| 1,500 | 117.30 / 1 | 15.97 / 0 | 10.51 / 0 | 7.81 / 0 |

At 1,500 bytes the bounded case went from 1,536 heap bytes per operation
to zero. Manual reuse was faster. At 32 bytes the default compiler won.
For the unbounded 1,500-byte control, default Go and the fork with only
`nogcstack` allocated 1,536 bytes per operation. These timings describe one
synthetic workload.

### Dynamic capacity results

The following run uses the `dynamic` case of the same benchmark. The caller
passes the length to a non-inlined function without a mask. Each cell gives
median ns/op and heap allocations/op across five samples on the same host.
Run the first two benchmark commands above and the following command.

```sh
./bin/go test -cpu=1 -count=5 -bench=NoGCPacket -benchtime=120ms -gcflags=-d=nogcregion,nogcstack "$file"
```

| Bytes | Go 1.27.5 | Go with 2,047-byte threshold | Fork with both flags | Go with manual reuse |
| ---: | ---: | ---: | ---: | ---: |
| 32 | 1.22 / 0 | 16.23 / 0 | 3.01 / 0 | 2.07 / 0 |
| 33 | 14.29 / 1 | 16.18 / 0 | 15.19 / 0 | 2.42 / 0 |
| 1,500 | 111.40 / 1 | 16.01 / 0 | 21.68 / 0 | 7.32 / 0 |

For 1,500 bytes the dynamic experiment avoided 1,536 heap bytes per call.
Both manual reuse and increasing the ordinary compiler's stack threshold
were faster here. Default Go won at both 32 and 33 bytes. Even when the
small-slice path succeeds, the function still pays for cleanup.

### Contention and simultaneous use

The parallel benchmark uses a dynamic 1,500-byte packet per operation.
The pressure benchmark holds all buffers in a batch live at once using
channels. Run each command again without the compiler flags for the
ordinary allocation path.

```sh
tests=src/cmd/compile/internal/test
./bin/go test -cpu=1,4,8 -count=5 -run='^$' -bench=NoGCParallel -benchtime=120ms -gcflags=-d=nogcregion,nogcstack "$tests/nogc_test.go" "$tests/nogcparallel_test.go"
./bin/go test -cpu=8 -count=5 -run='^$' -bench=NoGCPressure -benchtime=120ms -gcflags=-d=nogcregion,nogcstack "$tests/nogcregion_test.go"
```

Parallel results give median wall time in nanoseconds divided by the total
number of operations across all workers. They measure aggregate throughput.
Individual packet latency requires separate measurement.

| Workers | Go 1.27.5 | Fork with both flags | Go with manual reuse |
| ---: | ---: | ---: | ---: |
| 1 | 116.10 | 20.84 | 9.16 |
| 4 | 523.20 | 5.36 | 2.49 |
| 8 | 461.40 | 3.14 | 1.39 |

Under pressure, each cell below gives median microseconds per batch and
heap allocations per batch over five runs. The middle column of results
uses the earlier [whole-block implementation](https://github.com/neevets/go-nogc/commit/11c07d29ff1aa96f6ff7f6f8517f238867076594).
The measurements include scheduling and channel synchronization on a
shared host. Small timing differences can be noise.

| Live buffers | Go 1.27.5 | Whole blocks only | With 2 KiB chunks |
| ---: | ---: | ---: | ---: |
| 8 | 8.64 / 8 | 6.53 / 0 | 9.29 / 0 |
| 16 | 13.79 / 16 | 13.08 / 0 | 12.97 / 0 |
| 17 | 15.33 / 17 | 14.64 / 1 | 13.41 / 0 |
| 32 | 29.23 / 32 | 27.22 / 16 | 18.08 / 0 |
| 48 | 38.71 / 48 | 46.28 / 32 | 26.63 / 0 |

The recursive test in `test/nogc_region.go` checks exhaustion without
concurrent scheduling. The 513th live 2,048-byte buffer or the 17th live
2,049-byte buffer uses the heap. It also checks that all slots are reusable
after panic recovery and goroutine exit.

## Next milestone

Make possible heap fallback visible at each affected allocation site and
measure mixed-size workloads. A GC-free executable will also require
accounting for allocations in the runtime, indirect calls and all linked
dependencies.
