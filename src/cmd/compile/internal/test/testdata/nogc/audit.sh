#!/bin/sh
# Copyright 2026 The Go Authors. All rights reserved.
# Use of this source code is governed by a BSD-style
# license that can be found in the LICENSE file.

# Run from the checkout root with a normally bootstrapped toolchain.
set -eu
case "$*" in
    ""|--require-no-gc) ;;
    *) echo "usage: sh audit.sh [--require-no-gc]" >&2; exit 2 ;;
esac
go="$PWD/bin/go"
dir=src/cmd/compile/internal/test/testdata/nogc
target=$dir/packet/main.go
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export CGO_ENABLED=0 GOTOOLCHAIN=local GOEXPERIMENT= GOFLAGS=
flags=-d=nogcstack,nogcregion=2,nogcstrict=2

# Keep host tools (including nm and objdump) on the normal runtime.
standalone() {
    GOEXPERIMENT=nogc "$go" "$@"
}
if [ "$*" = --require-no-gc ]; then
    compile() { standalone tool compile "$@"; }
    packet() { standalone build "$@"; }
else
    compile() { "$go" tool compile "$flags" "$@"; }
    packet() { "$go" build -gcflags="$flags" "$@"; }
fi

if compile -o "$tmp/rejected.o" test/nogc_import.go >"$tmp/error" 2>&1; then
    echo "unexpectedly accepted an unaudited dependency" >&2
    exit 1
fi
grep -F 'nogcstrict: unaudited dependency "fmt"' "$tmp/error"
grep -F 'nogcstrict: unaudited dependency "unsafe"' "$tmp/error"

for n in 0 32 33 64 65 1500 2048 2049 65536 65537 131073; do
    packet -ldflags="-X=main.size=$n" -o "$tmp/packet" "$target"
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
grep -E 'CALL runtime\.sysAlloc(OS)?\(' "$tmp/packet.s"
if grep -E 'CALL runtime\.(makeslice|mallocgc|newobject|gcWriteBarrier)' "$tmp/packet.s"; then
    echo "unexpected direct heap or barrier call in the packet path" >&2
    exit 1
fi

forbidden='runtime\.(gcinit|gcenable|gcStart|gcBgMarkWorker|gcMarkDone|bgsweep|sweepone|writeBarrier|gcWriteBarrier|gcController|mallocgc|mallocinit|makeslice|makechan|newobject|newproc|memstats)'
if [ "$*" != --require-no-gc ]; then
    "$go" tool objdump -s '^runtime\.(rt0_go|schedinit|main|gcenable)(\.abi0)?$' "$tmp/packet" >"$tmp/start.s"
    awk '/^TEXT / {fn=$2} /CALL runtime\.(schedinit|mallocinit|gcinit|gcenable|makechan|newobject|gcWriteBarrier|newproc|makeslice)/ {print fn,$1,$NF}' "$tmp/start.s"
    grep -E ' runtime\.(gcStart|gcBgMarkWorker|bgsweep|sweepone|writeBarrier)$' "$tmp/symbols"
    echo "collector still linked (normal runtime control)"
    exit 0
fi

"$go" tool objdump "$tmp/packet" >"$tmp/all.s"
for name in schedinit main sysMmap sysMunmap nogcRegionReleaseOS; do
    grep -E "CALL runtime\\.$name(\\.abi0)?\\(" "$tmp/all.s"
done
grep -F 'CALL main.main(' "$tmp/all.s"
if grep -E "$forbidden" "$tmp/symbols" "$tmp/all.s" ||
   grep -E ' [Tt] runtime\.(gc|sweep|wbBuf)' "$tmp/symbols"; then
    echo "collector, barrier or heap path in standalone executable" >&2
    exit 1
fi
# Independent check of machine code in the packet probe. Preserve the one
# dynamic call used to drain the compiler-checked stack defer records.
awk '
/^TEXT / {fn=$2}
($4=="CALL" || $4=="JMP") && $5 !~ /\(SB\)|^0x/ {
    print fn, $4, $5
    if (fn!="runtime.nogcRunDefers(SB)" || $4!="CALL") bad=1
    calls++
}
END {exit (bad || calls!=1)}' "$tmp/all.s"

# Compile the same file three ways in one cache. The build ID of the
# experiment constants must change as well as the final executable.
: >"$tmp/ids"
for mode in default none nogc; do
    exp=$mode
    if [ "$mode" = default ]; then exp=; fi
    GOEXPERIMENT="$exp" "$go" list -export -f '{{.BuildID}}' internal/goexperiment >>"$tmp/ids"
    GOEXPERIMENT="$exp" "$go" build -o "$tmp/$mode" "$target"
    test "$("$tmp/$mode" 2>&1)" = 187290
    echo "$mode bytes=$(wc -c <"$tmp/$mode")"
    "$go" tool nm "$tmp/$mode" >"$tmp/$mode.nm"
    if [ "$mode" = nogc ]; then
        if grep -E "$forbidden" "$tmp/$mode.nm"; then exit 1; fi
    else
        grep -F ' runtime.gcStart' "$tmp/$mode.nm"
    fi
