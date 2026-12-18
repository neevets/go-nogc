// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.nogc

package runtime

import "unsafe"

// nogcGrow replaces growslice only for a proven single-owner []byte.
// Keep the original token valid until the replacement contains every byte.
// Empty capacity has a zero token and needs no release.
func nogcGrow(old []byte, n int, token *[3]int) []byte {
	if n < 0 || uintptr(n) > maxAlloc {
		panic("nogc: append overflow")
	}
	capacity := nextslicecap(n, cap(old))
	if uintptr(capacity) > maxAlloc {
		capacity = n
	}
	var next [3]int
	p := nogcRegionSliceOS(n, capacity, &next)
	if len(old) != 0 {
		memmove(p, unsafe.Pointer(&old[0]), uintptr(len(old)))
	}
	nogcRegionReleaseOS(token)
	*token = next
	if nogcStatsEnabled {
		nogcCounts.grows++
	}
	s := slice{array: p, len: n, cap: capacity}
	return *(*[]byte)(unsafe.Pointer(&s))
}

// A table occupies one zeroed region. It contains a header followed by
// capacity chain heads and capacity entries. All links are one-based
// indices, with zero denoting the end of a chain or free list.
type nogcTable struct {
	used, capacity, next, free int
}

type nogcEntry struct {
	key   uint64
	value int64
	next  int
}

func nogcTableFor(token *[3]int) *nogcTable {
	if token[2] != 0 {
		return (*nogcTable)(unsafe.Pointer(uintptr(token[1])))
	}
	i := token[0]
	if i < 0 {
		i = -i
	}
	return (*nogcTable)(unsafe.Pointer(&nogcRegionData[(i-1)*(nogcChunkBytes/8)]))
}

func nogcMapInit(token *[3]int, hint int) {
	capacity := 16
	// A hint never requires reserving an enormous region. Grow on demand.
	for capacity < hint && capacity < 1<<16 {
		capacity *= 2
	}
	nogcMapAlloc(token, capacity)
}

func nogcMapAlloc(token *[3]int, capacity int) *nogcTable {
	const entryBytes = unsafe.Sizeof(nogcEntry{}) + unsafe.Sizeof(int(0))
	if capacity <= 0 || uintptr(capacity) > (maxAlloc-unsafe.Sizeof(nogcTable{}))/entryBytes {
		panic("nogc: map capacity overflow")
	}
	n := int(unsafe.Sizeof(nogcTable{}) + uintptr(capacity)*entryBytes)
	t := (*nogcTable)(nogcRegionSliceOS(n, n, token))
	t.capacity = capacity
	return t
}

func nogcHead(t *nogcTable, key uint64) *int {
	// Mix both halves before selecting a power-of-two bucket.
	key ^= key >> 33
	key *= 0xff51afd7ed558ccd
	key ^= key >> 33
	bucket := uintptr(key) & uintptr(t.capacity-1)
	return (*int)(unsafe.Add(unsafe.Pointer(t), unsafe.Sizeof(*t)+bucket*unsafe.Sizeof(int(0))))
}

func nogcAt(t *nogcTable, i int) *nogcEntry {
	offset := unsafe.Sizeof(*t) + uintptr(t.capacity)*unsafe.Sizeof(int(0))
	return (*nogcEntry)(unsafe.Add(unsafe.Pointer(t), offset+uintptr(i-1)*unsafe.Sizeof(nogcEntry{})))
}

func nogcMapGet(token *[3]int, key uint64) (int64, bool) {
	t := nogcTableFor(token)
	for i := *nogcHead(t, key); i != 0; {
		e := nogcAt(t, i)
		if e.key == key {
			return e.value, true
		}
		i = e.next
	}
	return 0, false
}

func nogcMapRead(token *[3]int, key uint64) int64 {
	v, _ := nogcMapGet(token, key)
	return v
}

func nogcMapLen(token *[3]int) int { return nogcTableFor(token).used }

func nogcMapDelete(token *[3]int, key uint64) {
	t := nogcTableFor(token)
	for link := nogcHead(t, key); *link != 0; {
		i := *link
		e := nogcAt(t, i)
		if e.key == key {
			*link = e.next
			*e = nogcEntry{next: t.free}
			t.free = i
			t.used--
			if nogcStatsEnabled {
				nogcCounts.deletes++
			}
			return
		}
		link = &e.next
	}
}

// Rehash only a full table, so every old entry is live. Relink the
// indices in the new allocation before returning the previous region.
func nogcMapGrow(token *[3]int, old *nogcTable) *nogcTable {
	var next [3]int
	t := nogcMapAlloc(&next, old.capacity*2)
	for i := 1; i <= old.used; i++ {
		src := nogcAt(old, i)
		head := nogcHead(t, src.key)
		*nogcAt(t, i) = nogcEntry{src.key, src.value, *head}
		*head = i
	}
	t.used, t.next = old.used, old.used
	nogcRegionReleaseOS(token)
	*token = next
	if nogcStatsEnabled {
		nogcCounts.rehashes++
	}
	return t
}

// op selects assignment, addition or subtraction. Evaluate both the key
// and right-hand value before changing the table.
func nogcMapStore(token *[3]int, key uint64, value int64, op int) {
	t := nogcTableFor(token)
	head := nogcHead(t, key)
	i := *head
	for i != 0 {
		e := nogcAt(t, i)
		if e.key == key {
			break
		}
		i = e.next
	}
	if i == 0 {
		if t.used == t.capacity {
			t = nogcMapGrow(token, t)
			head = nogcHead(t, key)
		}
		if t.free != 0 {
			i = t.free
			t.free = nogcAt(t, i).next
			if nogcStatsEnabled {
				nogcCounts.reused++
			}
		} else {
			t.next++
			i = t.next
		}
		*nogcAt(t, i) = nogcEntry{key, 0, *head}
		*head = i
		t.used++
	}
	e := nogcAt(t, i)
	switch op {
	case 1:
		e.value += value
	case 2:
		e.value -= value
	default:
		e.value = value
	}
}
