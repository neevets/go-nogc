// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.hybridgc && goexperiment.jsonv2

package json

import (
	"bytes"
	"io"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestHybridJSONSlot(t *testing.T) {
	var slot any
	text := make([]byte, 0, 4096)
	for _, input := range []string{
		`{"name":"a","name":"b","id":"17"} {"name":"later"}`,
		`{"name":"a\u003cb","present":true}`, `null`, `{}`,
		`{"name":"` + strings.Repeat("x", 5000) + `"}`,
		`{"name":"partial","present":42}`, `{"id":7}`,
		`{"name":`, `{"present":tru}`, "", `{"name":"ok"}`,
	} {
		text = text[:0]
		want := httpJSONRecord{"before", 2, false}
		got := want
		wantErr := NewDecoder(strings.NewReader(input)).Decode(&want)
		err := httpDecodeSlot(strings.NewReader(input), &got, &text, &slot)
		if got != want || reflect.TypeOf(err) != reflect.TypeOf(wantErr) || err != nil && err.Error() != wantErr.Error() {
			t.Fatalf("got %+v %v, want %+v %v", got, err, want, wantErr)
		}
		if err != nil {
			if slot != nil {
				t.Fatal("failed decoder returned to cache")
			}
			continue
		}
		prev := slot
		runtime.GC()
		var out bytes.Buffer
		if err := httpEncodeToSlot(&out, got, &slot); err != nil {
			t.Fatal(err)
		}
		b, _ := Marshal(want)
		if out.String() != string(b)+"\n" || prev == nil || prev != slot || !reflect.ValueOf(slot.(*httpScratch).ptr).Elem().IsZero() {
			t.Fatal("broken slot reuse or retained value")
		}
	}
}

func TestHybridJSONReentry(t *testing.T) {
	var slot any
	outer := httpJSONRecord{Name: "outer"}
	if err := httpEncodeToSlot(io.Discard, outer, &slot); err != nil {
		t.Fatal(err)
	}
	first := slot
	w := httpJSONWriter(func(p []byte) (int, error) {
		if slot != nil {
			t.Fatal("cache exposes in-flight record")
		}
		var buf bytes.Buffer
		if err := httpEncodeToSlot(&buf, httpJSONRecord{Name: "inner"}, &slot); err != nil {
			t.Fatal(err)
		}
		runtime.GC()
		if slot == first || !bytes.Contains(p, []byte("outer")) || !strings.Contains(buf.String(), "inner") {
			t.Fatal("nested overwrite")
		}
		return len(p), nil
	})
	if err := httpEncodeToSlot(w, outer, &slot); err != nil || slot != first {
		t.Fatalf("restore: %v", err)
	}
	if err := httpEncodeToSlot(io.Discard, httpJSONRecord{Name: strings.Repeat("z", 65537)}, &slot); err != nil || slot != nil {
		t.Fatal("large buffer cached")
	}
}
