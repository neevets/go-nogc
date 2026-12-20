// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"testing"
	"time"
)

func TestWindow(t *testing.T) {
	var w window
	if w.quantile(999) != 0 {
		t.Fatal("empty window")
	}
	for i := range 1000 {
		d := time.Nanosecond
		switch {
		case i == 999:
			d = 5 * time.Second
		case i == 998:
			d = 10*time.Millisecond + time.Nanosecond
		case i >= 500:
			d = 10 * time.Millisecond
		}
		w.add(i%5, d)
	}
	for q, want := range map[uint64]uint64{500: 1, 990: 10000, 999: 11000, 1000: 5000000} {
		if got := w.quantile(q); got != want {
			t.Errorf("q=%d got %d want %d", q, got, want)
		}
	}
	if w.n != 1000 || w.routes != [5]uint64{200, 200, 200, 200, 200} {
		t.Fatalf("requests=%d routes=%v", w.n, w.routes)
	}
}
