// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

var leaked []byte

func unsafeConstructor(n int) []byte {
	b := make([]byte, n)
	leaked = b
	return b[:4]
}

func main() { println(unsafeConstructor(1500)[0]) }
