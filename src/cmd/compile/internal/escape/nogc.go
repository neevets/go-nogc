// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package escape

import (
	"cmd/compile/internal/base"
	"cmd/compile/internal/ir"
	"cmd/compile/internal/types"
)

// reportSlice describes the lifetime of the backing store. EscNone alone
// cannot guarantee stack placement: a variable capacity can still lower
// to a conditional call to runtime.makeslice.
func reportSlice(loc *location) {
	n := loc.n.(*ir.MakeExpr)
	capacity := n.Cap
	if capacity == nil {
		capacity = n.Len
	}

	var reason string
	switch {
	case n.Type().Elem().Size() == 0:
		reason = "zero-sized elements"
	case n.Esc() != ir.EscNone:
		reason = "escapes"
		if why := HeapAllocReason(n); why != "" {
			reason = why
		}
	case n.CallerOwned:
		reason = "caller-owned byte region"
	case ir.IsSmallIntConst(capacity):
		reason = "stack eligible"
	case !n.Type().Elem().IsKind(types.TUINT8):
		reason = "dynamic non-byte slice"
	case loc.loopDepth > 1:
		reason = "iteration lifetime unresolved"
	default:
		reason = "local byte region candidate"
	}
	base.WarnfAt(n.Pos(), "nogc: %s: %v: %s", ir.FuncName(loc.curfn), n, reason)
}
