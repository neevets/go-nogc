#!/bin/sh
# Copyright 2026 The Go Authors. All rights reserved.
# Use of this source code is governed by a BSD-style
# license that can be found in the LICENSE file.

# Run from GOROOT with a normal host toolchain on linux/amd64.
set -eu
export GOROOT="$PWD" GOTOOLCHAIN=local GOFLAGS= GOEXPERIMENT=
go="$GOROOT/bin/go"
CGO_ENABLED=0 GOEXPERIMENT=processheap "$go" test -count=5 -tags=httpownershiptest -run '^TestHTTPPrivate' net/http

# The race runtime requires cgo, which the processheap linker rejects.
# Enable the same proof and HTTP slots in a race-instrumented Go runtime.
log=$(mktemp)
trap 'rm -f "$log"' EXIT
if ! CGO_ENABLED=1 "$go" test -race -count=5 -tags=httpownershiptest -gcflags='net/http=-d=httpownership=1' -run '^TestHTTPPrivate' net/http >"$log" 2>&1; then
    cat "$log" >&2
    exit 1
fi
tail -1 "$log"