done
test "$(sort -u "$tmp/ids" | wc -l)" -eq 3
if "$go" build -tags=goexperiment.nogc -o "$tmp/wrong" "$target" >"$tmp/error" 2>&1; then
    echo "unexpectedly accepted partial runtime selection" >&2
    exit 1
fi
grep -F 'use GOEXPERIMENT=nogc' "$tmp/error"

# A real global pointer store must still use the ordinary write barrier in
# the control. Same source, same cache, even with -wb explicitly enabled.
cat >"$tmp/store.go" <<'GO'
package main
var p *int
var value = 123
func main() { p = &value; println(*p) }
GO
"$go" build -o "$tmp/control" "$tmp/store.go"
standalone build -gcflags=-wb=true -o "$tmp/store" "$tmp/store.go"
for binary in control store; do
    test "$("$tmp/$binary" 2>&1)" = 123
    "$go" tool objdump -s '^main\.main$' "$tmp/$binary" >"$tmp/$binary.s"
done
grep -F runtime.writeBarrier "$tmp/control.s"
if grep -E 'runtime\.(writeBarrier|gcWriteBarrier)' "$tmp/store.s"; then exit 1; fi

# Check order, live views, recursive pool exhaustion and bounded stack.
for mode in return panic repanic bounds negative negativecap shortcap stack oom; do
    src=cleanup
    case "$mode" in
        return) status=0; expected=$(printf 'second\nfirst\nreturned\nouter') ;;
        panic|repanic|bounds|negative|negativecap|shortcap) status=2; expected=$(printf 'second\nfirst\nouter\npanic: standalone Go program terminated') ;;
        oom) status=2; expected= ;;
        stack) src=stack; status=70; expected= ;;
    esac
    standalone build -ldflags="-X=main.mode=$mode" -o "$tmp/run" "$dir/standalone/$src.go"
    rc=0
    got=$(ulimit -v 16384 && timeout 10 "$tmp/run" 2>&1) || rc=$?
    if [ "$rc" != "$status" ] || [ "$got" != "$expected" ]; then
        echo "unexpected $mode result, exit $rc, output $got" >&2
        exit 1
    fi
    echo "$mode exit=$rc"
done

# Per batch, 256 small and eight large slots, with 257 + 9 + 9 + 2
# mapping loans. Twelve warm cache entries survive each complete batch.
# observe takes one last cached mapping. Finish must drain all twelve.
balance='nogcstats slots=33792 releases=33792 mmap=33932 hits=1525 returns=1537 munmap=33932 peak=1576960 live=0 cached=0'
for mode in return panic repanic negative negativecap shortcap bounds; do
    standalone build -tags=nogcstats -ldflags="-X=main.mode=$mode" -o "$tmp/stats" "$dir/standalone/cleanup.go"
    rc=0
    timeout 10 "$tmp/stats" >"$tmp/counts" 2>&1 || rc=$?
    if [ "$mode" = return ]; then test "$rc" = 0; else test "$rc" = 2; fi
    grep -Fx "$balance" "$tmp/counts" || { cat "$tmp/counts" >&2; exit 1; }
done
if grep -E ' runtime\.(nogcFinish|nogcCounts)$' "$tmp/symbols"; then exit 1; fi
standalone build -o "$tmp/fault" "$dir/standalone/fault.go"
rc=0
got=$(timeout 5 "$tmp/fault" 2>&1) || rc=$?
test "$rc" = 139 && test "$got" = 'nogc: SIGSEGV' || {
    echo "unexpected fault result $rc $got" >&2
    exit 1
}
echo "$got exit=$rc"

