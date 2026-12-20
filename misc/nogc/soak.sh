#!/bin/sh
# Copyright 2026 The Go Authors. All rights reserved.
# Use of this source code is governed by a BSD-style
# license that can be found in the LICENSE file.

# Run from any directory. The CSV path is relative to the caller.
set -eu
root=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
: "${STOCK_GO:?Set STOCK_GO to an absolute path to the official Go 1.27.5 binary}"
case "$STOCK_GO" in /*) ;; *) echo "STOCK_GO must be absolute" >&2; exit 2;; esac
export GOEXPERIMENT= GOFLAGS= GOWORK=off GOTOOLCHAIN=local CGO_ENABLED=0
export GOMAXPROCS=${GOMAXPROCS:-2} GOGC=100 GOMEMLIMIT=off
unset GOROOT
stockroot=$("$STOCK_GO" env GOROOT)
if [ "$("$STOCK_GO" version)" != "go version go1.27.5 linux/amd64" ] || [ -e "$stockroot/src/net/http/requestslots_linux_amd64.go" ]; then
    echo "Expected a separate official Go 1.27.5 linux/amd64 build" >&2
    exit 2
fi
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
(
    cd "$root/misc/nogc/botapi"
    "$STOCK_GO" build -mod=readonly -trimpath -o "$tmp/stock" .
    GOEXPERIMENT=hybridgc "$root/bin/go" build -mod=readonly -trimpath -o "$tmp/hybrid" .
)
# Relay termination sent to the shell alone. Keep both executables until
# the controller has flushed its last window and reaped both workers.
"$tmp/stock" -stock "$tmp/stock" -hybrid "$tmp/hybrid" "$@" &
driver=$!
finish() {
    trap '' INT TERM
    kill -TERM "$driver" 2>/dev/null || :
    wait "$driver"
    exit $?
}
trap finish INT TERM
wait "$driver"
