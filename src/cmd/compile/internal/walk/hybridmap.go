// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package walk

import (
	"cmd/compile/internal/ir"
	"cmd/compile/internal/typecheck"
	"cmd/compile/internal/types"
)

// The two pointer words keep both the map type and the map visible
// to the collector. No pointers are stored in the raw byte regions.
var hybridMapTokens map[*ir.MakeExpr]*ir.Name

func planHybridMaps(fn *ir.Func) {
	var prefix ir.Nodes
	for _, stmt := range fn.Body {
		a, ok := stmt.(*ir.AssignStmt)
		if !ok {
			continue
		}
		m, ok := a.Y.(*ir.MakeExpr)
		if !ok || !m.HybridMap {
			continue
		}
		if hybridMapTokens == nil {
			hybridMapTokens = make(map[*ir.MakeExpr]*ir.Name)
		}
		pos := fn.Pos()
		token := typecheck.TempAt(pos, fn, types.NewArray(types.Types[types.TUNSAFEPTR], 2))
		hybridMapTokens[m] = token
		// Zero before registering. A return before make is a no-op, and
		// panics and Goexit run the same cleanup as a normal return.
		prefix.Append(typecheck.Stmt(ir.NewAssignStmt(pos, token, nil)))
		call := typecheck.Call(pos, typecheck.LookupRuntime("hybridMapPut"), []ir.Node{typecheck.NodAddrAt(pos, token)}, false)
		d := ir.NewGoDeferStmt(pos, ir.ODEFER, call)
		typecheck.Stmt(d)
		d.SetEsc(ir.EscNever)
		clo := d.Call.(*ir.CallExpr).Fun.(*ir.ClosureExpr)
		clo.SetEsc(ir.EscNone)
		clo.Func.ClosureVars[0].Outer.SetByval(true)
		prefix.Append(d)
	}
	fn.Body.Prepend(prefix...)
}
