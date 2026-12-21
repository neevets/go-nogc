// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.hybridgc

package runtime

import (
	"internal/abi"
	"internal/runtime/maps"
	"unsafe"
)

// Pin only for the slot exchange. No pin survives a call into JSON,
// a clear, an allocation or any user code. The releasing P may differ.
func hybridMapGet(t *abi.MapType, token *[2]unsafe.Pointer) unsafe.Pointer {
	var m *maps.Map
	mp := acquirem()
	slot := &mp.p.ptr().hybridMaps[t.Hash&3]
	if slot.typ == t {
		m = slot.m
		slot.m = nil
	}
	releasem(mp)
	if m == nil {
		m = maps.NewEmptyMap()
	} else if raceenabled {
		raceacquire(unsafe.Pointer(m))
	}
	token[0], token[1] = unsafe.Pointer(t), unsafe.Pointer(m)
	return unsafe.Pointer(m)
}

func hybridMapPut(token *[2]unsafe.Pointer) {
	t, m := (*abi.MapType)(token[0]), (*maps.Map)(token[1])
	token[0], token[1] = nil, nil
	if m == nil || !m.IsSmall() {
		return
	}
	// Typed clearing drops strings and slice backing stores with the
	// ordinary write barriers. Never cache a grown directory.
	m.Clear(t)
	if raceenabled {
		racerelease(unsafe.Pointer(m))
	}
	mp := acquirem()
	slot := &mp.p.ptr().hybridMaps[t.Hash&3]
	slot.typ, slot.m = t, m
	releasem(mp)
}
