#!/bin/sh
# Copyright 2026 The Go Authors. All rights reserved.
# Use of this source code is governed by a BSD-style
# license that can be found in the LICENSE file.

# Run from the checkout root. An ordinary audit reports current blockers.
# --require-no-gc also rejects a binary with known collector symbols.
set -eu
case "$*" in
    ""|--require-no-gc) ;;
    *) echo "usage: sh audit.sh [--require-no-gc]" >&2; exit 2 ;;
esac
go="$PWD/bin/go"
target=src/cmd/compile/internal/test/testdata/nogc/packet/main.go
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export CGO_ENABLED=0 GOTOOLCHAIN=local
flags=-d=nogcstack,nogcregion=2,nogcstrict=2

if "$go" tool compile "$flags" -o "$tmp/rejected.o" test/nogc_import.go >"$tmp/error" 2>&1; then
    echo "unexpectedly accepted an unaudited dependency" >&2
    exit 1
fi
grep -F 'nogcstrict: unaudited dependency "fmt"' "$tmp/error"
grep -F 'nogcstrict: unaudited dependency "unsafe"' "$tmp/error"

for n in 0 32 33 64 65 1500 2048 2049 65536 65537 131073; do
    "$go" build -gcflags="$flags" -ldflags="-X=main.size=$n" -o "$tmp/packet" "$target"
    got=$("$tmp/packet" 2>&1)
    r=$((n % 256))
    want=$((n / 256 * 32640 + r * (r - 1) / 2))
    if [ "$got" != "$want" ]; then
        echo "size $n produced $got, expected $want" >&2
        exit 1
    fi
    echo "bytes=$n checksum=$got"
done

"$go" tool nm "$tmp/packet" >"$tmp/symbols"
"$go" tool objdump -s '^main\.packet$|^runtime\.nogcRegion(SliceOS|Static)$' "$tmp/packet" >"$tmp/packet.s"
grep -F ' main.packet' "$tmp/symbols"
grep -F 'CALL runtime.nogcRegionSliceOS(' "$tmp/packet.s"
grep -F 'CALL runtime.sysAlloc(' "$tmp/packet.s"
if grep -E 'CALL runtime\.(makeslice|mallocgc|newobject|gcWriteBarrier)' "$tmp/packet.s"; then
    echo "unexpected direct heap or barrier call in the packet path" >&2
    exit 1
fi

"$go" tool objdump -s '^runtime\.(rt0_go|schedinit|main|gcenable)(\.abi0)?$' "$tmp/packet" >"$tmp/start.s"
awk '/^TEXT / {fn=$2} /CALL runtime\.(schedinit|mallocinit|gcinit|gcenable|makechan|newobject|gcWriteBarrier|newproc|makeslice)/ {print fn,$1,$NF}' "$tmp/start.s"

# Presence is conclusive evidence against a GC-free link. Absence of
# this short list cannot certify arbitrary indirect calls or stripped code.
if grep -E ' runtime\.(gcinit|gcenable|gcStart|gcBgMarkWorker|gcMarkDone|bgsweep|sweepone|writeBarrier|gcWriteBarrier[0-9]+)$' "$tmp/symbols"; then
    echo "collector still linked"
    if [ "$*" = --require-no-gc ]; then exit 1; fi
else
    echo "no known collector symbols found, full reachability review still required"
fi
