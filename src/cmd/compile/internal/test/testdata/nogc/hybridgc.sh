#!/bin/sh
# Copyright 2026 The Go Authors. All rights reserved.
# Use of this source code is governed by a BSD-style
# license that can be found in the LICENSE file.

# Run from the checkout root with a normally bootstrapped linux/amd64 toolchain.
set -eu
export GOROOT="$PWD" GOTOOLCHAIN=local GOFLAGS= GOEXPERIMENT= CGO_ENABLED=0
go="$GOROOT/bin/go"
dir=src/cmd/compile/internal/test/testdata/nogc
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

"$go" test -count=1 internal/buildcfg cmd/internal/objabi
if "$go" build -tags=goexperiment.hybridgc -o "$tmp/fake" "$dir/packet/main.go" >"$tmp/error" 2>&1; then
    echo "hybridgc selected by a build tag" >&2
    exit 1
fi
grep -F 'use GOEXPERIMENT=hybridgc' "$tmp/error"

export GOEXPERIMENT=hybridgc
"$go" test -count=1 -timeout=180s net/http
"$go" test -short -count=1 net/http encoding/json encoding/json/v2 encoding/json/jsontext
"$go" test -run '^TestSizeof$' -count=1 runtime
"$go" test -tags=httpownershiptest -count=3 -run '^Test(HTTPPrivate|Hybrid|RequestArena)' net/http encoding/json
CGO_ENABLED=1 "$go" test -race -count=1 -tags=httpownershiptest -timeout=240s net/http encoding/json
CGO_ENABLED=1 "$go" test -race -count=1 -tags=httpownershiptest -run "^TestHTTP" net

# The normal allocator and barriers must remain reachable alongside raw
# byte regions. Stress actual loans separately from race-instrumented code.
"$go" build -tags=processheapstats -o "$tmp/arena" "$dir/requestarena/main.go"
"$go" tool nm "$tmp/arena" >"$tmp/nm"
for symbol in gcenable gcStart gcBgMarkWorker bgsweep sweepone gcWriteBarrier2 nogcRegionSliceOS nogcByteString; do
    grep -F " T runtime.$symbol" "$tmp/nm" >/dev/null
done
if grep -F ' T runtime.initProcessHeap' "$tmp/nm"; then exit 1; fi
GOGC=10 GODEBUG=gccheckmark=1,clobberfree=1,invalidptr=1 "$tmp/arena" >"$tmp/log" 2>&1 || { cat "$tmp/log" >&2; exit 1; }
grep -E '^hybridgc requests=10000 snapshots=10000 loans=20000 spills=10000 .* gc=[1-9][0-9]*$' "$tmp/log"
grep -E '^retention=ok requests=10000 gc=[1-9][0-9]*$' "$tmp/log"

# Units of work outside net/http: a message loop and a net/rpc server.
"$go" test -count=1 scope net/rpc net/rpc/jsonrpc
"$go" build -tags=processheapstats -o "$tmp/scope" "$dir/scope/main.go"
GOGC=10 GODEBUG=gccheckmark=1,clobberfree=1,invalidptr=1 "$tmp/scope" >"$tmp/log" 2>&1 || { cat "$tmp/log" >&2; exit 1; }
grep -E '^hybridgc requests=10000 snapshots=0 loans=20000 spills=0 .* gc=[0-9]+$' "$tmp/log"
grep -E '^scope=ok messages=10000 calls=10000 gc=[1-9][0-9]*$' "$tmp/log"

# Only the three direct JSON sites may recycle a map. Capture, alias,
# publication, custom methods and a lookalike encoder must stay ordinary.
for mode in release race; do
    flags=
    cgo=0
    if [ "$mode" = race ]; then flags=-race; cgo=1; fi
    if ! CGO_ENABLED=$cgo "$go" build $flags -gcflags='-d=httpownership=2' \
        -o "$tmp/maps" "$dir/hybridmap/main.go" 2>"$tmp/proofs"; then
        cat "$tmp/proofs" >&2
        exit 1
    fi
    sed -n 's/^.*hybridgc: private JSON map m in //p' "$tmp/proofs" | sort >"$tmp/found"
    printf 'counts\nrecord\nservices\n' >"$tmp/want"
    diff -u "$tmp/want" "$tmp/found"
    "$go" tool nm "$tmp/maps" >"$tmp/symbols"
    grep -F ' T runtime.hybridMapGet' "$tmp/symbols" >/dev/null
    grep -F ' T runtime.hybridMapPut' "$tmp/symbols" >/dev/null
    if [ "$mode" = release ]; then
        "$go" tool objdump -s '^main\.compare$' "$tmp/maps" >"$tmp/compare"
        grep -F 'TEXT main.compare' "$tmp/compare" >/dev/null
        if grep -E 'CALL runtime\.(nogc|defer)' "$tmp/compare"; then
            echo "unexpected cleanup for a temporary comparison or lookup" >&2
            exit 1
        fi
    fi
    GOGC=10 GODEBUG=gccheckmark=1,clobberfree=1,invalidptr=1 "$tmp/maps"
done