reject() {
    printf 'package main\n%s\n' "$2" >"$tmp/reject.go"
    if standalone build -o "$tmp/rejected" "$tmp/reject.go" >"$tmp/error" 2>&1; then
        echo "unexpectedly accepted $2" >&2
        exit 1
    fi
    grep -F "$1" "$tmp/error" || { cat "$tmp/error" >&2; exit 1; }
}
reject 'nogc: unclassified indirect call' '//go:noinline
func call(f func()) { f() }
func empty() {}
func main() { call(empty) }'
reject 'nogc: unclassified indirect defer' '//go:noinline
func call(f func()) { defer f() }
func empty() {}
func main() { call(empty) }'
reject 'nogc: dynamic package initialization' 'func init() { println(1) }
func main() {}'
reject 'nogc: collector, heap or write barrier reachable' '//go:noinline
func fill(n int) int { a := make([]int,n); a[0]=42; return a[n-1] }
func main() { println(fill(100)) }'
reject 'nogcstrict: main: possible heap backing' 'var out []byte
func main() { out=make([]byte,1500) }'
reject 'nogc: goroutines' 'func main() { go println(1) }'
reject 'nogc: recover' 'func main() { defer func(){ recover() }() }'
reject 'nogc: defer requires' 'func main() { for range 2 { defer println(1) } }'
# Destination passing must be correct across call boundaries even with
# inlining disabled. Compare program output before inspecting counters.
owner=$dir/standalone/owner.go
"$go" build -o "$tmp/reference" "$owner"
"$tmp/reference" >"$tmp/reference.out" 2>&1
for options in '' -l; do
    standalone build -gcflags="$options" -o "$tmp/owner" "$owner"
    "$tmp/owner" >"$tmp/owner.out" 2>&1
    cmp "$tmp/reference.out" "$tmp/owner.out"
done
"$go" tool objdump -s '^main\.(crearBuffer|window|whole|direct)$' "$tmp/owner" >"$tmp/constructors.s"
grep -F 'TEXT main.crearBuffer(' "$tmp/constructors.s"
if grep -E 'runtime\.(nogcRegion|deferproc|makeslice|memmove|slicecopy)' "$tmp/constructors.s"; then exit 1; fi
for mode in return panic bounds negative; do
    standalone build -tags=nogcstats -ldflags="-X=main.mode=$mode" -o "$tmp/owner" "$owner"
    rc=0
    "$tmp/owner" >"$tmp/owner.stats" 2>&1 || rc=$?
    if [ "$mode" = return ]; then
        test "$rc" = 0
        grep -Fx 'nogcstats slots=12 releases=12 mmap=9 hits=0 returns=4 munmap=9 peak=540672 live=0 cached=0' "$tmp/owner.stats"
    else
        test "$rc" = 2
        grep -E '^nogcstats .* live=0 cached=0$' "$tmp/owner.stats"
        grep -Fx 'panic: standalone Go program terminated' "$tmp/owner.stats"
    fi
done
if standalone build -o "$tmp/rejected" "$dir/standalone/owner_escape.go" >"$tmp/error" 2>&1; then
    echo "unexpectedly accepted leaking constructor" >&2
    exit 1
fi
grep -F 'nogcstrict: unsafeConstructor: possible heap backing' "$tmp/error"
reject 'nogcstrict: main: possible heap backing' 'var leaked []byte
func create(n int) []byte { return make([]byte, n) }
func main() { leaked = create(1500) }'
reject 'nogcstrict: main: possible heap backing' 'var escaped *byte
func create(n int) []byte { return make([]byte, n) }
func main() { escaped = &create(1500)[0] }'
reject 'nogcstrict: main: possible heap backing' 'func create(n int) []byte { return make([]byte, n) }
func main() { var x []byte; for i := range 3 { y := create(i+1); if i != 0 { println(x[0]) }; x = y } }'

# A growing slice and a map have independent tokens. Exercise pool and
# OS growth, deletion, reuse and unwinding with both allocations live.
for sample in standalone/collections limiter/main; do
    "$go" build -o "$tmp/reference" "$dir/$sample.go"
    "$tmp/reference" >"$tmp/ref.out" 2>&1
    for flags in '' -l; do
        standalone build -gcflags="$flags" -o "$tmp/test" "$dir/$sample.go"
        (ulimit -v 16384; "$tmp/test") >"$tmp/test.out" 2>&1
        cmp "$tmp/ref.out" "$tmp/test.out"
    done
    standalone build -tags=nogcstats -o "$tmp/stats" "$dir/$sample.go"
    (ulimit -v 16384; "$tmp/stats") >"$tmp/stats.out" 2>&1
    head -1 "$tmp/stats.out" | cmp "$tmp/ref.out" -
    grep -E '^collections grows=[1-9][0-9]* deletes=[1-9][0-9]* reused=[1-9][0-9]* rehashes=[1-9][0-9]*$' "$tmp/stats.out"
    grep -E '^nogcstats .* live=0 cached=0$' "$tmp/stats.out"
