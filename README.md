# go-nogc

A fork of [Go 1.27.5](https://github.com/golang/go/commit/f5502b774a978526436e7e00b1ddcdd37467d183) that reuses memory on its own, with no new syntax and no manual frees

You choose how memory works when you build your program, and if you set nothing it behaves like normal Go

## Profiles

| Profile | Garbage collector | Good for |
| --- | --- | --- |
| [hybridgc](doc/nogc-audit.md#hybrid-gc-on-linuxamd64) | On | Long-running services, and the safest place to start |
| [processheap](doc/processheap.md) | Off, memory is freed when the process exits | Short jobs with a known memory budget |
| [nogc](doc/nogc.md) | Not included | Small programs, and the build fails if something is not supported |

All three are experimental and you use one at a time, so test them with your own code and traffic before deploying

## How it works

- The compiler reuses buffers and request memory when it can prove nothing else is using them
- When it is not sure, the value goes to the normal Go heap as usual
- Your code stays the same, with no annotations and no manual release
- Faster programs or smaller binaries are not guaranteed

## Work outside net/http

The same per-request memory now works for any loop that handles one piece of work at a time

- net/rpc runs each call as one unit of work on its own
- For WebSocket readers, queue consumers and similar loops, wrap each message in `scope.Run(func() { handle(msg) })`
- Only buffers the compiler proves private use it, and everything else stays on the normal heap
- The `scope` package exists only with hybridgc or processheap, so keep that call in a file with the matching build tag, as in this [example](src/scope/doc.go)

## Build

On Linux/amd64, from the checkout root, with a Go bootstrap toolchain on PATH, we used Go 1.26.12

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

In your own module run `GOEXPERIMENT=hybridgc "$FORK_GO" build ./...`, add `-gcflags='-d=httpownership=2'` to see which handlers the compiler accepts, and read [doc/nogc.md](doc/nogc.md) for the rest

## Results

### 24 hours side by side with hybridgc

Both servers ran at the same time on one Oracle Cloud VM, at 250 requests per second each, from 20 to 21 December

| 24 hours | Go 1.27.5 | hybridgc | Change |
| --- | ---: | ---: | ---: |
| Requests served | 21,594,658 | 21,594,818 | same |
| Average memory, RSS | 13,539 KiB | 13,668 KiB | +0.95% |
| Allocations per request | 34.86 | 21.64 | -37.93% |
| GC cycles | 26,532 | 21,792 | -17.87% |
| Total GC pause | 25.9 s | 19.2 s | -25.74% |
| p99 latency in a typical minute | 5,750 µs | 5,381 µs | -6.42% |

- Memory stayed about the same, while the fork allocated less and ran the collector less often
- Both builds had their slowest minute at 00:07 UTC, caused by the host and not by either runtime
- This is one machine and one run, so repeat it on your own hardware before relying on it

[Raw data](doc/nogc-soak.csv) and [how to run it yourself](misc/nogc/botapi/README.md#paired-24-hour-soak)

### Mixed HTTP traffic with hybridgc

This chart and these numbers are the earlier baseline at commit `439bc3b`

![Server memory, GC cycles and allocated bytes on mixed HTTP traffic](doc/nogc-hybrid.svg)

- Both builds use about 14 MiB
- The fork runs the collector 65% less often and allocates 63% less memory per request
- In a longer run of 10 million requests the GC savings held, but the fork served 5.59% fewer requests per second and its slowest requests got slower

[Details](doc/nogc-audit.md#hybrid-gc-on-linuxamd64) and [raw runs](doc/nogc-hybrid.csv)

### JSON and bot workloads with hybridgc

- On POSTs with JSON lists the fork served 120,823 requests per second against 81,497, with 96 GC cycles instead of 1,527
- With Fiber and Disgo it cut allocations by about 15%, with no clear change in speed

[Details](doc/nogc-audit.md#slice-posts-and-bot-workloads), [HTTP runs](doc/nogc-hybrid.csv) and [Fiber and Disgo runs](doc/nogc-botapi.csv)

### Bounded requests with processheap

![Earlier processheap measurements with bounded JSON POST bodies](doc/nogc-api.svg)

- An earlier build grew to 303 MiB over 100,000 POSTs, and the current one stays flat at 7.74 MiB
- After 1,000,000 POSTs it uses 7.96 MiB, against 13.75 MiB for Go
- This profile never frees normal heap memory, so it only stays flat with small, bounded requests like these

[Details](doc/nogc-audit.md#bounded-post-and-json-decoding)

### Small standalone programs with nogc

![Release file sizes for packet, library and text probes](doc/nogc-strict.svg)

- The same programs go from about 1,200 KiB with Go to between 28 and 52 KiB, so 23 to 42 times smaller
- That is file size on disk, not memory
- In exchange the runtime is limited, with a fixed stack and only some library calls

[Details](doc/nogc-audit.md#reproduce)

## Platforms and testing

- hybridgc builds and runs on linux/amd64, linux/arm64, darwin/amd64, darwin/arm64 and windows/amd64, [checked in CI](https://github.com/neevets/go-nogc/actions/runs/50770902395)
- Only linux/amd64 has the extra HTTP and TCP optimizations
- On linux/amd64 it passed [stress tests with GOGC=1 and fuzzing](doc/nogc-audit.md#gc-stress-fuzzing-and-self-hosting), and Caddy served 10,000 proxy requests at once with every response correct

## Build cost

- A small API builds about 2% faster and its binary is 0.87% bigger
- A larger bot API builds 17% slower from scratch and 28% slower with a warm cache, and its binary is 0.70% bigger

[All 40 builds](doc/nogc-buildcost.csv)

## Next steps

- Prove request structs and JSON storage private outside net/http too, since today only byte buffers are shared
- Move to Go 1.28 and later, rerunning the tests and the 24 hour soak each time

## Upstream

This is an independent fork of [Go](https://go.googlesource.com/go) under the same [BSD-style license](LICENSE)
