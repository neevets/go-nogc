// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.hybridgc && goexperiment.jsonv2

package jsontext

// These are internal exporter methods. Only encoding/json can obtain
// the capability to use them. The serving slot owns all three coders.
func (export) ResetHTTPEncoder(e *Encoder, opts Options) {
	e.s.reset(e.s.Buf[:0], nil, opts)
}

func (export) ResetHTTPValue(d *Decoder, b []byte, opts Options) {
	d.s.reset(b, nil, opts)
}

func (export) DetachHTTPInput(stream, value *Decoder) {
	value.s.buf = nil
	value.s.HTTPText = nil
	stream.s.rd = nil
	if cap(stream.s.buf) > 64<<10 {
		stream.s.buf = nil
	}
}
