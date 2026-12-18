// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package test

import (
	"runtime"
	"strconv"
	"sync"
	"testing"
)

//go:noinline
func holdRegion(n int, tag byte, ready chan<- bool, resume <-chan struct{}) bool {
	b := make([]byte, n)
	b[0], b[n-1] = tag, ^tag
	ready <- true
	<-resume
	return b[0] == tag && b[n-1] == ^tag
}

func TestNoGCRegionConcurrent(t *testing.T) {
	// Keep multiple activations alive and force a GC
	// while each goroutine still owns its backing array.
	const workers = 48
	ready := make(chan bool, workers)
	done := make(chan bool, workers)
	resume := make(chan struct{})
	for i := range workers {
		go func() { done <- holdRegion(1500, byte(i+1), ready, resume) }()
	}
	for range workers {
		<-ready
	}
	runtime.GC()
	close(resume)
	for range workers {
		if !<-done {
			t.Error("overlapping live buffers")
		}
	}
}

//go:noinline
func mixedRegion(sizes []int, tag byte, ready chan<- struct{}, resume []chan struct{}) bool {
	ok := true
	for step, n := range sizes {
		b := make([]byte, n)
		for i := range b {
			if b[i] != 0 {
				ok = false
			}
			b[i] = tag
		}
		ready <- struct{}{}
		<-resume[step]
		for _, v := range b {
			if v != tag {
				ok = false
			}
		}
	}
	return ok
}

func TestNoGCRegionMixedSizes(t *testing.T) {
	// Force size-class transitions while other goroutines hold buffers.
	// Check all bytes, including boundaries.
	const workers = 48
	sizes := []int{2048, 2049, 65536, 65537, 1500, 33}
	ready := make(chan struct{}, workers)
	resume := make([]chan struct{}, len(sizes))
	for i := range resume {
		resume[i] = make(chan struct{})
	}
	done := make(chan bool, workers)
	for i := range workers {
		go func() {
			path := sizes
			if i%2 == 0 {
				path = []int{1500, 2048, 1500, 65536, 2049, 2048}
			}
			done <- mixedRegion(path, byte(i+1), ready, resume)
		}()
	}
	for step := range sizes {
		for range workers {
			<-ready
		}
		close(resume[step])
	}
	for range workers {
		if !<-done {
			t.Error("overlapping or stale storage across size changes")
		}
	}
}

// BenchmarkNoGCPressure measures allocations per batch, not per packet.
// The barrier keeps all buffers alive together even on a single CPU.
// Reuse the goroutines and channels to keep setup out of the counters.
func BenchmarkNoGCPressure(b *testing.B) {
	for _, workload := range []struct{ small, large int }{{8, 0}, {16, 0}, {17, 0}, {32, 0}, {48, 0}, {40, 8}} {
		workers := workload.small + workload.large
		name := strconv.Itoa(workers)
		if workload.large != 0 {
			name = "mixed"
		}
		b.Run(name, func(b *testing.B) {
			start := make(chan struct{})
			ready := make(chan bool, workers)
			resume := make(chan struct{})
			done := make(chan bool, workers)
			var wg sync.WaitGroup
			for i := range workers {
				wg.Go(func() {
					size := 1500
					if i >= workload.small {
						size = 65536
					}
					for range start {
						done <- holdRegion(size, byte(i+1), ready, resume)
					}
				})
			}
			defer func() {
				close(start)
				wg.Wait()
			}()
			b.ReportAllocs()
			for b.Loop() {
				for range workers {
					start <- struct{}{}
				}
				for range workers {
					<-ready
				}
				for range workers {
					resume <- struct{}{}
				}
				for range workers {
					if !<-done {
						b.Fatal("overlapping live buffers")
					}
				}
			}
		})
	}
}

//go:noinline
func regionViews(n int) bool {
	a := make([]byte, n)
	b := make([]byte, n)
	header := a[1:4]
	a[1], b[1] = 23, 42
	runtime.Gosched()
	return header[0] == 23 && b[1] == 42 && &header[0] == &a[1]
}

func TestNoGCRegionViews(t *testing.T) {
	for _, n := range []int{32, 33, 1500, 65536, 65537} {
		if !regionViews(n) {
			t.Fatalf("lost slice identity at size %d", n)
		}
	}
}

//go:noinline
func regionLoop(sizes []int) bool {
	for _, n := range sizes {
		b := make([]byte, 0, n)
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

func TestNoGCRegionLoop(t *testing.T) {
	if !regionLoop([]int{2048, 0, 4, 1024, 65537, 4096, 65536, 33}) {
		t.Fatal("buffer reused without clearing its full capacity")
	}
}

//go:noinline
func regionPanic(n int) {
	b := make([]byte, n)
	b[0] = 8
	panic(42)
}

func TestNoGCRegionUnwind(t *testing.T) {
	for range 40 {
		func() {
			defer func() {
				if v := recover(); v != 42 {
					t.Fatalf("unexpected panic value %v", v)
				}
			}()
			regionPanic(1500)
		}()
	}
}