done
grep -Fx '1000000 900000 100000 3526 15637535672256569824' "$tmp/ref.out"
standalone build -tags=nogcstats -ldflags=-X=main.mode=panic -o "$tmp/test" "$dir/standalone/collections.go"
rc=0
"$tmp/test" >"$tmp/panic" 2>&1 || rc=$?
test "$rc" = 2
grep -Fx '20000 20002 111 107' "$tmp/panic"
grep -E '^nogcstats .* live=0 cached=0$' "$tmp/panic"
reject 'runtime.growslice' 'func main(){ b:=make([]byte,1); a:=b; for i:=range 1000 {b=append(b,byte(i))}; println(len(b),a[0]) }'
reject 'runtime.growslice' 'type Holder struct{ b []byte }
func create(n int) Holder{ return Holder{b:make([]byte,n)} }
func main(){ h:=create(1); a:=h; for i:=range 1000 {h.b=append(h.b,byte(i))}; println(len(h.b),a.b[0]) }'
reject 'nogcstrict: main: possible heap backing' 'type Holder struct{ b []byte }
func create(n int) Holder{ return Holder{b:make([]byte,n)} }
var escaped Holder
func main(){ escaped=create(5000) }'
reject 'nogc: collector, heap or write barrier reachable' 'var leak map[uint64]int64
func main(){ m:=make(map[uint64]int64); m[1]=7; leak=m }'

# Compare actual library calls both before and after application inlining.
# In the second build, require out-of-line symbols from all six packages.
noheap() {
    "$go" tool nm "$1" >"$tmp/inspect.nm"
    "$go" tool objdump "$1" >"$tmp/inspect.s"
    if grep -E "$forbidden|runtime\.(growslice|makemap|mapassign|mapaccess)" "$tmp/inspect.nm" "$tmp/inspect.s" ||
       grep -E ' [Tt] runtime\.(gc|sweep|wbBuf)' "$tmp/inspect.nm"; then
        echo "unexpected heap or collector path in $1" >&2
        exit 1
    fi
}
for sample in standalone/leaves stdpacket/main; do
    "$go" build -o "$tmp/reference" "$dir/$sample.go"
    "$tmp/reference" >"$tmp/ref.out" 2>&1
    for flags in '' -l; do
        standalone build -gcflags="$flags" -o "$tmp/std" "$dir/$sample.go"
        "$tmp/std" >"$tmp/std.out" 2>&1
        cmp "$tmp/ref.out" "$tmp/std.out"
        noheap "$tmp/std"
    done
    for pkg in math strconv unicode/utf8 bytes strings encoding/binary; do
        grep -F " T $pkg." "$tmp/inspect.nm" >/dev/null
    done
done
printf '%s\n' '{"accepted":true,"overLimit":false,"truncated":false}' | cmp "$tmp/ref.out" -
for target in normal standalone; do
    if [ "$target" = normal ]; then
        "$go" build -trimpath -ldflags="-s -w -buildid=" -o "$tmp/$target" "$dir/stdpacket/main.go"
    else
        standalone build -trimpath -ldflags="-s -w -buildid=" -o "$tmp/$target" "$dir/stdpacket/main.go"
    fi
    "$tmp/$target" >"$tmp/actual" 2>&1
    cmp "$tmp/ref.out" "$tmp/actual"
    echo "stdpacket $target bytes=$(wc -c <"$tmp/$target")"
done
test "$(wc -c <"$tmp/standalone")" -lt 65536
standalone build -o "$tmp/limiter" "$dir/limiter/main.go"
noheap "$tmp/limiter"
for pkg in sync io time; do
    reject "nogcstrict: unaudited dependency \"$pkg\"" "import _ \"$pkg\"; func main() {}"
done
reject 'nogcstrict: side-effect import' 'import _ "bytes"; func main() {}'
reject 'unaudited standard library object strconv.FormatUint' 'import num "strconv"; func main(){ print(num.FormatUint(123,10)) }'
reject 'unaudited standard library object strings.Clone' 'import . "strings"; func main(){ print(Clone("copy")) }'
reject 'unaudited standard library object bytes.ErrTooLarge' 'import "bytes"; func main(){ print(bytes.ErrTooLarge) }'
reject 'unaudited standard library object encoding/binary.bigEndian.AppendUint16' 'import "encoding/binary"; func main(){ print(binary.BigEndian.AppendUint16(nil,1)) }'
reject 'nogc: dynamic package initialization' 'import "strings"; func init(){ print(strings.HasPrefix("foo","f")) }; func main(){}'
if "$go" tool compile -p main -d=nogcstrict=2 -o "$tmp/bad.o" "$dir/stdpacket/main.go" >"$tmp/error" 2>&1; then
    echo "ordinary strict mode accepted standalone imports" >&2
    exit 1
fi
grep -F 'nogcstrict: unaudited dependency "bytes"' "$tmp/error"

# Bound storage and compare the observable output with ordinary Go.
text="$dir/standalone/text.go"
"$go" build -o "$tmp/ref" "$text"
"$tmp/ref" >"$tmp/ref.out" 2>&1
for options in '' -l; do
    standalone build -gcflags="$options" -tags=nogcstats -o "$tmp/text" "$text"
    "$tmp/text" >"$tmp/text.out" 2>&1
    sed '/^collections /d; /^nogcstats /d' "$tmp/text.out" | cmp "$tmp/ref.out" -
    grep -E '^collections grows=0 deletes=100000 reused=100000 rehashes=[1-9][0-9]*$' "$tmp/text.out"
    grep -E '^nogcstats .* live=0 cached=0$' "$tmp/text.out"
    noheap "$tmp/text"
