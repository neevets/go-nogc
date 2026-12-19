// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.nogc

package runtime

// The caller snapshots the view before the next write. A signed
// binary representation including the sign needs at most 65 bytes.
func nogcFormatInteger(dst *[65]byte, value int64, base int) []byte {
	if base < 2 || base > 36 {
		panic("strconv: illegal AppendInt/FormatInt base")
	}
	const digits = "0123456789abcdefghijklmnopqrstuvwxyz"
	x := uint64(value)
	if value < 0 {
		x = -x
	}
	i := len(dst)
	for {
		i--
		dst[i] = digits[x%uint64(base)]
		x /= uint64(base)
		if x == 0 {
			break
		}
	}
	if value < 0 {
		i--
		dst[i] = '-'
	}
	return dst[i:]
}

// Zero-value builder storage has a two-byte cursor after its payload.
// No method may expose a mutable slice or an alias of this storage.
func nogcBufferLen(b *[4098]byte) int     { return int(b[4096]) | int(b[4097])<<8 }
func nogcBufferSet(b *[4098]byte, n int)  { b[4096] = byte(n); b[4097] = byte(n >> 8) }
func nogcBufferView(b *[4098]byte) []byte { return b[:nogcBufferLen(b)] }
func nogcBufferReset(b *[4098]byte)       { nogcBufferSet(b, 0) }
func nogcBufferWrite(b *[4098]byte, p []byte) (int, error) {
	n := nogcBufferLen(b)
	if len(p) > 4096-n {
		panic("nogc: buffer exceeds 4096 bytes")
	}
	copy(b[n:], p)
	nogcBufferSet(b, n+len(p))
	return len(p), nil
}
func nogcBufferWriteString(b *[4098]byte, s string) (int, error) {
	n := nogcBufferLen(b)
	if len(s) > 4096-n {
		panic("nogc: buffer exceeds 4096 bytes")
	}
	copy(b[n:], s)
	nogcBufferSet(b, n+len(s))
	return len(s), nil
}
func nogcBufferWriteByte(b *[4098]byte, c byte) error {
	n := nogcBufferLen(b)
	if n >= 4096 {
		panic("nogc: buffer exceeds 4096 bytes")
	}
	b[n] = c
	nogcBufferSet(b, n+1)
	return nil
}
