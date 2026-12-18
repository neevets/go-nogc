// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

var pointer *int

func main() {
	defer println("unexpected unwind")
	println(*pointer)
}
