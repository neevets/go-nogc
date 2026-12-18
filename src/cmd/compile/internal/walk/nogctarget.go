// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package walk

import (
	"cmd/compile/internal/base"
	"cmd/compile/internal/ir"
)

// checkStandalone runs before inserting the compiler's own stack defers.
// A defer through an arbitrary func value would hide an indirect call
// behind the one callback site that the standalone linker permits.
func checkStandalone(fn *ir.Func) {
	ir.Visit(fn, func(n ir.Node) {
		switch n.Op() {
		case ir.OGO:
			base.ErrorfAt(n.Pos(), 0, "nogc: goroutines require the scheduler")
		case ir.ORECOVER:
			base.ErrorfAt(n.Pos(), 0, "nogc: recover is unsupported")
		case ir.ODEFER:
			d := n.(*ir.GoDeferStmt)
			if d.Esc() != ir.EscNever || d.DeferAt != nil {
				base.ErrorfAt(n.Pos(), 0, "nogc: defer requires a single stack record")
			} else if ir.StaticCalleeName(d.Call.(*ir.CallExpr).Fun) == nil {
				base.ErrorfAt(n.Pos(), 0, "nogc: unclassified indirect defer")
			}
		}
	})
}
