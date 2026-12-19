// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.jsonv2 && (goexperiment.processheap || race)

package json

import (
	"io"
	"reflect"
	"sync"
)

// The compiler emits calls here only for immediately encoded value
// literals with exported builtin string, int and bool fields and no
// methods. The set of types is bounded by the compiled call sites.
var httpValues sync.Map // reflect.Type -> *sync.Pool of *T

func httpEncode(enc *Encoder, v any) error {
	src := reflect.ValueOf(v)
	t := src.Type()
	x, ok := httpValues.Load(t)
	if !ok {
		x, _ = httpValues.LoadOrStore(t, new(sync.Pool))
	}
	pool := x.(*sync.Pool)
	ptr := pool.Get()
	if ptr == nil {
		ptr = reflect.New(t).Interface()
	}
	dst := reflect.ValueOf(ptr).Elem()
	dst.Set(src)
	// The ordinary encoder handles tags, escaping and writes. Passing an
	// addressable value avoids a second allocation in json/v2. Never put
	// partially encoded state back in the pool on error or panic.
	err := enc.Encode(ptr)
	dst.SetZero()
	if err == nil {
		pool.Put(ptr)
	}
	return err
}

// Keep the encoder local even in a caller too large to inline NewEncoder.
func httpEncodeTo(w io.Writer, v any) error {
	return httpEncode(NewEncoder(w), v)
}
