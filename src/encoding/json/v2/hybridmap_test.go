// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.hybridgc && goexperiment.jsonv2

package json

import (
	"reflect"
	"testing"
)

func TestHybridMapEncoding(t *testing.T) {
	for _, tt := range []struct {
		v    any
		want string
	}{
		{map[string]int{"z": -2, "a": 0}, `{"a":0,"z":-2}`},
		{map[string]string{"z": "\n", "a": "\""}, `{"a":"\"","z":"\n"}`},
		{map[string]int{}, `{}`},
	} {
		got, err := Marshal(tt.v, Deterministic(true))
		if err != nil || string(got) != tt.want {
			t.Errorf("Marshal got %q %v want %q", got, err, tt.want)
		}
	}
	fn := MarshalFunc(func(int) ([]byte, error) { return []byte("42"), nil })
	got, err := Marshal(map[string]int{"a": 1, "b": 2}, Deterministic(true), WithMarshalers(fn))
	if err != nil || string(got) != `{"a":42,"b":42}` {
		t.Fatalf("custom values %s %v", got, err)
	}
}

func TestHybridArrayHint(t *testing.T) {
	for in, want := range map[string]int{
		"": 1, "1]": 1, "1,22]": 2, "1,2,3]": 4, `"x","y"]`: 2, `"x","y","z"]`: 4,
		`"x","y`: 1, `"x","\n"]`: 1, "1,[]]": 1, "1,2,3,4,5]": 1, "1, 2]": 1,
	} {
		if n := shortArrayHint([]byte(in)); n != want {
			t.Errorf("%q hint=%d want %d", in, n, want)
		}
	}
	for _, s := range []string{`["a","b","c"]`, `["a","b"]`, `["x","y","z","w"]`} {
		var a []string
		if err := Unmarshal([]byte(s), &a); err != nil {
			t.Fatal(err)
		}
		var b []string
		for _, v := range a {
			b = append(b, v)
		}
		if !reflect.DeepEqual(a, b) || cap(a) != cap(b) {
			t.Fatalf("unexpected capacity %d for %s", cap(a), s)
		}
	}
}
