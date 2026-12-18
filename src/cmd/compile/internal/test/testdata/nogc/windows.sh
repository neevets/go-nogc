#!/bin/sh
# Copyright 2026 The Go Authors. All rights reserved.
# Use of this source code is governed by a BSD-style
# license that can be found in the LICENSE file.

# Cross-check the narrow Windows console target from Linux with GNU binutils.
set -eu
go="$PWD/bin/go"
dir=src/cmd/compile/internal/test/testdata/nogc
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export GOEXPERIMENT= CGO_ENABLED=0 GOTOOLCHAIN=local GOFLAGS= LC_ALL=C

winbuild() {
    GOOS=windows GOARCH=amd64 GOEXPERIMENT=nogc "$go" build -trimpath "$@"
}
# The PE .text section contains the Go build ID. Omit it from both links
# to compare the complete contents, including all executable instructions.
winbuild -ldflags=-buildid= -o "$tmp/audit.exe" "$dir/hello/main.go"
winbuild -ldflags="-s -w -buildid=" -o "$tmp/hello.exe" "$dir/hello/main.go"
for name in audit hello; do
    objcopy --only-section=.text -O binary "$tmp/$name.exe" "$tmp/$name.text"
    test -s "$tmp/$name.text"
done
cmp "$tmp/audit.text" "$tmp/hello.text"

"$go" tool nm "$tmp/audit.exe" >"$tmp/nm"
"$go" tool objdump "$tmp/audit.exe" >"$tmp/asm"
grep -F ' T _rt0_amd64_windows' "$tmp/nm"
grep -F 'CALL main.main(' "$tmp/asm"
if grep -E 'runtime\.(gcStart|gcenable|gcinit|gcBgMarkWorker|bgsweep|sweepone|mallocgc|gcWriteBarrier|writeBarrier|makeslice|nogcRegion)' "$tmp/nm" "$tmp/asm"; then
    echo "unexpected collector, region or heap path" >&2
    exit 1
fi

objdump -p "$tmp/hello.exe" >"$tmp/pe"
grep -F 'file format pei-x86-64' "$tmp/pe"
grep -F '(Windows CUI)' "$tmp/pe"
test "$(awk '/DLL Name:/ {print $NF}' "$tmp/pe")" = kernel32.dll
awk '/<none>/ {print $NF}' "$tmp/pe" | sort >"$tmp/imports"
printf '%s\n' ExitProcess GetStdHandle TlsAlloc WriteFile >"$tmp/expected"
cmp "$tmp/expected" "$tmp/imports"
if winbuild -o "$tmp/rejected.exe" "$dir/packet/main.go" >"$tmp/error" 2>&1; then
    echo "unexpectedly accepted an unbounded allocation on Windows" >&2
    exit 1
fi
grep -F 'nogcstrict: packet: possible heap backing' "$tmp/error"
echo "Windows console link verified, bytes=$(wc -c <"$tmp/hello.exe")"

if command -v wine >/dev/null 2>&1; then
    WINEDEBUG=-all WINEPREFIX="$tmp/wine" wine "$tmp/hello.exe" >"$tmp/output" 2>&1
    grep -Fx 'Hello, World!' "$tmp/output"
else
    echo "Wine unavailable, execution skipped"
fi
