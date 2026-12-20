// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.hybridgc && goexperiment.jsonv2

package json

import (
	"bytes"
	"io"
	"reflect"
	"strings"
	"testing"
)

type testGuild struct {
	Name  string
	Count int
	Ready bool
}
type testGuilds struct {
	Guilds []testGuild
	Roles  []string
	Codes  []int
	Flags  []bool
}

const sampleGuilds = `{"Guilds":[{"Name":"one","Count":1,"Ready":true},{"Name":"two","Count":2,"Ready":false}],"Roles":["a","b"],"Codes":[1,2,3]}`

func TestHybridSliceRoundTrip(t *testing.T) {
	var slot any
	text := make([]byte, 0, 4096)
	for _, input := range []string{sampleGuilds, `{"Roles":[],"Codes":null,"Flags":[true,false]}`, `{"Guilds":[{"Name":"a"}],"Guilds":[{"Count":2}]}`, `{"Roles":["<a>","\\u003c"]}`, `{"Roles":["partial"],"Codes":["bad"]}`, `{"Guilds":[`, "null", `{}`, sampleGuilds} {
		clear(text)
		text = text[:0]
		var got, want testGuilds
		ref := NewDecoder(strings.NewReader(input)).Decode(&want)
		err := httpDecodeSlot(strings.NewReader(input), &got, &text, &slot)
		if !reflect.DeepEqual(got, want) || reflect.TypeOf(err) != reflect.TypeOf(ref) || err != nil && err.Error() != ref.Error() {
			t.Fatalf("%s: got %+v %v want %+v %v", input, got, err, want, ref)
		}
		if err != nil {
			if slot != nil {
				t.Fatal("cached failed decode")
			}
			continue
		}
		var a, b bytes.Buffer
		if err := httpEncodeToSlot(&a, got, &slot); err != nil {
			t.Fatal(err)
		}
		if err := NewEncoder(&b).Encode(want); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(a.Bytes(), b.Bytes()) || slot == nil || !reflect.ValueOf(slot.(*httpScratch).ptr).Elem().IsZero() {
			t.Fatalf("output or retention: %s", a.Bytes())
		}
	}
}

func BenchmarkHybridSlices(b *testing.B) {
	for _, name := range []string{"ordinary", "slot"} {
		b.Run(name, func(b *testing.B) {
			var slot any
			var r strings.Reader
			text := make([]byte, 0, 4096)
			b.ReportAllocs()
			for b.Loop() {
				r.Reset(sampleGuilds)
				var v testGuilds
				if name == "ordinary" {
					if err := NewDecoder(&r).Decode(&v); err != nil {
						b.Fatal(err)
					}
					if err := NewEncoder(io.Discard).Encode(v); err != nil {
						b.Fatal(err)
					}
				} else {
					if err := httpDecodeSlot(&r, &v, &text, &slot); err != nil {
						b.Fatal(err)
					}
					if err := httpEncodeToSlot(io.Discard, v, &slot); err != nil {
						b.Fatal(err)
					}
					clear(text)
					text = text[:0]
				}
			}
		})
	}
}