done
standalone build -trimpath -ldflags="-s -w -buildid=" -o "$tmp/text-release" "$text"
"$tmp/text-release" >"$tmp/got.out" 2>&1
cmp "$tmp/ref.out" "$tmp/got.out"
echo "text release bytes=$(wc -c <"$tmp/text-release")"
test "$(wc -c <"$tmp/text-release")" -lt 81920
reject 'buffer must be a private' 'import "strings"; var saved *strings.Builder; func main(){ var b strings.Builder; saved=&b }'
reject 'unaudited standard library object' 'import "bytes"; func main(){ var b bytes.Buffer; println(len(b.Bytes())) }'
reject 'possible heap backing' 'var leak string
func label(n int, c byte) string { b:=make([]byte,n); b[0]=c; return string(b) }
func main(){ leak=label(12,65) }'
reject 'possible heap backing' 'type P struct{ x,y []byte }; var leak []byte
func pair(n,m int) P { return P{make([]byte,n),make([]byte,m)} }
func main(){ p:=pair(17,18); leak=p.y }'
reject 'nogc: collector, heap or write barrier reachable' 'var leak map[string]int64
func main(){ m:=make(map[string]int64); m["k"]=7; leak=m }'
for source in \
    'func main(){ m:=make(map[string]int64); m["01234567890123456789012345678901234567890123456789012345678901234"]=1 }' \
    'import "strings"; func main(){ var s strings.Builder; for range 4097 { s.WriteByte(97) } }' \
    'import "strconv"; func main(){ println(strconv.FormatInt(1,37)) }'
do
    printf 'package main\n%s\n' "$source" >"$tmp/bounds.go"
    standalone build -tags=nogcstats -o "$tmp/bounds" "$tmp/bounds.go"
    rc=0
    "$tmp/bounds" >"$tmp/error" 2>&1 || rc=$?
    test "$rc" = 2
    grep -Fx 'panic: standalone Go program terminated' "$tmp/error"
    grep -E '^nogcstats .* live=0 cached=0$' "$tmp/error"
done

# A constructor preserves scalar arguments around its unique owned field.
owner="$dir/standalone/packet_owner.go"
"$go" build -o "$tmp/ref" "$owner"
"$tmp/ref" >"$tmp/ref.out" 2>&1
for options in '' -l; do
    standalone build -gcflags="$options" -o "$tmp/packet-owner" "$owner"
    "$tmp/packet-owner" >"$tmp/got.out" 2>&1
    cmp "$tmp/ref.out" "$tmp/got.out"
    noheap "$tmp/packet-owner"
done
reject 'possible heap backing' 'type P struct { id uint32; data []byte }
func packet(id uint32,n int) P { return P{id,make([]byte,n)} }
var escaped P
func main(){ escaped=packet(7,1500) }'
reject 'possible heap backing' 'type P struct { id uint32; data,other []byte }
//go:noinline
func packet(id uint32,n int) P { return P{id,make([]byte,n),nil} }
func main(){ p:=packet(7,1500); println(len(p.data)) }'
for pkg in os net syscall; do
    reject "nogcstrict: unaudited dependency \"$pkg\"" "import _ \"$pkg\"; func main() {}"
done
# Socket calls must stay in the reviewed wrappers even with inlining.
for tags in '' nogcstats; do
    standalone build -tags="$tags" -o "$tmp/echo-server" "$dir/echo/main.go"
    noheap "$tmp/echo-server"
    grep -F ' T internal/runtime/syscall/linux.Syscall6' "$tmp/inspect.nm"
    for fn in Read Write Socket Bind Port Listen Accept Send Close; do
        grep -F " T nogcio.$fn" "$tmp/inspect.nm" >/dev/null
    done
    timeout 20 python3 "$dir/echo/check.py" "$tmp/echo-server" $tags
done

# The whole archive can compile even if its serving path cannot link.
# Require a reachable net/http leaf in an executable and exercise real
# nonblocking sockets, short writes, saturation and expiration.
standalone build -o "$tmp/http.a" net/http
"$go" tool nm "$tmp/http.a" >"$tmp/http.nm"
grep -F ' T net/http.ListenAndServe' "$tmp/http.nm"
reject 'unaudited standard library object net/http.ListenAndServe' 'import "net/http"
func main(){ http.ListenAndServe("127.0.0.1:0",nil) }'
reject 'unaudited standard library object net/http.DefaultClient' 'import "net/http"
func main(){ println(http.DefaultClient==nil) }'
standalone build -o "$tmp/poll" "$dir/standalone/poll.go"
timeout 5 "$tmp/poll"
noheap "$tmp/poll"
for flags in '' -l; do
    standalone build -gcflags="$flags" -tags=nogcstats -ldflags=-X=main.mode=audit -o "$tmp/pollhttp" "$dir/pollhttp/main.go"
    noheap "$tmp/pollhttp"
    grep -F ' T net/http.StatusText' "$tmp/inspect.nm"
    grep -F 'CALL net/http.StatusText(' "$tmp/inspect.s"
    for fn in SocketNonblock AcceptNonblock PollOpen PollCtl PollWait MonotonicMillis; do
        grep -F " T nogcio.$fn" "$tmp/inspect.nm" >/dev/null
    done
    timeout 25 python3 "$dir/pollhttp/check.py" "$tmp/pollhttp" nogcstats
