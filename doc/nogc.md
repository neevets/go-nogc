# go-nogc compiler experiments

The first target is a packet handler whose temporary byte slices can stay
on the stack without changing Go syntax. The current branch keeps the stock
runtime. It has no whole-program GC-free mode.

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
./bin/go version
./bin/go tool compile -d help | grep nogc
./bin/go tool compile -o /dev/null -d=nogcreport test/nogc_report.go
./bin/go tool compile -o /dev/null -d=nogcreport,nogcstack test/nogc_stack.go
```

Use a fresh build cache when switching compiler revisions. In an application
use this fork's `go` command with `build -gcflags='-d=nogcstack,nogcreport' .`
to apply both switches to the selected package.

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
A plain `make([]byte, size)` with no known bound still takes the usual Go path.
Returning `header` also keeps the ordinary escape behavior.

- The new buffers share a 4,096-byte budget per function, subject to the
  compiler's implicit stack size limit. Padding and other locals are extra.
- The existing capacity guard and panic paths remain. Each new buffer is
  cleared up to its requested capacity, including bytes beyond its length.
- Runtime compilation, `//go:nosplit` functions and `-N` skip this optimization.
  Larger frames can still increase stack growth costs in deeply nested calls.

## Verification

```sh
./bin/go test -count=1 -short cmd/compile/...
./bin/go test -count=1 cmd/internal/testdir -run='^Test$/^(nogc_|escape|makeslice|append).*go$'
file=src/cmd/compile/internal/test/nogc_test.go
./bin/go test -count=1 -race -gcflags=-d=nogcstack "$file"
./bin/go build -gcflags=all=-d=nogcstack std
./bin/go test -count=1 -short -gcflags=all=-d=nogcstack bytes strings slices bufio encoding/binary encoding/json net/http
GOMAXPROCS=1 ./bin/go run -gcflags=-d=nogcstack src/cmd/compile/internal/test/testdata/nogc/stress.go
```

The stress program checks ten million buffers after warm-up. In one run all
zeroing checks passed. The first million operations recorded one process-wide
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
For the unbounded 1,500-byte control both default Go and the fork allocated
1,536 bytes per operation. These timings describe one synthetic workload.

## Next milestone

Track lifetimes for local buffers with no compile-time bound. Before enabling
reclamation, cover aliases across calls, loop iterations, deferred functions
and panics. A GC-free executable will also require accounting for allocations
in the runtime, indirect calls and all linked dependencies.
