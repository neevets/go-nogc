// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.processheap || goexperiment.hybridgc || race

package http

import (
	"io"
	"os"
	"strconv"
	"strings"
	"time"
	"unsafe"
)

func (s *requestSlot) logStorage() *requestLog {
	if s.log == nil {
		s.log = new(requestLog)
	}
	return s.log
}

// Compiler-only target for a direct Time.Format consumed by privateLogf.
// At most one outstanding timestamp can occupy the slot in a request.
// Additional calls, including reentrant ones, have independent strings.
func privateLogTime(t time.Time, layout string) string {
	s := (*requestSlot)(httpPrivateSlot())
	if s == nil || s.clockUsed {
		return t.Format(layout)
	}
	s.clockUsed = true
	b := t.AppendFormat(s.logStorage().clock[:0], layout)
	return unsafe.String(unsafe.SliceData(b), len(b))
}

// The compiler only sends exact %s, %d and %v scalar calls here. There
// are no user formatters, flags, indexed arguments or width operands.
// The writer sees one completed byte slice, never the boxed arguments.
func privateLogf(w io.Writer, format string, a ...any) (int, error) {
	var b []byte
	if _, ok := w.(*os.File); ok {
		if s := (*requestSlot)(httpPrivateSlot()); s != nil {
			b = s.logStorage().line[:0]
		}
	}
	// Give arbitrary writers independent bytes even if they disregard
	// the io.Writer contract and retain the slice beyond Write.
	for _, v := range a {
		i := strings.IndexByte(format, '%')
		b = append(b, format[:i]...)
		format = format[i+2:]
		switch x := v.(type) {
		case string:
			b = append(b, x...)
		case int:
			b = strconv.AppendInt(b, int64(x), 10)
		case time.Duration:
			b = append(b, x.String()...)
		default:
			panic("net/http: unexpected private log operand")
		}
	}
	b = append(b, format...)
	return w.Write(b)
}
