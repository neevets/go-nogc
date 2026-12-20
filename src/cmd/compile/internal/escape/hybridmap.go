// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package escape

import (
	"cmd/compile/internal/base"
	"cmd/compile/internal/ir"
	"cmd/compile/internal/types"
	"internal/abi"
	"internal/buildcfg"
)

// Ordinary nonescaping small maps already have a stack header and group.
// Recover heap maps only when every path out of the local is a synchronous
// v1 JSON call. Never override escape decisions for map keys or elements.
func checkHybridMaps(all []*ir.Func) {
	if !buildcfg.Experiment.HybridGC || !buildcfg.Experiment.JSONv2 || base.Flag.Std || base.Flag.N != 0 || base.Flag.CompilingRuntime || base.Flag.ASan || base.Flag.MSan {
		return
	}
	for _, fn := range all {
		if fn.Dupok() || fn.Wrapper() || fn.ABIWrapper() || fn.Pragma&ir.Nosplit != 0 || fn.Type().HasShape() {
			continue
		}
		sites := 0
		// Only top-level definitions can run once. Back edges and captures
		// are rejected below, including closures in initialization statements.
		for _, stmt := range fn.Body {
			// A source goto can only reenter a top-level declaration via
			// a preceding label. Inlined calls have their own internal
			// gotos to return labels, which cannot reenter the caller.
			if stmt.Op() == ir.OLABEL {
				break
			}
			a, ok := stmt.(*ir.AssignStmt)
			if !ok || !a.Def || a.Op() != ir.OAS {
				continue
			}
			m, ok := a.Y.(*ir.MakeExpr)
			if !ok || m.Op() != ir.OMAKEMAP || m.Esc() != ir.EscHeap || !ir.IsSmallIntConst(m.Len) || ir.Int64Val(m.Len) < 0 || ir.Int64Val(m.Len) > abi.MapGroupSlots {
				continue
			}
			dst, ok := a.X.(*ir.Name)
			if !ok || dst.Class != ir.PAUTO || dst.Curfn != fn || dst.Addrtaken() || dst.Type() != m.Type() || !hybridMapType(m.Type()) {
				continue
			}
			if !privateJSONMap(fn, a, dst) {
				continue
			}
			m.HybridMap = true
			if base.Debug.NoGCReport != 0 || reportHTTPProof() {
				base.WarnfAt(m.Pos(), "hybridgc: private JSON map %s in %s", dst.Sym().Name, ir.FuncName(fn))
			}
			sites++
			if sites == 4 {
				break
			}
		}
	}
}

func hybridMapType(t *types.Type) bool {
	if !t.IsMap() || t.Sym() != nil || t.HasShape() || t.Key() != types.Types[types.TSTRING] {
		return false
	}
	e := t.Elem()
	// No custom methods, pointers, interfaces or recursive values. A
	// method-free value record may include ordinary scalar slices.
	if httpJSONScalar(e) {
		return true
	}
	if !httpJSONRecord(e, true) || e.Size() > abi.MapMaxElemBytes {
		return false
	}
	for _, f := range e.Fields() {
		if f.Type.IsMap() || f.Type.IsSlice() && !httpJSONScalar(f.Type.Elem()) {
			return false
		}
	}
	return true
}

func privateJSONMap(fn *ir.Func, def *ir.AssignStmt, dst *ir.Name) bool {
	seen := false
	var path ir.Nodes
	var bad func(ir.Node) bool
	bad = func(n ir.Node) bool {
		switch n.Op() {
		case ir.OCLOSURE, ir.OGO, ir.ODEFER, ir.OTAILCALL:
			return true
		}
		if n == dst {
			if len(path) < 2 {
				return true
			}
			p, g := path[len(path)-1], path[len(path)-2]
			switch x := p.(type) {
			case *ir.Decl:
				return false
			case *ir.AssignStmt:
				return x != def
			case *ir.IndexExpr:
				return x.Op() != ir.OINDEXMAP || x.X != dst
			case *ir.UnaryExpr:
				return x.Op() != ir.OLEN
			case *ir.StructKeyExpr:
				// The enclosing literal cannot call user methods, and the
				// entire record must itself flow straight to the encoder.
				lit, ok := g.(*ir.CompLitExpr)
				if !ok || lit.Op() != ir.OSTRUCTLIT || x.Value != dst || len(path) < 4 || !httpJSONRecord(lit.Type(), true) {
					return true
				}
				box, ok := path[len(path)-3].(*ir.ConvExpr)
				if !ok || box.X != lit || !jsonMapSink(box, path[len(path)-4]) {
					return true
				}
				seen = true
				return false
			case *ir.ConvExpr:
				if !jsonMapSink(x, g) {
					return true
				}
				seen = true
				return false
			}
			return true
		}
		path = append(path, n)
		stop := ir.DoChildren(n, bad)
		path = path[:len(path)-1]
		return stop
	}
	return !bad(fn) && seen
}

func jsonMapSink(box *ir.ConvExpr, parent ir.Node) bool {
	if box.Op() != ir.OCONVIFACE || !box.Implicit() || !box.Type().IsEmptyInterface() {
		return false
	}
	if a, ok := parent.(*ir.AssignListStmt); ok {
		return len(a.Rhs) == 1 && httpInlineIndex(a, box, "encoding/json.Marshal") >= 0
	}
	if c := httpFunction(parent, "encoding/json", "Marshal", 1); c != nil {
		return c.Args[0] == box
	}
	c, ok := parent.(*ir.CallExpr)
	if !ok || c.Op() != ir.OCALLFUNC || c.GoDefer || len(c.Args) != 2 || c.Args[1] != box || c.Fun.Op() != ir.OMETHEXPR || c.Fun.(*ir.SelectorExpr).Sel.Name != "Encode" {
		return false
	}
	t := c.Args[0].Type()
	if !t.IsPtr() {
		return false
	}
	s := t.Elem().Sym()
	return s != nil && s.Pkg != nil && s.Pkg.Path == "encoding/json" && s.Name == "Encoder" && httpJSONWriter(c.Args[0]) != nil
}
