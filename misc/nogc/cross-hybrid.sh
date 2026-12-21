#!/bin/sh
# Run from the fork root. Build real workloads and verify local-map lowering.
set -eu
go="$PWD/bin/go"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export GOEXPERIMENT=hybridgc CGO_ENABLED=0 GOTOOLCHAIN=local GOWORK=off
for target in darwin/arm64 darwin/amd64 linux/arm64 windows/amd64; do
    export GOOS=${target%/*} GOARCH=${target#*/}
    echo "$target"
    "$go" build -o "$tmp/api" misc/nogc/api/main.go
    (cd misc/nogc/botapi && "$go" build -mod=readonly -o "$tmp/botapi" .)
    "$go" build -o "$tmp/maps" src/cmd/compile/internal/test/testdata/nogc/hybridmap/main.go
    "$go" tool nm "$tmp/maps" > "$tmp/symbols"
    grep ' T runtime.hybridMapGet$' "$tmp/symbols"
    "$go" build -o "$tmp/packet" src/cmd/compile/internal/test/testdata/nogc/packet/main.go
    "$go" tool nm "$tmp/packet" > "$tmp/symbols"
    grep ' T runtime.nogcRegionSlice$' "$tmp/symbols"
    "$go" tool nm "$tmp/api" > "$tmp/symbols"
    if grep -E ' T (net.httpAcceptTCP|runtime.nogcRegionSliceOS)$' "$tmp/symbols"; then
        echo "Linux/amd64 helper leaked into $target" >&2
        exit 1
    fi
    wc -c "$tmp/api" "$tmp/botapi"
done
