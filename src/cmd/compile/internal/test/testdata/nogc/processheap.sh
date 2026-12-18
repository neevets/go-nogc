#!/bin/sh
# Copyright 2026 The Go Authors. All rights reserved.
# Use of this source code is governed by a BSD-style
# license that can be found in the LICENSE file.

# Run with a normal host toolchain. Do not overwrite any installed tools.
set -eu
export GOROOT="$PWD" CGO_ENABLED=0 GOTOOLCHAIN=local GOFLAGS= GOEXPERIMENT=
dir=src/cmd/compile/internal/test/testdata/nogc
go="$GOROOT/bin/go"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export tmp
mkdir "$tmp/first" "$tmp/second"
if "$go" build -tags=goexperiment.processheap -o "$tmp/wrong" "$dir/packet/main.go" >"$tmp/error" 2>&1; then
    echo "processheap bypassed the experiment check" >&2
    exit 1
fi
grep -F 'processheap: runtime and linker experiment mismatch' "$tmp/error"

# A matching driver supplies the correct -goversion. Keep the experiment in
# the cache key and preserve the ordinary version and package checks.
export GOEXPERIMENT=processheap
"$go" build -o "$tmp/first/" cmd/go cmd/asm cmd/link cmd/compile cmd/preprofile
cat > "$tmp/driver" <<'DRIVER'
#!/bin/sh
set -eu
name=${1##*/}
shift
case "$name" in
    compile)
        if test "$1" != -V=full; then
            echo "$TOOLEXEC_IMPORTPATH" >> "$tmp/compiled"
        fi
        exec "$COMPILER" "$@" ;;
    link|asm|preprofile) exec "$tmp/first/$name" "$@" ;;
    *) echo "unexpected tool $name" >&2; exit 1 ;;
esac
DRIVER
chmod +x "$tmp/driver"
export COMPILER="$tmp/first/compile"
"$tmp/first/go" version
"$tmp/first/go" build -p 4 -a -toolexec="$tmp/driver" -o "$tmp/second/compile" cmd/compile
"$go" list -deps cmd/compile >"$tmp/deps"
grep -vx unsafe "$tmp/deps" | sort >"$tmp/want"
sort "$tmp/compiled" >"$tmp/got"
cmp "$tmp/want" "$tmp/got"
cmp "$tmp/first/compile" "$tmp/second/compile"
echo "self-build packages=$(wc -l <"$tmp/got") identical=yes"

# Force the second generation to build a fresh application.
export COMPILER="$tmp/second/compile"
: >"$tmp/compiled"
"$tmp/first/go" build -a -p 4 -toolexec="$tmp/driver" -o "$tmp/http" "$dir/processheap/main.go"
grep -Fx net/http "$tmp/compiled"
for tool in "$tmp/first/go" "$tmp/second/compile" "$tmp/first/link" "$tmp/http"; do
    "$go" version -m "$tool" >"$tmp/build"
    grep -F 'GOEXPERIMENT=processheap' "$tmp/build" >/dev/null
    "$go" tool nm "$tool" >"$tmp/nm"
    grep -F ' T runtime.initProcessHeap' "$tmp/nm" >/dev/null
    if grep -E ' [Tt] runtime\.(gcStart|gcenable|gcMarkDone|gcMarkTermination|gcBgMarkWorker|bgsweep|sweepone|gcWriteBarrier[0-9]+|forcegchelper)($|\.)' "$tmp/nm"; then
        exit 1
    fi
done
GOGC=1 GOMEMLIMIT=2MiB GODEBUG=gctrace=1 timeout 30 "$tmp/http" >"$tmp/result" 2>"$tmp/trace" || { cat "$tmp/trace" >&2; exit 1; }
test ! -s "$tmp/trace" || { cat "$tmp/trace" >&2; exit 1; }
grep -E '^net/http requests=1000 gc=0 forced=0 heap=[0-9]+$' "$tmp/result"
