# processheap: a Go heap that lives until the process exits

`GOEXPERIMENT=processheap` is for short Linux/amd64 jobs with a known memory budget, like one compiler run

The collector never runs, and the operating system takes all the memory back when the process exits

## When not to use it

**Do not use it for a service that runs for a long time**

- Memory nobody uses anymore is never freed, so it keeps adding up
- Finalizers and cleanup callbacks never run, so close files and connections yourself
- GOGC and GOMEMLIMIT do nothing here, so set a memory limit from outside and lower build parallelism for big packages
- If memory runs out the program can stop

## HTTP request memory

The [request arena](nogc.md#http-request-storage-and-third-party-workloads) reuses parsed requests, private strings and simple log arguments, which keeps memory low on HTTP/1 servers

| Test | Before | After |
| --- | ---: | ---: |
| [1M requests, 16 fixed connections](nogc-audit.md#million-request-comparison-with-string-and-log-reuse) | 159.49 MiB | 7.26 MiB |
| [1M requests, 100,000 connections, idle slot reuse](nogc-audit.md#http-connection-turnover) | 432.32 MiB | 81.28 MiB |
| [Same test, closed connection reuse](nogc-audit.md#tcp-reuse-under-load) | 81.41 MiB | 9.48 MiB |

One handler the compiler cannot prove keeps its connection out of reuse, and memory can still grow without limit

## Choose a target

| Target | What runs | Heap |
| --- | --- | --- |
| Normal Go | Standard runtime | Normal garbage collector |
| `GOEXPERIMENT=nogc` | [Standalone audit](nogc-audit.md), few imports, one thread | Fixed stacks and regions that are handed back |
| `GOEXPERIMENT=processheap` | Normal goroutines, growing stacks, init code and imports | Kept until the process exits |

- Use one experiment at a time
- processheap links internally with cgo off, and the compiler adds no write barriers
- The runtime keeps allocator accounting, stack maps and GC metadata, but the linker rejects mark workers, mark termination and sweep code
- The collector, background sweeper and forced GC helper never start, `runtime.GC` returns right away and the debug setters report GC off with no memory limit
- Because the normal scheduler stays, code with interfaces, channels and package init runs unchanged, apart from the lifetime rules above

## Build and verify

Start from the [normal bootstrap](nogc.md#build-and-try-it), keep that toolchain for the audit and run this from the fork root

```sh
dir=src/cmd/compile/internal/test/testdata/nogc
export CGO_ENABLED=0 GOTOOLCHAIN=local
sh "$dir/processheap.sh"
sh "$dir/compatibility.sh"
sh "$dir/audit.sh" --require-no-gc
```

What [processheap.sh](../src/cmd/compile/internal/test/testdata/nogc/processheap.sh) checks

- It builds the Go tools with processheap and then rebuilds all 230 packages under cmd/compile with them
- The first and second compilers must match byte for byte
- The second compiler builds a [net/http app](../src/cmd/compile/internal/test/testdata/nogc/processheap/main.go) where 8 clients send 1,000 requests to a real server
- Every path, status and response is checked, and with GOGC=1, GOMEMLIMIT=2MiB, `runtime.GC` and `debug.FreeOSMemory` it saw zero GC cycles

To keep the built tools, pass a new directory, then use that toolchain and set GOEXPERIMENT for each program, where empty means normal Go with the collector

```sh
sh "$dir/processheap.sh" "$HOME/go-processheap"
unset GOROOT
export CGO_ENABLED=0 GOTOOLCHAIN=local
fork="$HOME/go-processheap/bin/go"
"$fork" version
GOEXPERIMENT=processheap "$fork" run "$dir/processheap/main.go"
GOEXPERIMENT=nogc "$fork" run "$dir/packet/main.go"
```

## Compatibility

[compatibility.sh](../src/cmd/compile/internal/test/testdata/nogc/compatibility.sh) runs every top-level `// run` test from upstream Go with a 2,500,000 KiB memory limit and 45 s of CPU per program

| Target | Passed | Failed | Pass rate |
| --- | ---: | ---: | ---: |
| Normal | 144 | 0 | 100.0% |
| processheap | 136 | 8 | 94.4% |
| nogc | 23 | 121 | 16.0% |

- This is a sample of programs, not a measure of how much of Go works
- The 8 processheap failures are deferfin, gc2, heapsampling, init1, mallocfin, stackobj, stackobj3 and tinyfin, and they test finalizers, liveness or heap size
- In short net/http tests processheap passes 621 of 624, and normal Go passes all 624
- The 3 failures wait for the collector: TestTransportPersistConnLeakNeverIdle, TestTransportPersistConnContextLeakMaxConnsPerHost and TestTransportGCRequest, which times out

Both commands below are expected to fail until those lifetime issues are fixed

```sh
export GOEXPERIMENT=processheap CGO_ENABLED=0 GOTOOLCHAIN=local
./bin/go test -count=1 -short -timeout=90s -skip '^TestTransportGCRequest$' net/http
./bin/go test -count=1 -short -timeout=10s -run '^TestTransportGCRequest$' net/http
```
