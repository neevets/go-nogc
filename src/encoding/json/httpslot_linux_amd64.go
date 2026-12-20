// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.hybridgc && goexperiment.jsonv2

package json

import (
	"encoding/json/internal/jsonopts"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"io"
	"reflect"
)

// One idle scratch record per certified HTTP/1 slot. Keep everything
// containing pointers in typed Go objects. Taking the record out of the
// slot before any I/O also protects a reentrant Reader or Writer.
type httpScratch struct {
	enc           jsontext.Encoder
	stream, value jsontext.Decoder
	opts          jsonopts.Struct
	record        reflect.Value
	ptr           any
}

func takeHTTPScratch(slot *any, t reflect.Type) *httpScratch {
	s, _ := (*slot).(*httpScratch)
	*slot = nil
	if s == nil {
		s = new(httpScratch)
	}
	if !s.record.IsValid() || s.record.Type() != t {
		ptr := reflect.New(t)
		s.record, s.ptr = ptr.Elem(), ptr.Interface()
	}
	return s
}

func httpEncodeToSlot(w io.Writer, v any, slot *any) error {
	return httpEncodeSlot(NewEncoder(w), v, slot)
}

// Only the immediate default NewEncoder is admitted. No options,
// indentation or public encoder state can change between calls.
func httpEncodeSlot(enc *Encoder, v any, slot *any) error {
	if slot == nil {
		return httpEncode(enc, v)
	}
	src := reflect.ValueOf(v)
	s := takeHTTPScratch(slot, src.Type())
	// Only copy the record and its slice headers. Drop references before
	// calling Write, without clearing application-owned backing arrays.
	s.record.Set(src)
	export.ResetHTTPEncoder(&s.enc, enc.opts)
	if err := jsonv2.MarshalEncode(&s.enc, s.ptr); err != nil {
		return err
	}
	s.record.SetZero()
	e := export.Encoder(&s.enc)
	e.Buf = append(e.Buf, '\n')
	_, err := enc.w.Write(e.Buf)
	if err == nil && cap(e.Buf) <= 64<<10 {
		*slot = s
	}
	return err
}

func httpDecodeSlot(r io.Reader, v any, text *[]byte, slot *any) error {
	if slot == nil {
		return httpDecode(httpNewDecoder(r), v, nil)
	}
	dst := reflect.ValueOf(v).Elem()
	s := takeHTTPScratch(slot, dst.Type())
	s.stream.Reset(r, DefaultOptionsV1())
	// Match Decoder.Decode: validate and consume one complete value
	// before touching the destination. Do not consume the next one.
	b, err := s.stream.ReadValue()
	if err != nil {
		err = transformSyntacticError(err)
		if err.Error() == errUnexpectedEnd.Error() {
			return io.ErrUnexpectedEOF
		}
		return err
	}
	s.opts = jsonopts.DefaultOptionsV1
	s.opts.HTTPText = text
	export.ResetHTTPValue(&s.value, b, &s.opts)
	s.record.Set(dst)
	err = jsonv2.UnmarshalDecode(&s.value, s.ptr)
	dst.Set(s.record)
	s.record.SetZero()
	if err != nil {
		// Errors may retain input bytes. Discard both decoder states
		// and detach the borrowed text rather than reuse their storage.
		if text != nil {
			*text = nil
		}
		return err
	}
	s.opts.HTTPText = nil
	export.DetachHTTPInput(&s.stream, &s.value)
	*slot = s
	return nil
}
