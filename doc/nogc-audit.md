# Packet binary audit on Linux/amd64

The [packet program](../src/cmd/compile/internal/test/testdata/nogc/packet/main.go)
has no imports. It is compiled with `-d=nogcstack,nogcregion=2,nogcstrict=2`.
The Go runtime starts the collector before the program runs. This build
cannot claim to be GC-free.

## Reproduce the audit

Build the [fork](nogc.md) and run from its root.

```sh
audit=src/cmd/compile/internal/test/testdata/nogc/audit.sh
sh "$audit"
sh "$audit" --require-no-gc
```

The first command must pass. It checks that compilation rejects both
`fmt` and `unsafe` for the expected reason. It builds and runs eleven packet
sizes from 0 to 131,073 bytes, compares each checksum against a closed-form
sum, and inspects the final executable. The last command must currently
exit with status 1 and print `collector still linked`. Ordinary compile,
execution and disassembly errors also fail the script. Read its output.

The program parses a decimal string at run time. The audit sets it at link
time with `-X`, avoiding the `os` package. This is a finite probe, not a
command-line interface. For a single size use these commands.

```sh
file=src/cmd/compile/internal/test/testdata/nogc/packet/main.go
out=$(mktemp -d)
CGO_ENABLED=0 ./bin/go build -gcflags=-d=nogcstack,nogcregion=2,nogcstrict=2 \
    -ldflags=-X=main.size=1500 -o "$out/packet" "$file"
"$out/packet"  # 187290
./bin/go tool nm "$out/packet" | grep -E 'runtime\.(gcStart|gcBgMarkWorker|bgsweep|sweepone|writeBarrier)$'
./bin/go tool objdump -s '^main\.packet$|^runtime\.(schedinit|main|gcenable|nogcRegionSliceOS)$' "$out/packet"
```

## What the linked code does

These are observations from Go 1.27.5 on Linux/amd64, with cgo disabled.
The script prints the concrete source positions and call targets.

| Code | Evidence in the binary | Consequence |
| --- | --- | --- |
| [runtime.rt0_go](../src/runtime/asm_amd64.s) | Calls `schedinit`, `newproc` and `mstart` | Scheduler state exists before application code. |
| [runtime.schedinit](../src/runtime/proc.go) | Calls `mallocinit` and `gcinit`. The inlined initialization code also calls `makeslice` and write barriers. | Startup needs a separate allocation strategy. |
| [runtime.gcinit](../src/runtime/mgc.go) | Initializes the pacer, sweep state, mark queues and locks. | The linked binary contains collector state even for an import-free package. |
| [runtime.main](../src/runtime/proc.go) | Calls `gcenable`, then `makechan`. | Avoiding heap allocation inside the packet loop cannot remove startup allocations. |
| [runtime.gcenable](../src/runtime/mgc.go) | Calls `makechan`, `newobject`, `gcWriteBarrier1` and `newproc`. Starts sweeping and scavenging before enabling GC. | The process has background GC services. |
| `main.packet` | Calls `nogcRegionSliceOS`. The direct allocation path reaches `sysAlloc` without a direct `makeslice` or `mallocgc` call. | The packet backing store can avoid the Go heap. The indirect cleanup, `deferreturn` and stack growth are still reachable. |
| [runtime.sysAlloc](../src/runtime/mem.go) | Accounts memory in `memstats.other_sys` and `gcController.mappedReady`. | OS mappings still depend on runtime accounting. |

The symbol table also contains `gcStart`, `gcBgMarkWorker`, `gcMarkDone`,
`bgsweep`, `sweepone` and `writeBarrier`. Presence proves this executable
contains the collector. It does not show how many cycles ran. Conversely,
zero measured cycles or a short symbol denylist cannot prove absence.

## Steps to a standalone target

1. **Separate the build mode.** Add a Linux/amd64 target mode and distinct
   cache identity in [buildcfg](../src/internal/buildcfg/exp.go). The parser
   currently treats `no` as a negation prefix. Test the exact spelling
   `GOEXPERIMENT=nogc`, default builds and `GOEXPERIMENT=none` separately.
   Keep the host toolchain on normal Go. Fail unsupported targets early.
2. **Replace startup first.** Start one thread with bounded bootstrap
   storage, a defined stack limit and explicit exit. Parse a run-time packet
   size without `os`. Account for argument storage, stack overflow, page
   mappings and cleanup. Reject unsupported goroutines, runtime initializers,
   reflection, cgo, finalizers and arbitrary assembly until audited.
3. **Isolate allocation.** Separate the mapping backend from GC controller
   counters. Use pointer-free accounting, explicit size limits and a defined
   failure path. Keep deterministic release on normal and exceptional exits.
   Preserve stack maps wherever stacks can move. Audit panic formatting and
   the implicit calls introduced by `defer`.
4. **Prove reachability before disabling barriers.** Extend the
   [linker traversal](../src/cmd/link/internal/ld/deadcode.go) to record
   initialization roots, direct calls, wrappers, interface targets, closures,
   indirect calls and assembly edges. Reject unclassified edges with a path
   back to the root. Exclude the collector and the
   [write-barrier pass](../src/cmd/compile/internal/ssa/writebarrier.go)
   only in the verified target. Turning off barriers in the ordinary runtime
   can corrupt live data.
5. **Require positive and negative evidence.** Inspect the unstripped
   binary, enforce the linker proof, and run the packet checksum and
   exhaustion tests over a long interval. Instrument new mappings, live
   bytes and releases. Reject a dependency that allocates, an escaping
   view, unclassified indirect calls and collector references. Keep the
   current failing collector check as a regression test for normal Go.

`GOEXPERIMENT=nogc` is a proposed interface. This branch implements the
audit and package-level checks. It does not provide that build mode yet.
