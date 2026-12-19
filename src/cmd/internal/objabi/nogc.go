// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package objabi

import "strings"

// NoGCModule identifies application packages with a domain-qualified
// import path. They undergo the same checks as main, including their
// dependencies, assembly and init tasks. Never treat them as std leaves.
func NoGCModule(path string) bool {
	domain, _, ok := strings.Cut(path, "/")
	return ok && strings.Contains(domain, ".") && domain[0] != '.' && domain[len(domain)-1] != '.'
}

// NoGCImport identifies packages exposing reviewed leaf operations on
// linux/amd64. It does not authorize running the package's init graph.
func NoGCImport(path string) bool {
	switch path {
	case "nogcio", "net/http", "math", "strconv", "unicode/utf8", "encoding/binary", "bytes", "strings":
		return true
	}
	return false
}

// NoGCLeaf is shared by the type checker (before inlining) and the linker
// (after dead code elimination). All names include the receiver, if any.
// These operations need neither dynamic initializers nor package state.
func NoGCLeaf(name string) bool {
	switch name {
	case "nogcio.Read", "nogcio.Write", "nogcio.Send", "nogcio.Socket", "nogcio.Bind", "nogcio.Port",
		"nogcio.Listen", "nogcio.Accept", "nogcio.Close",
		"nogcio.SocketNonblock", "nogcio.AcceptNonblock", "nogcio.PollOpen", "nogcio.PollCtl", "nogcio.PollWait", "nogcio.MonotonicMillis",
		"nogcio.Nonblocking", "nogcio.Serve", "nogcio.Receive", "nogcio.Reply",
		"net/http.StatusText",
		"math.Abs", "math.Float64bits", "math.Float64frombits", "math.IsInf", "math.IsNaN", "math.Signbit",
		"strconv.FormatBool",
		"unicode/utf8.DecodeRuneInString", "unicode/utf8.DecodeLastRuneInString",
		"unicode/utf8.DecodeLastRune", "unicode/utf8.DecodeRune", "unicode/utf8.EncodeRune",
		"unicode/utf8.RuneLen", "unicode/utf8.RuneStart", "unicode/utf8.ValidRune",
		"bytes.Equal", "bytes.HasPrefix", "bytes.HasSuffix", "bytes.CutPrefix", "bytes.CutSuffix",
		"strings.HasPrefix", "strings.HasSuffix", "strings.CutPrefix", "strings.CutSuffix",
		"encoding/binary.bigEndian.Uint16", "encoding/binary.bigEndian.Uint32", "encoding/binary.bigEndian.Uint64",
		"encoding/binary.bigEndian.PutUint16", "encoding/binary.bigEndian.PutUint32", "encoding/binary.bigEndian.PutUint64",
		"encoding/binary.littleEndian.Uint16", "encoding/binary.littleEndian.Uint32", "encoding/binary.littleEndian.Uint64",
		"encoding/binary.littleEndian.PutUint16", "encoding/binary.littleEndian.PutUint32", "encoding/binary.littleEndian.PutUint64":
		return true
	}
	return false
}

// NoGCMarker permits only the two stateless, zero-size byte-order values.
func NoGCMarker(name string) bool {
	return name == "encoding/binary.BigEndian" || name == "encoding/binary.LittleEndian"
}
