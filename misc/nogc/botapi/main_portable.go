// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build darwin || windows

package main

import (
	"flag"
	"log"
)

// Only the paired controller needs Linux process controls and smaps_rollup.
func main() {
	worker := flag.Bool("worker", false, "serve the fixture on loopback")
	flag.Parse()
	if !*worker {
		log.Fatal("use -worker on this platform; the paired controller requires Linux")
	}
	if err := serve(); err != nil {
		log.Fatal(err)
	}
}