done
standalone build -tags=nogcstats -ldflags=-X=main.mode=expiry -o "$tmp/pollhttp" "$dir/pollhttp/main.go"
timeout 15 python3 "$dir/pollhttp/check.py" "$tmp/pollhttp" expiry
standalone build -trimpath -ldflags="-s -w -buildid= -X=main.mode=audit" -o "$tmp/pollhttp" "$dir/pollhttp/main.go"
timeout 25 python3 "$dir/pollhttp/check.py" "$tmp/pollhttp"
echo "pollhttp release bytes=$(wc -c <"$tmp/pollhttp")"

# The worker executes on a separate stack. Test both a full batch and
# draining an empty or partially filled queue, with distinct panic owners.
pipe="$dir/pipeline/main.go"
digest='100000 1176745484902952359'
for flags in '' -l; do
    standalone build -gcflags="$flags" -o "$tmp/pipe" "$pipe"
    test "$(timeout 10 "$tmp/pipe" 2>&1)" = "$digest"
    noheap "$tmp/pipe"
    grep -F ' T runtime.nogcSwitch.abi0' "$tmp/inspect.nm"
    grep -F ' T main.consume' "$tmp/inspect.nm"
    if grep -E 'runtime\.(chanrecv|chansend|closechan|makechan|newproc|schedule|gopark)' "$tmp/inspect.nm"; then exit 1; fi
    awk '
    /^TEXT / {fn=$2}
    ($4=="CALL" || $4=="JMP") && $5 !~ /\(SB\)|^0x/ {
        if ($4!="CALL") bad=1
        else if (fn=="runtime.nogcRunDefers(SB)") defers++
        else if (fn=="runtime.nogcRunWorker(SB)") workers++
        else bad=1
    }
    END {exit (bad || defers!=1 || workers!=1)}' "$tmp/inspect.s"
done
for mode in normal empty partial producer consumer; do
    standalone build -tags=nogcstats -ldflags="-X=main.mode=$mode" -o "$tmp/pipe" "$pipe"
    rc=0
    timeout 10 "$tmp/pipe" >"$tmp/counts" 2>&1 || rc=$?
    grep -E '^nogcstats .* live=0 cached=0$' "$tmp/counts"
    case "$mode" in
        normal)
            test "$rc" = 0
            grep -Fx "$digest" "$tmp/counts"
            grep -Fx 'pipeline sent=100000 received=100000 runs=12501 high=8' "$tmp/counts"
            grep -Fx 'nogcstats slots=99899 releases=99899 mmap=1 hits=100 returns=101 munmap=1 peak=208896 live=0 cached=0' "$tmp/counts"
            noheap "$tmp/pipe" ;;
        empty)
            test "$rc" = 0
            grep -Fx '0 0' "$tmp/counts"
            grep -Fx 'pipeline sent=0 received=0 runs=1 high=0' "$tmp/counts" ;;
        partial)
            test "$rc" = 0
            grep -Fx '13 9582724559865811015' "$tmp/counts"
            grep -Fx 'pipeline sent=13 received=13 runs=2 high=8' "$tmp/counts" ;;
        producer|consumer)
            test "$rc" = 2
            grep -Fx 'panic: standalone Go program terminated' "$tmp/counts"
            if [ "$mode" = producer ]; then
                grep -Fx 'pipeline sent=997 received=992 runs=124 high=8' "$tmp/counts"
            else
                grep -Fx 'pipeline sent=1000 received=998 runs=125 high=8' "$tmp/counts"
            fi ;;
    esac
done
for cap in 1 64; do
    sed "s/make(chan \[\]byte, 8)/make(chan []byte, $cap)/" "$pipe" >"$tmp/variant.go"
    standalone build -tags=nogcstats -o "$tmp/pipe" "$tmp/variant.go"
    timeout 10 "$tmp/pipe" >"$tmp/counts" 2>&1
    grep -Fx "$digest" "$tmp/counts"
    grep -E "^pipeline sent=100000 received=100000 runs=[0-9]+ high=$cap$" "$tmp/counts"
    grep -E '^nogcstats .* live=0 cached=0$' "$tmp/counts"
