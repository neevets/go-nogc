// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.jsonv2 && (goexperiment.processheap || goexperiment.hybridgc || race)

package json

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

type httpJSONRecord struct {
	Name    string `json:"name"`
	ID      int    `json:"id,string"`
	Present bool   `json:"present,omitempty"`
}

type httpJSONWriter func([]byte) (int, error)

func (f httpJSONWriter) Write(b []byte) (int, error) { return f(b) }

func TestHTTPEncode(t *testing.T) {
	var out bytes.Buffer
	for i := range 256 {
		v := httpJSONRecord{strings.Repeat("x", i) + "<&>\xff", i, i%2 == 0}
		want, err := Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		out.Reset()
		if err := httpEncodeTo(&out, v); err != nil || out.String() != string(want)+"\n" {
			t.Fatalf("iteration %d: %q, err=%v", i, out.String(), err)
		}
	}
	// A writer may re-enter the same call site before the first Write
	// returns. The pool must not publish the in-flight value.
	outer := httpJSONRecord{Name: "outer"}
	inner := httpJSONRecord{Name: "inner"}
	reenter := httpJSONWriter(func(b []byte) (int, error) {
		out.Reset()
		if err := httpEncodeTo(&out, inner); err != nil {
			return 0, err
		}
		if !bytes.Contains(b, []byte("outer")) || !strings.Contains(out.String(), "inner") {
			t.Fatal("nested write changed response")
		}
		return 0, io.ErrClosedPipe
	})
	if err := httpEncodeTo(reenter, outer); err != io.ErrClosedPipe {
		t.Fatalf("writer error = %v", err)
	}
}
