# A Go compiler with a process-lifetime heap

`GOEXPERIMENT=processheap` targets finite, memory-budgeted Linux/amd64
commands such as a compiler invocation. The operating system recovers
the heap when the process exits. Each package compilation runs in a
separate process. The driver, compiler and linker can therefore have
different peaks. Concurrent compilers increase the total memory needed.

**Do not use this experiment for a persistent service.** Unreachable
heap objects accumulate. Finalizers and cleanup callbacks triggered by
collection do not run. Close files, network connections and other system
resources explicitly. Neither GOGC nor GOMEMLIMIT provides a safety
limit here. Apply an external memory budget and reduce build parallelism
for large packages. Allocation failure can terminate a command.

The [HTTP/1.x request arena](nogc.md#http-request-storage-and-third-party-workloads)
also reuses parsed requests, private strings and simple log arguments.
In the [million-request comparison](nogc-audit.md#million-request-comparison-with-string-and-log-reuse)
http-echo reached a median final RSS of 7.26 MiB on two fixed routes.
The [turnover test](nogc-audit.md#http-connection-turnover) used
100,000 TCP connections for the same request count. Reusing up to 64
idle request slots per server reduced final RSS from 432.32 to 81.28 MiB.
The [TCP storage comparison](nogc-audit.md#tcp-reuse-under-load)
replayed the test with a median of 9.48 MiB after reusing closed
connection storage. A single unproven handler prevents reuse of that
connection. Unbounded growth remains possible.

## Choose a target

| Target | Scheduler and imports | Heap lifetime |
| --- | --- | --- |
| Ordinary Go | Standard runtime | Standard garbage collector |
| `GOEXPERIMENT=nogc` | [Standalone audit](nogc-audit.md), restricted imports, one thread | Bounded stacks and explicit region returns |
| `GOEXPERIMENT=processheap` | Standard goroutines, growing stacks, dynamic initialization and ordinary imports | Go heap retained to process exit |

The experiments are mutually exclusive. ProcessHeap uses internal
executable linking with cgo disabled. Its compiler disables automatic
write barrier insertion. The runtime keeps allocator accounting, stack
maps, the writeBarrier flag and GC-related support data. The linker
checks the matching runtime and rejects reachable collector workers,
mark termination and sweep entry points. This target does not meet the
standalone rule excluding the Go heap and GC-related symbols.

The runtime never enables the collector, starts the background sweeper,
starts the forced-GC helper or dispatches mark workers. The trigger test
is constant false. Forced GC returns without waiting for a future cycle.
The debug setters report a disabled collector and an unlimited soft
memory limit. Keeping the ordinary scheduler allows code that uses
interfaces, channels and package initialization to run unchanged, subject
to the lifetime differences above.

## Build and verify

Start with the [ordinary bootstrap](nogc.md#build-and-try-it). Keep that
toolchain for auditing. Run the following from the fork root.

```sh
dir=src/cmd/compile/internal/test/testdata/nogc
export CGO_ENABLED=0 GOTOOLCHAIN=local
sh "$dir/processheap.sh"
sh "$dir/compatibility.sh"
sh "$dir/audit.sh" --require-no-gc
```

The [self-build check](../src/cmd/compile/internal/test/testdata/nogc/processheap.sh)
builds matching Go tools, then uses their driver, assembler, compiler,
profile preprocessor and linker with a forced rebuild. It records each
compiler invocation. The list must match every package in the dependency
graph of cmd/compile except the compiler intrinsic package unsafe. The
first and second compiler executables must match byte for byte. On this
revision the check covered 230 packages.

The second compiler builds a [net/http application](../src/cmd/compile/internal/test/testdata/nogc/processheap/main.go)
from source. Eight clients issue 1,000 loopback requests to an actual
http.Server with a ServeMux. The probe checks every path, status, response
and the shutdown result. With GOGC=1, GOMEMLIMIT=2MiB, debug setter calls,
runtime.GC and debug.FreeOSMemory, it observed zero automatic and forced
cycles. The probe deliberately drops 16 MiB before the requests. Its
reported HeapAlloc includes those allocations and varies between runs.

To keep the resulting tools, provide a new directory. This also rebuilds
the driver and supporting commands with the second compiler. It compares
the driver, assembler, linker and profile preprocessor with their original
binaries, then runs the HTTP and standalone packet probes using the staged
GOROOT. The installed subset includes go, gofmt, compile, asm, link,
preprofile and vet, the standard sources, headers and data files. Run
the audit scripts from the original checkout.

```sh
sh "$dir/processheap.sh" "$HOME/go-processheap"
unset GOROOT
export CGO_ENABLED=0 GOTOOLCHAIN=local
fork="$HOME/go-processheap/bin/go"
"$fork" version
GOEXPERIMENT=processheap "$fork" run "$dir/processheap/main.go"
GOEXPERIMENT=nogc "$fork" run "$dir/packet/main.go"
```

The version string identifies the tools. Set GOEXPERIMENT explicitly when
choosing the target for each application. An empty setting builds an
ordinary application with collection enabled.

## Reproducible compatibility sample

The [comparison](../src/cmd/compile/internal/test/testdata/nogc/compatibility.sh)
uses the upstream cmd/internal/testdir runner and its output checks.
It selects all top-level test/*.go files whose first line is exactly
`// run` before running any target. The runner skipped the same AIX-only
file on all three Linux builds. No failed test was removed. Each child
inherits a 2,500,000 KiB virtual memory limit and a 45 second CPU limit.

| Target | Passed | Failed | Passed among 144 active tests |
| --- | ---: | ---: | ---: |
| Ordinary | 144 | 0 | 100.0% |
| processheap | 136 | 8 | 94.4% |
| nogc | 23 | 121 | 16.0% |

These numbers describe a sample of executable programs. They do not
measure the fraction of the Go language, standard library or third-party
packages supported. The sample excludes subdirectories and other recipes.
The processheap failures were deferfin, gc2, heapsampling, init1, mallocfin,
stackobj, stackobj3 and tinyfin. They exercise finalization, liveness or
heap behavior. The sampling test exhausted the imposed budget.

In an additional short net/http run, 621 top-level tests passed and
eight were skipped. TestTransportPersistConnLeakNeverIdle and
TestTransportPersistConnContextLeakMaxConnsPerHost failed their collection
checks. TestTransportGCRequest timed out waiting for cleanup. It was
rerun separately so that the other results could be counted. Ordinary
Go passed all 624 active tests. Both processheap commands below are
expected to exit unsuccessfully until the lifetime issues are resolved.

```sh
export GOEXPERIMENT=processheap CGO_ENABLED=0 GOTOOLCHAIN=local
./bin/go test -count=1 -short -timeout=90s -skip '^TestTransportGCRequest$' net/http
./bin/go test -count=1 -short -timeout=10s -run '^TestTransportGCRequest$' net/http
```
