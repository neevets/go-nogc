// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.processheap || goexperiment.hybridgc

package http

import (
	"reflect"
	"testing"
)

func TestRequestArenaSnapshot(t *testing.T) {
	for _, test := range []struct {
		h      Header
		pooled bool
	}{
		{nil, false},
		{Header{"Nil": nil, "Empty": {}, "Multi": {"a", "b"}}, true},
		{Header{"A": make([]string, 16)}, true},
		{Header{"A": make([]string, 17)}, false},
		{Header{"A": nil, "B": nil, "C": nil, "D": nil, "E": nil, "F": nil, "G": nil, "H": nil, "I": nil}, false},
	} {
		func() {
			w := new(response)
			w.arena.begin()
			defer w.arena.end(w)
			want := test.h.Clone()
			w.cw.header = w.arena.snapshot(test.h)
			if (w.arena.headers != nil) != test.pooled {
				t.Fatal("wrong snapshot class")
			}
			for k, vs := range test.h {
				for i := range vs {
					vs[i] = "changed"
				}
				delete(test.h, k)
			}
			if !reflect.DeepEqual(w.cw.header, want) {
				t.Fatalf("got %#v, want %#v", w.cw.header, want)
			}
			w.arena.end(w)
			if w.arena.active || w.arena.headers != nil || test.pooled && w.cw.header != nil {
				t.Fatal("live snapshot after cleanup")
			}
		}()
	}
}
