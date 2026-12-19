// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package walk

import (
	"fmt"

	"cmd/compile/internal/base"
	"cmd/compile/internal/escape"
	"cmd/compile/internal/ir"
	"cmd/compile/internal/types"
)

// byteSliceBounds is keyed by make, not its capacity expression, which
// order may replace with a temporary. It is reset at the end of Walk.
var byteSliceBounds map[*ir.MakeExpr]int64

// planByteSlice chooses a scratch buffer only if all valid capacities
// fit. Reuse walkMakeSlice's capacity guard, zeroing and panic paths.
// The budget limits aggregate backing storage across sites in one frame.
func planByteSlice(n *ir.MakeExpr, ro *ir.ReassignOracle, budget int64) int64 {
	if n.CallerOwned || n.Esc() != ir.EscNone || !n.Type().Elem().IsKind(types.TUINT8) {
		return 0
	}
	capacity := n.Cap
	if capacity == nil {
		capacity = n.Len
	}
	if ir.IsSmallIntConst(capacity) {
		return 0 // handled by the ordinary fixed-size stack path
	}
	bound := byteCapacityBound(ro.StaticValue(capacity))
	if bound <= 0 || bound <= int64(base.Debug.VariableMakeThreshold) || bound > budget {
		return 0
	}
	if byteSliceBounds == nil {
		byteSliceBounds = make(map[*ir.MakeExpr]int64)
	}
	byteSliceBounds[n] = bound
	return bound
}

// byteCapacityBound returns an upper bound or zero if none was found.
// Only inspect the expression. Its evaluation stays at the original site.
// Signed min can still be negative, so keep the original runtime checks.
func byteCapacityBound(n ir.Node) int64 {
	if n.Type().IsKind(types.TUINT8) {
		return 255
	}
	switch n.Op() {
	case ir.OAND:
		and := n.(*ir.BinaryExpr)
		if ir.IsSmallIntConst(and.Y) {
			return ir.Int64Val(and.Y)
		}
		if ir.IsSmallIntConst(and.X) {
			return ir.Int64Val(and.X)
		}
	case ir.OMIN:
		var bound int64
		for _, x := range n.(*ir.CallExpr).Args {
			if ir.IsSmallIntConst(x) {
				if v := ir.Int64Val(x); v > 0 && (bound == 0 || v < bound) {
					bound = v
				}
			}
		}
		return bound
	}
	return 0
}

// Limit the inline zeroing path to one cache line on amd64.
const nogcSmallBytes = 64

// Keep diagnostics and lowering on the same small-buffer threshold.
func makeStackThreshold(n *ir.MakeExpr) int64 {
	limit := int64(base.Debug.VariableMakeThreshold)
	if byteRegionTokens[n] != nil && limit == 32 && ir.MaxImplicitStackVarSize >= nogcSmallBytes {
		return nogcSmallBytes
	}
	return limit
}

// Check the original sites before order rewrites expressions or fuses
// make and copy. A proven bound applies only when lowering uses its guard.
func checkByteStorage(fn *ir.Func, ro *ir.ReassignOracle) {
	ir.Visit(fn, func(node ir.Node) {
		if i, ok := node.(*ir.IndexExpr); ok && i.NoGCCopyKey {
			base.ErrorfAt(i.Pos(), 0, "nogcstrict: string map requires a private region token")
		}
		n, ok := node.(*ir.MakeExpr)
		if !ok || n.Op() != ir.OMAKESLICE || !n.Type().Elem().IsKind(types.TUINT8) {
			return
		}
		reason := byteHeapRisk(n, ro)
		if reason == "" {
			return
		}
		if base.Debug.NoGCStrict != 0 {
			base.ErrorfAt(n.Pos(), 0, "nogcstrict: %s: possible heap backing for %v: %s", ir.FuncName(fn), n, reason)
		} else {
			base.WarnfAt(n.Pos(), "nogc: %s: possible heap fallback: %s", ir.FuncName(fn), reason)
		}
	})
}

func byteHeapRisk(n *ir.MakeExpr, ro *ir.ReassignOracle) string {
	if n.Esc() != ir.EscNone {
		if why := escape.HeapAllocReason(n); why != "" {
			return why
		}
		return "backing array escapes the function or iteration"
	}
	if n.CallerOwned {
		if byteRegionTokens[n] != nil && base.Debug.NoGCRegion == 2 {
			return ""
		}
		return "caller-owned buffer requires an available region token"
	}
	capacity := n.Cap
	if capacity == nil {
		capacity = n.Len
	}
	if ir.IsSmallIntConst(capacity) {
		return ""
	}
	bound := byteCapacityBound(ro.StaticValue(capacity))
	limit := makeStackThreshold(n)
	if chosen := byteSliceBounds[n]; chosen != 0 {
		limit = chosen
	}
	if base.Flag.N != 0 || base.VariableMakeHash != nil {
		limit = 0
	}
	if bound > 0 && bound <= limit {
		return ""
	}
	if byteRegionTokens[n] != nil {
		if base.Debug.NoGCRegion == 2 {
			return "" // Overflow is mapped outside the Go heap.
		}
		if bound > 0 && bound <= 65536 {
			return "region pool exhaustion or contention"
		}
		return "capacity may exceed 65536 bytes or region pool may be exhausted or contended"
	}
	if limit <= 0 {
		return "dynamic stack path unavailable and no region selected"
	}
	return fmt.Sprintf("capacity not proven within %d stack bytes and no region selected", limit)
}
