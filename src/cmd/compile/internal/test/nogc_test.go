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

//go:noinline
func checkZeroedCapacity(n int) bool {
	type buffer []byte
	for range 3 {
		b := make(buffer, 0, n&2047)
		if b == nil || len(b) != 0 || cap(b) != n {
			return false
		}
		all := b[:cap(b)]
		for i, v := range all {
			if v != 0 {
				return false
			}
			all[i] = 0xff
		}
	}
	return true
}

func TestNoGCZeroedCapacity(t *testing.T) {
	for n := range 2048 {
		if !checkZeroedCapacity(n) {
			t.Fatalf("incorrect length, capacity or zeroing at n=%d", n)
		}
	}
}

//go:noinline
func limitedPacket(n, c int) (length, capacity int, panicked bool) {
	defer func() { panicked = recover() != nil }()
	b := make([]byte, n, min(c, 1500))
	return len(b), cap(b), false
}

func TestNoGCLimits(t *testing.T) {
	for _, n := range []int{-1, 0, 1, 32, 33, 1499, 1500, 1501} {
		for _, c := range []int{-1, 0, 32, 33, 1500, 2000} {
			want := min(c, 1500)
			l, k, panicked := limitedPacket(n, c)
			if panicked != (n < 0 || n > want) || !panicked && (l != n || k != want) {
				t.Fatalf("n=%d c=%d: len=%d cap=%d panic=%v", n, c, l, k, panicked)
			}
		}
	}
}

//go:noinline
func packetSize(calls *int) uint8 {
	*calls++
	return 255
}

func TestNoGCSizeEffects(t *testing.T) {
	var calls int
	b := make([]byte, packetSize(&calls))
	if calls != 1 || len(b) != 255 || cap(b) != 255 || b[254] != 0 {
		t.Fatalf("calls=%d len=%d cap=%d", calls, len(b), cap(b))
	}
}
