// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package test

import "testing"

// BenchmarkNoGCParallel compares dynamically sized local buffers with
// one reusable buffer per worker. Use -cpu to vary the number of workers.
func BenchmarkNoGCParallel(b *testing.B) {
	b.Run("dynamic", func(b *testing.B) {
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				packet(1500)
			}
		})
	})
	b.Run("reuse", func(b *testing.B) {
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			buf := make([]byte, 1500)
			for pb.Next() {
				reusedPacket(buf, 1500)
			}
		})
	})
}
