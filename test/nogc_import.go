// errorcheck -d=nogcstrict=2

// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import _ "fmt"    // ERROR "nogcstrict: unaudited dependency .fmt."
import _ "unsafe" // ERROR "nogcstrict: unaudited dependency .unsafe."

func main() {}
