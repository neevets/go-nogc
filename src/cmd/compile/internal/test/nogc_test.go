// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package test

import "testing"

//go:noinline
func packet(n int) byte {
	b := make([]byte, n)
	header := b[:4]
	b[0] = 7
	return header[0] + b[n-1]
}

//go:noinline
func boundedPacket(size int) byte {
	n := size & 2047
	b := make([]byte, n)
	header := b[:4]
	b[0] = 7
	return header[0] + b[n-1]
}

//go:noinline
func reusedPacket(buf []byte, n int) byte {
	b := buf[:n:n]
	clear(b)
	header := b[:4]
	b[0] = 7
	return header[0] + b[n-1]
}

//go:noinline
func retainedHeader(n int) []byte {
	b := make([]byte, n)
	return b[:4]
}

func TestNoGCPacket(t *testing.T) {
	for n := 4; n < 2048; n++ {
		if got, want := boundedPacket(n), packet(n); got != want || got != 7 {
			t.Fatalf("n=%d: bounded=%d, dynamic=%d, want 7", n, got, want)
		}
	}
	a, b := retainedHeader(1500), retainedHeader(1500)
	a[0] = 1
	if b[0] != 0 || cap(a) != 1500 {
		t.Fatal("returned views must retain independent backing storage")
	}
}

func BenchmarkNoGCPacket(b *testing.B) {
	for _, size := range []struct {
		name string
		n    int
	}{{"32", 32}, {"33", 33}, {"1500", 1500}} {
		b.Run(size.name, func(b *testing.B) {
			b.Run("dynamic", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					packet(size.n)
				}
			})
			b.Run("bounded", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					boundedPacket(size.n)
				}
			})
			b.Run("reuse", func(b *testing.B) {
				buf := make([]byte, size.n)
				b.ReportAllocs()
				for b.Loop() {
					reusedPacket(buf, size.n)
				}
			})
		})
	}
}
