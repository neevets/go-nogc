// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"encoding/json"
	"io"
	"testing"
)

// Separate the server's model construction and JSON work from network
// scheduling, Gateway ingestion and the client's response validation.
func BenchmarkStatusJSON(b *testing.B) {
	c, _ := seeded(b)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := json.Marshal(c.status()); err != nil {
			b.Fatal(err)
		}
	}
}

func encodeCounts(i int) ([]byte, error) {
	m := make(map[string]int, 8)
	m["eu"] = i
	m["us"] = i + 1
	return json.Marshal(m)
}

func encodeServices(w io.Writer, i int) error {
	m := make(map[string]ServiceInfo)
	m["api"] = ServiceInfo{Ready: true, Shards: []int{i, i + 1}}
	return json.NewEncoder(w).Encode(m)
}

// These two local maps have a different lifetime from the maps returned
// by cache.status. Keep the end-to-end benchmark unchanged.
func BenchmarkLocalMap(b *testing.B) {
	b.Run("Counts", func(b *testing.B) {
		i := 0
		b.ReportAllocs()
		for b.Loop() {
			if _, err := encodeCounts(i); err != nil {
				b.Fatal(err)
			}
			i++
		}
	})
	b.Run("Services", func(b *testing.B) {
		i := 0
		b.ReportAllocs()
		for b.Loop() {
			if err := encodeServices(io.Discard, i); err != nil {
				b.Fatal(err)
			}
			i++
		}
	})
}
