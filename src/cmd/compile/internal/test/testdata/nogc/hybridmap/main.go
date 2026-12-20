// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// A normal application package, so the compiler can apply the post-escape
// optimization. hybridgc.sh checks the exact set of certified sites.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"runtime"
	"strconv"
	"sync"
)

type service struct {
	Ready  bool
	Shards []int
}

func counts(key string, n int) ([]byte, error) {
	if n < 0 {
		return nil, nil
	}
	m := make(map[string]int, 8)
	if len(m) != 0 {
		panic("dirty counts")
	}
	for i := range n {
		m[key+strconv.Itoa(i)] = i
	}
	return json.Marshal(m)
}

func services(w io.Writer, key string, i int) error {
	m := make(map[string]service)
	m[key] = service{true, []int{i, i + 1}}
	return json.NewEncoder(w).Encode(m)
}

func record(key string) ([]byte, error) {
	m := make(map[string]string)
	m[key] = "value"
	return json.Marshal(struct{ Labels map[string]string }{Labels: m})
}

type keep struct{ m map[string]int }

func (k *keep) Encode(v any) error { k.m = v.(map[string]int); return nil }
func lookalike(k *keep) {
	m := make(map[string]int)
	m["kept"] = 10
	k.Encode(m)
	json.Marshal(m)
}

// Empty maps after an early return, nested encoding, panic and GC must
// never retain data from another invocation.
type sink struct{ fail bool }

func (s sink) Write(p []byte) (int, error) {
	if s.fail {
		panic("probe")
	}
	if err := services(io.Discard, "inner", 2); err != nil {
		panic(err)
	}
	runtime.GC()
	return len(p), nil
}

func unwinding() {
	defer func() {
		if recover() != "probe" {
			panic("recovery failed")
		}
	}()
	services(sink{true}, "boom", 1)
}

var saved map[string]int

func publish() {
	m := make(map[string]int)
	m["saved"] = 5
	saved = m
	json.Marshal(m)
}
func alias() map[string]int {
	m := make(map[string]int)
	a := m
	m["alias"] = 6
	json.Marshal(m)
	return a
}
func send(ch chan map[string]int) {
	m := make(map[string]int)
	m["channel"] = 7
	json.Marshal(m)
	ch <- m
}
func closure() func() int {
	m := make(map[string]int)
	m["closure"] = 8
	json.Marshal(m)
	return func() int { return m["closure"] }
}

type named map[string]int

func (m named) MarshalJSON() ([]byte, error) { saved = m; return []byte("{}"), nil }
func custom() {
	m := make(named)
	m["custom"] = 9
	json.Marshal(m)
}

//go:noinline
func snapshot(data []byte) bool {
	s := string(data)
	data[0] = 'X'
	runtime.GC()
	return s[0] == 'A' && len(s) == len(data)
}

//go:noinline
func compare(a, b []byte, m map[string]int) bool {
	return bytes.Equal(a, b) && string(a) != "other" && m[string(b)] == 1
}

func main() {
	for _, n := range []int{1, 2, 31, 32, 33, 1024, 65537} {
		if !snapshot(bytes.Repeat([]byte{'A'}, n)) {
			panic("snapshot alias")
		}
	}
	if !compare([]byte("same"), []byte("same"), map[string]int{"same": 1}) {
		panic("comparison")
	}
	publish()
	old := saved
	var k keep
	lookalike(&k)
	data, err := record("first")
	if err != nil || string(data) != `{"Labels":{"first":"value"}}` {
		panic(string(data))
	}
	a := alias()
	ch := make(chan map[string]int, 1)
	send(ch)
	captured := closure()
	custom()
	counts("early", -1)
	counts("grown", 500)
	unwinding()
	if err := services(sink{}, "outer", 1); err != nil {
		panic(err)
	}
	var wg sync.WaitGroup
	for id := range 16 {
		wg.Go(func() {
			for i := range 500 {
				key := strconv.Itoa(id) + "-" + strconv.Itoa(i)
				b, err := counts(key, 1)
				if err != nil || string(b) != `{"`+key+`0":0}` {
					panic(string(b))
				}
				var buf bytes.Buffer
				err = services(&buf, key, i)
				if err != nil || buf.String() != fmt.Sprintf("{%q:{\"Ready\":true,\"Shards\":[%d,%d]}}\n", key, i, i+1) {
					panic(buf.String())
				}
			}
		})
	}
	wg.Wait()
	runtime.GC()
	if k.m["kept"] != 10 || old["saved"] != 5 || a["alias"] != 6 || (<-ch)["channel"] != 7 || captured() != 8 || saved["custom"] != 9 {
		panic("lost retained data")
	}
	fmt.Println("hybrid maps ok")
}
