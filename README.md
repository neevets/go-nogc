# go-nogc

A fork of [Go 1.27.5](https://github.com/golang/go/commit/f5502b774a978526436e7e00b1ddcdd37467d183)
that reuses memory without new syntax, lifetime annotations or manual frees.
Choose a memory policy when building the application. An unset
`GOEXPERIMENT` keeps the standard collector and leaves these experiments off.

## Choose a profile

| Linux/amd64 target | Collector | What happens when ownership is unclear | Use case |
| --- | --- | --- | --- |
| [hybridgc](doc/nogc-audit.md#hybrid-gc-on-linuxamd64) | Active | Ordinary Go heap and object lifetimes | Evaluate long-running services with a mix of private and shared state |
| [processheap](doc/processheap.md) | Disabled | Heap allocations survive until process exit | Short-lived jobs with a measured memory budget |
| [nogc](doc/nogc.md) | Absent from audited executables | Compilation or linking fails for unsupported operations | Small, bounded programs with reviewed dependencies |

All three profiles are experimental and mutually exclusive. Start with
`hybridgc` for a general Go application. Test your own dependencies,
request distributions and memory limits before deployment. An active GC
can reclaim unreachable heap objects. It cannot bound a growing cache
or correct an unsound ownership decision.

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

## hybridgc — mixed HTTP traffic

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

Both servers settled near 14 MiB. The hybrid build reduced allocation
traffic and collection frequency. It retained about 45 KiB more heap
after two post-run collections. Median latency increased slightly.

In a separate **10 million request** run without restarting the servers,
hybridgc used 65.06% fewer GC cycles but served 5.59% fewer requests/s
and had a 37.28% higher p99.9. Its RSS stayed between 13.92 and 14.51 MiB
after the first million requests. These results show a consistent reduction
in GC activity across the two workloads. The speedup did not persist.

[Method, regressions and reproduction](doc/nogc-audit.md#hybrid-gc-on-linuxamd64)
· [Raw runs](doc/nogc-hybrid.csv)

## processheap — bounded requests

In the earlier [bounded POST test](doc/nogc-audit.md#bounded-post-and-json-decoding),
the server decoded small JSON records with a 4 KiB input limit. This
workload exercised private handlers only. With dynamic requests, ordinary
heap allocations can accumulate indefinitely in this profile.

![Earlier processheap measurements with bounded JSON POST bodies](doc/nogc-api.svg)

## nogc — standalone programs

The [standalone audit](doc/nogc-audit.md#reproduce) checks the reachable
code and rejects unsupported imports and operations. The three probes below
used identical source and release flags for both builds and produced
matching output. These are executable sizes on disk.

![Release file sizes for packet, library and text probes](doc/nogc-strict.svg)

The strict target has a fixed stack, a restricted set of library calls and
bounded cooperative workers. A separate [Windows/amd64 console probe](doc/nogc-audit.md#windows-console-probe)
supports the small Hello World example.

## Upstream

This is an independent fork. See [upstream Go](https://go.googlesource.com/go),
[official distributions](https://go.dev/dl/), [source installation](https://go.dev/doc/install/source)
and the [BSD-style license](LICENSE).
