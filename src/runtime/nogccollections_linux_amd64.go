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

func nogcMapInit(token *[3]int, hint int)     { nogcTableInit(token, hint, false) }
func nogcTextMapInit(token *[3]int, hint int) { nogcTableInit(token, hint, true) }
func nogcTableInit(token *[3]int, hint int, text bool) {
	capacity := 16
	// A hint never requires reserving an enormous region. Grow on demand.
	for capacity < hint && capacity < 1<<16 {
		capacity *= 2
	}
	nogcMapAlloc(token, capacity, text)
}

func nogcMapAlloc(token *[3]int, capacity int, text bool) *nogcTable {
	entryBytes := unsafe.Sizeof(nogcEntry{}) + unsafe.Sizeof(int(0))
	if text {
		entryBytes += unsafe.Sizeof(nogcTextKey{})
	}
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

// String maps add a pointer-free key array after the normal entries.
// Hash equality alone never implies key equality. Length is in bytes.
type nogcTextKey struct {
	n    uint8
	data [64]byte
}

func nogcKeyAt(t *nogcTable, i int) *nogcTextKey {
	offset := unsafe.Sizeof(*t) + uintptr(t.capacity)*(unsafe.Sizeof(int(0))+unsafe.Sizeof(nogcEntry{}))
	return (*nogcTextKey)(unsafe.Add(unsafe.Pointer(t), offset+uintptr(i-1)*unsafe.Sizeof(nogcTextKey{})))
}
func nogcKeyHash(s string) uint64 {
	h := uint64(14695981039346656037)
	for i := 0; i < len(s); i++ {
		h = (h ^ uint64(s[i])) * 1099511628211
	}
	return h
}
func nogcKeyEqual(t *nogcTable, i int, s string) bool {
	k := nogcKeyAt(t, i)
	if int(k.n) != len(s) {
		return false
	}
	for j := 0; j < len(s); j++ {
		if k.data[j] != s[j] {
			return false
		}
	}
	return true
}
func nogcTextMapGet(token *[3]int, s string) (int64, bool) {
	if len(s) > 64 {
		return 0, false
	}
	return nogcTableGet(token, nogcKeyHash(s), s, true)
}
func nogcTextMapRead(token *[3]int, s string) int64      { v, _ := nogcTextMapGet(token, s); return v }
func nogcMapGet(token *[3]int, key uint64) (int64, bool) { return nogcTableGet(token, key, "", false) }
func nogcTableGet(token *[3]int, key uint64, s string, text bool) (int64, bool) {
	t := nogcTableFor(token)
	for i := *nogcHead(t, key); i != 0; {
		e := nogcAt(t, i)
		if e.key == key && (!text || nogcKeyEqual(t, i, s)) {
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

func nogcMapDelete(token *[3]int, key uint64) { nogcTableDelete(token, key, "", false) }
func nogcTextMapDelete(token *[3]int, s string) {
	if len(s) <= 64 {
		nogcTableDelete(token, nogcKeyHash(s), s, true)
	}
}
func nogcTableDelete(token *[3]int, key uint64, s string, text bool) {
	t := nogcTableFor(token)
	for link := nogcHead(t, key); *link != 0; {
		i := *link
		e := nogcAt(t, i)
		if e.key == key && (!text || nogcKeyEqual(t, i, s)) {
			*link = e.next
			if text {
				*nogcKeyAt(t, i) = nogcTextKey{}
			}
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
func nogcMapGrow(token *[3]int, old *nogcTable, text bool) *nogcTable {
	var next [3]int
	t := nogcMapAlloc(&next, old.capacity*2, text)
	for i := 1; i <= old.used; i++ {
		src := nogcAt(old, i)
		if text {
			*nogcKeyAt(t, i) = *nogcKeyAt(old, i)
		}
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
	nogcTableStore(token, key, value, op, "", false)
}
func nogcTextMapStore(token *[3]int, s string, value int64, op int) {
	if len(s) > 64 {
		panic("nogc: map key exceeds 64 bytes")
	}
	nogcTableStore(token, nogcKeyHash(s), value, op, s, true)
}
func nogcTableStore(token *[3]int, key uint64, value int64, op int, s string, text bool) {
	t := nogcTableFor(token)
	head := nogcHead(t, key)
	i := *head
	for i != 0 {
		e := nogcAt(t, i)
		if e.key == key && (!text || nogcKeyEqual(t, i, s)) {
			break
		}
		i = e.next
	}
	if i == 0 {
		if t.used == t.capacity {
			t = nogcMapGrow(token, t, text)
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
		if text {
			k := nogcKeyAt(t, i)
			k.n = uint8(len(s))
			copy(k.data[:], s)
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