done
worker='func worker(q chan []byte){ for b:=range q { println(len(b)) } }'
reject 'nogc: use after send of b' "$worker
func main(){ q:=make(chan []byte,2); go worker(q); for range 4 { b:=make([]byte,128); q<-b; println(b[0]) }; close(q) }"
reject 'nogc: sent buffer must have exclusive ownership' "$worker
func main(){ q:=make(chan []byte,2); go worker(q); for range 4 { b:=make([]byte,128); a:=b; println(a[0]); q<-b }; close(q) }"
reject 'nogc: sent buffer must have exclusive ownership' "$worker
func main(){ q:=make(chan []byte,2); go worker(q); for range 4 { b:=make([]byte,128); a:=&b[0]; println(*a); q<-b }; close(q) }"
reject 'nogc: received buffer may not escape' 'var leak []byte
func worker(q chan []byte){ for b:=range q { leak=b } }
func main(){ q:=make(chan []byte,2); go worker(q); for range 4 { b:=make([]byte,128); q<-b }; close(q) }'
for cap in 0 65; do
    reject 'capacity 1..64' "$worker
func main(){ q:=make(chan []byte,$cap); go worker(q); for range 4 { b:=make([]byte,128); q<-b }; close(q) }"
done

# Empty slices still count as messages. Larger uncached mappings are
# unmapped immediately. The worker must enforce its own stack guard.
standalone build -tags=nogcstats -o "$tmp/edges" "$dir/standalone/pipe_edges.go"
timeout 10 "$tmp/edges" >"$tmp/counts" 2>&1
grep -Fx 'pipeline sent=300 received=300 runs=101 high=3' "$tmp/counts"
grep -Fx 'nogcstats slots=0 releases=0 mmap=150 hits=0 returns=0 munmap=150 peak=270336 live=0 cached=0' "$tmp/counts"
standalone build -ldflags=-X=main.mode=stack -o "$tmp/edges" "$dir/standalone/pipe_edges.go"
rc=0
timeout 5 "$tmp/edges" >"$tmp/counts" 2>&1 || rc=$?
test "$rc" = 70
test ! -s "$tmp/counts"

# A fixed launch loop shares one queue. Each worker maintains its own
# sequence, sum and scratch mapping. Check the partition independently.
for count in 2 3 4; do
    sed "s/^const workers = 4$/const workers = $count/" "$dir/workers/main.go" >"$tmp/workers.go"
    standalone build -tags=nogcstats -o "$tmp/group" "$tmp/workers.go"
    noheap "$tmp/group"
    timeout 10 "$tmp/group" >"$tmp/counts" 2>&1
    python3 - "$count" "$tmp/counts" <<'PY'
import sys

workers = int(sys.argv[1])
with open(sys.argv[2]) as output:
    actual = sorted(tuple(map(int, next(output).split())) for _ in range(workers))
expected = []
for i in range(workers):
    messages = range(i, 100000, workers)
    expected.append((i, len(messages), sum(messages)))
if actual != expected:
    raise SystemExit(f"bad delivery partition {actual}, expected {expected}")
print("workers", workers, actual)
PY
    grep -Fx "pipeline sent=100000 received=100000 runs=$((100000+count)) high=7" "$tmp/counts"
    grep -E '^nogcstats .* live=0 cached=0$' "$tmp/counts"
done
standalone build -gcflags=-l -tags=nogcstats -o "$tmp/group" "$dir/workers/main.go"
timeout 10 "$tmp/group" >"$tmp/counts" 2>&1
grep -Fx 'nogcstats slots=99899 releases=99899 mmap=8 hits=100 returns=104 munmap=8 peak=1454080 live=0 cached=0' "$tmp/counts"
for mode in empty partial producer consumer; do
    standalone build -tags=nogcstats -ldflags="-X=main.mode=$mode" -o "$tmp/group" "$dir/workers/main.go"
    rc=0
    timeout 10 "$tmp/group" >"$tmp/counts" 2>&1 || rc=$?
    grep -E '^nogcstats .* live=0 cached=0$' "$tmp/counts"
    case "$mode" in
        empty)
            test "$rc" = 0
            test "$(grep -Fxc -- '-1 0 0' "$tmp/counts")" = 4 ;;
        partial)
            test "$rc" = 0
            test "$(grep -Fxc -- '-1 0 0' "$tmp/counts")" = 2
            grep -Fx '0 1 0' "$tmp/counts"
            grep -Fx '1 1 1' "$tmp/counts" ;;
        producer|consumer)
            test "$rc" = 2
            grep -Fx 'panic: standalone Go program terminated' "$tmp/counts"
            if [ "$mode" = producer ]; then
                grep -Fx 'pipeline sent=997 received=994 runs=994 high=7' "$tmp/counts"
            else
                grep -Fx 'pipeline sent=1001 received=998 runs=998 high=7' "$tmp/counts"
            fi ;;
    esac
