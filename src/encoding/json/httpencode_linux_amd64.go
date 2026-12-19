// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.jsonv2 && (goexperiment.processheap || goexperiment.hybridgc || race)

package json

import (
	"encoding/json/internal/jsonopts"
	"io"
	"reflect"
	"sync"
)

// The compiler emits calls here only for immediately encoded value
// literals with exported builtin string, int and bool fields and no
// methods. The set of types is bounded by the compiled call sites.
var httpValues sync.Map // reflect.Type -> *sync.Pool of *T

func httpValue(t reflect.Type) (*sync.Pool, any) {
	x, ok := httpValues.Load(t)
	if !ok {
		x, _ = httpValues.LoadOrStore(t, new(sync.Pool))
	}
	pool := x.(*sync.Pool)
	ptr := pool.Get()
	if ptr == nil {
		ptr = reflect.New(t).Interface()
	}
	return pool, ptr
}

func httpEncode(enc *Encoder, v any) error {
	src := reflect.ValueOf(v)
	pool, ptr := httpValue(src.Type())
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

var httpDecoders, httpOptions sync.Pool

// Keep the normal v1 Decode semantics, including error translation,
// duplicate fields and partial assignment on a type error. The caller
// never sees a pooled pointer. Drop failed destinations after the copy.
func httpNewDecoder(r io.Reader) *Decoder {
	opts := DefaultOptionsV1()
	dec, _ := httpDecoders.Get().(*Decoder)
	if dec == nil {
		dec = new(Decoder)
	}
	*dec = Decoder{dec: export.GetStreamingDecoder(r, opts), opts: opts}
	return dec
}

func httpDecode(dec *Decoder, v any, text *[]byte) error {
	var opts *jsonopts.Struct
	if text != nil {
		opts, _ = httpOptions.Get().(*jsonopts.Struct)
		if opts == nil {
			opts = new(jsonopts.Struct)
		}
		*opts = jsonopts.DefaultOptionsV1
		opts.HTTPText = text
		dec.opts = opts
	}
	dst := reflect.ValueOf(v).Elem()
	pool, ptr := httpValue(dst.Type())
	scratch := reflect.ValueOf(ptr).Elem()
	scratch.Set(dst)
	err := dec.Decode(ptr)
	if opts != nil {
		// Never recycle bytes reachable from an error.
		if err != nil {
			*text = nil
		}
		opts.HTTPText = nil
		dec.opts = nil
		httpOptions.Put(opts)
	}
	dst.Set(scratch)
	scratch.SetZero()
	if err == nil {
		pool.Put(ptr)
		export.PutStreamingDecoder(dec.dec)
		*dec = Decoder{}
		httpDecoders.Put(dec)
	}
	return err
}
