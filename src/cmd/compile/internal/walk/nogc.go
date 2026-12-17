// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package walk

import (
	"cmd/compile/internal/base"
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
	if n.Esc() != ir.EscNone || !n.Type().Elem().IsKind(types.TUINT8) {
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