done
for count in 0 5; do
    reject 'worker count must be in 1..4' "$worker
func main(){ q:=make(chan []byte,2); for range $count { go worker(q) }; for range 4 { b:=make([]byte,128); q<-b }; close(q) }"
done
reject 'nogc: expected one chan' "$worker
func main(){ n:=2; q:=make(chan []byte,2); for range n { go worker(q) }; for range 4 { b:=make([]byte,128); q<-b }; close(q) }"
reject 'nogc: use after send of b' "$worker
func main(){ q:=make(chan []byte,2); for range 3 { go worker(q) }; for range 4 { b:=make([]byte,128); q<-b; println(len(b)) }; close(q) }"

# A parked handler must not block other sockets. Inspect both builds for
# the precise three indirect calls the scheduler and cleanup require.
standalone build -o "$tmp/invalid" "$dir/standalone/serve.go"
timeout 5 "$tmp/invalid"
reject 'nogc: Serve requires a named local handler' 'import "nogcio"
func cb() {}
func main(){ f:=cb; nogcio.Serve(1,1,1,1,f) }'
reject 'nogc: Serve requires a named local handler' 'import "nogcio"
func main(){ n:=0; nogcio.Serve(1,1,1,1,func(){n++}) }'
reject 'nogc: nogcio.Serve must be called directly' 'import "nogcio"
func cb() {}
func main(){ f:=nogcio.Serve; f(1,1,1,1,cb) }'
for flags in '' -l; do
    standalone build -gcflags="$flags" -tags=nogcstats -ldflags=-X=main.mode=audit -o "$tmp/net" "$dir/workerecho/main.go"
    noheap "$tmp/net"
    awk '
    /^TEXT / {fn=$2}
    ($4=="CALL" || $4=="JMP") && $5 !~ /\(SB\)|^0x/ {
        if ($4!="CALL") bad=1
        else if (fn=="runtime.nogcRunDefers(SB)") defers++
        else if (fn=="runtime.nogcRunWorker(SB)") workers++
        else if (fn=="runtime.nogcNetWorker(SB)") handlers++
        else bad=1
    }
    END {exit (bad || defers!=1 || workers!=1 || handlers!=1)}' "$tmp/inspect.s"
    timeout 25 python3 "$dir/workerecho/check.py" "$tmp/net" audit
done
for mode in expiry panic; do
    standalone build -tags=nogcstats -ldflags="-X=main.mode=$mode" -o "$tmp/net" "$dir/workerecho/main.go"
    timeout 15 python3 "$dir/workerecho/check.py" "$tmp/net" "$mode"
done

# User assembly cannot be certified from relocations alone.
mkdir "$tmp/asm"
printf 'module example.org/asm\ngo 1.27\n' >"$tmp/asm/go.mod"
printf 'package main\nfunc blind()\nfunc main(){ blind() }\n' >"$tmp/asm/main.go"
printf '#include "textflag.h"\nTEXT ·blind(SB),NOSPLIT,$0-0\n RET\n' >"$tmp/asm/func_amd64.s"
if (cd "$tmp/asm" && GOWORK=off standalone build -buildvcs=false .) >"$tmp/error" 2>&1; then
    echo "unexpectedly accepted application assembly" >&2
    exit 1
fi
grep -F 'nogc: unaudited application assembly' "$tmp/error"
# Imported application packages must pass the same checks as main.
mkdir "$tmp/asm/lib"
echo 'package main
import "example.org/asm/lib"
func main() { println(lib.F("π")) }' >"$tmp/asm/main.go"
echo 'package lib
import "unicode/utf8"
func F(s string) int { r,_:=utf8.DecodeRuneInString(s); return int(r) }' >"$tmp/asm/lib/lib.go"
modulebuild() {
    (cd "$tmp/asm" && GOWORK=off GOPROXY=off standalone build -buildvcs=false -o "$tmp/module" .)
}
modulebuild
test "$("$tmp/module" 2>&1)" = 960
noheap "$tmp/module"
for body in 'import "unsafe"; var _ unsafe.Pointer' 'import "fmt"; var _ = fmt.Sprint' 'import "strings"; var _ = strings.NewReplacer' 'func init() { println("init") }'; do
    echo "package lib
$body
func F(s string) int { return len(s) }" >"$tmp/asm/lib/lib.go"
    if modulebuild >"$tmp/error" 2>&1; then
        echo "accepted unsupported dependency: $body" >&2
        exit 1
    fi
    grep -E 'nogcstrict: unaudited|nogc: dynamic package initialization' "$tmp/error"
done
echo "standalone packet audit passed"
