// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package test

import (
	"runtime"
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
	// Keep more activations alive than there are slots and force a GC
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
