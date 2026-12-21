// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.hybridgc || goexperiment.processheap

package scope_test

import (
	"bytes"
	"runtime"
	"scope"
	"strconv"
	"sync"
	"testing"
)

const hasArena = runtime.GOOS == "linux" && runtime.GOARCH == "amd64"

var sink int

// Standard library tests are compiled without region sites, so these
// tests check the unit of work itself. The program in
// cmd/compile/internal/test/testdata/nogc/scope checks real loans.
//
//go:noinline
func fill(n int, b byte) int {
	buf := make([]byte, n)
	for i := range buf {
		buf[i] = b
	}
	return bytes.Count(buf, []byte{b})
}

func TestRunCallsFunction(t *testing.T) {
	called := false
	scope.Run(func() { called = true })
	if !called {
		t.Fatal("Run did not call its function")
	}
}

func TestActive(t *testing.T) {
	if scope.Active() {
		t.Fatal("Active outside Run")
	}
	var inside bool
	scope.Run(func() { inside = scope.Active() })
	if inside != hasArena {
		t.Fatalf("Active inside Run = %v, want %v", inside, hasArena)
	}
	if scope.Active() {
		t.Fatal("Active after Run returned")
	}
}

func TestNested(t *testing.T) {
	depth := 0
	scope.Run(func() {
		scope.Run(func() {
			depth = 2
			if scope.Active() != hasArena {
				t.Error("inner Run lost the outer unit of work")
			}
		})
		if scope.Active() != hasArena {
			t.Error("inner Run ended the outer unit of work")
		}
	})
	if depth != 2 || scope.Active() {
		t.Fatalf("depth = %d, active = %v", depth, scope.Active())
	}
}

func TestPanicEndsUnit(t *testing.T) {
	func() {
		defer func() {
			if r := recover(); r != "boom" {
				t.Fatalf("recover() = %v, want boom", r)
			}
		}()
		scope.Run(func() {
			sink = fill(3000, 'p')
			panic("boom")
		})
	}()
	if scope.Active() {
		t.Fatal("Active after a panic left Run")
	}
	// A new unit of work must start cleanly after the panic.
	scope.Run(func() { sink = fill(3000, 'q') })
}

func TestGoroutineDoesNotInherit(t *testing.T) {
	var wg sync.WaitGroup
	var child bool
	scope.Run(func() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			child = scope.Active()
			sink = fill(5000, 'c')
		}()
		wg.Wait()
	})
	if child {
		t.Fatal("a goroutine started by Run inherited the unit of work")
	}
}

// TestMessageLoop drives the pattern of a WebSocket reader or a queue
// consumer: one goroutine, one unit of work per message, buffers of
// different sizes, and results that must survive each unit of work.
func TestMessageLoop(t *testing.T) {
	var kept []string
	for i := range 2000 {
		n := 100 + i%7000
		scope.Run(func() {
			if got := fill(n, byte('a'+i%26)); got != n {
				t.Fatalf("message %d: fill = %d, want %d", i, got, n)
			}
			if i%500 == 0 {
				kept = append(kept, strconv.Itoa(n))
			}
		})
	}
	want := []string{"100", "600", "1100", "1600"}
	if len(kept) != len(want) {
		t.Fatalf("kept %d results, want %d", len(kept), len(want))
	}
	for i := range want {
		if kept[i] != want[i] {
			t.Fatalf("kept[%d] = %q, want %q", i, kept[i], want[i])
		}
	}
}
