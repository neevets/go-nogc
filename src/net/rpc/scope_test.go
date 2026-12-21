// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build (goexperiment.hybridgc || goexperiment.processheap) && linux && amd64

package rpc

import (
	"net"
	"testing"
	_ "unsafe" // for go:linkname
)

//go:linkname scopeActive runtime.scopeActive
func scopeActive() bool

type ScopeProbe struct{}

func (ScopeProbe) Active(_ int, reply *bool) error {
	*reply = scopeActive()
	return nil
}

func TestCallRunsAsUnitOfWork(t *testing.T) {
	server := NewServer()
	if err := server.Register(ScopeProbe{}); err != nil {
		t.Fatal(err)
	}
	cli, srv := net.Pipe()
	go server.ServeConn(srv)
	client := NewClient(cli)
	defer client.Close()
	for i := range 3 {
		var active bool
		if err := client.Call("ScopeProbe.Active", i, &active); err != nil {
			t.Fatal(err)
		}
		if !active {
			t.Fatalf("call %d ran outside a unit of work", i)
		}
	}
	if scopeActive() {
		t.Fatal("the client goroutine was left inside a unit of work")
	}
}
