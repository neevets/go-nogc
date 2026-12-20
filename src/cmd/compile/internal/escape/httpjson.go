// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package escape

import (
	"cmd/compile/internal/base"
	"cmd/compile/internal/ir"
	"cmd/compile/internal/types"
	"internal/buildcfg"
)

// Match the actual inlined callee and its first formal, not a local
// assignment that happens to look like one.
func httpInlineIndex(a *ir.AssignListStmt, arg ir.Node, want string) int {
	if a.Op() != ir.OAS2 || !a.Def || len(a.Rhs) == 0 || len(a.Lhs) != len(a.Rhs) || a.Rhs[0] != arg {
		return -1
	}
	v, ok := a.Lhs[0].(*ir.Name)
	if !ok || !v.InlFormal() {
		return -1
	}
	idx := base.Ctxt.InnermostPos(v.Pos()).Base().InliningIndex()
	if idx < 0 || base.Ctxt.InlTree.InlinedFunction(idx).Name != want {
		return -1
	}
	return idx
}

// An inlined result belongs to this call only if the final inline mark
// agrees with the index of the argument binding.
func httpInlineResult(n ir.Node, a *ir.AssignListStmt) bool {
	in, ok := n.(*ir.InlinedCallExpr)
	if !ok || len(in.Init()) == 0 || len(in.ReturnVars) != 1 {
		return false
	}
	mark, ok := in.Init()[len(in.Init())-1].(*ir.InlineMarkStmt)
	if !ok || mark.Index < 0 {
		return false
	}
	v := a.Lhs[0].(*ir.Name)
	return int64(base.Ctxt.InnermostPos(v.Pos()).Base().InliningIndex()) == mark.Index
}

func (u *httpUses) consumedString(depth int) bool {
	value := u.parent(depth)
	// request has already checked the target method and receiver.
	if a, ok := value.(*ir.AssignListStmt); ok {
		depth++
		value = u.parent(depth)
		if !httpInlineResult(value, a) {
			return false
		}
	}
	if value.Type() == nil || !value.Type().IsString() {
		return false
	}
	switch x := u.parent(depth + 1).(type) {
	case *ir.AssignStmt:
		sel, ok := x.X.(*ir.SelectorExpr)
		return ok && u.input != nil && sel.X == u.input.dst && x.Y == value && x.Op() == ir.OAS
	case *ir.BinaryExpr:
		return (x.Op() == ir.OEQ || x.Op() == ir.ONE) && (x.X == value || x.Y == value) && x.X.Type().IsString() && x.Y.Type().IsString()
	case *ir.UnaryExpr:
		return x.Op() == ir.OLEN && x.X == value
	case *ir.StructKeyExpr:
		box, ok := u.parent(depth + 3).(*ir.ConvExpr)
		c, call := u.parent(depth + 4).(*ir.CallExpr)
		return ok && call && x.Value == value && box.X == u.parent(depth+2) && u.httpJSON(c) && c.Args[1] == box
	}
	return u.printedString(depth)
}

// Only the immediate receiver json.NewEncoder(w) is accepted. An encoder
// obtained through a variable, a helper or a user method is opaque.
func httpJSONWriter(n ir.Node) ir.Node {
	switch x := n.(type) {
	case *ir.CallExpr:
		if x.Op() == ir.OCALLFUNC && len(x.Args) == 1 && !x.GoDefer {
			f, ok := x.Fun.(*ir.Name)
			if ok && f.Class == ir.PFUNC && f.Sym().Pkg.Path == "encoding/json" && f.Sym().Name == "NewEncoder" {
				return x.Args[0]
			}
		}
	case *ir.InlinedCallExpr:
		for _, stmt := range x.Init() {
			a, ok := stmt.(*ir.AssignListStmt)
			if ok && len(a.Rhs) == 1 && httpInlineIndex(a, a.Rhs[0], "encoding/json.NewEncoder") >= 0 && httpInlineResult(x, a) {
				return a.Rhs[0]
			}
		}
	}
	return nil
}

// Restrict both the lifetime proof and the lowering to simple value
// literals. No method, embedded field, interface or named scalar may
// invoke a marshaler or publish a pointer to the addressable JSON copy.
func (u *httpUses) httpJSON(c *ir.CallExpr) bool {
	if !buildcfg.Experiment.JSONv2 || c.Op() != ir.OCALLFUNC || c.GoDefer || len(c.Args) != 2 || c.Fun.Op() != ir.OMETHEXPR || c.Fun.(*ir.SelectorExpr).Sel.Name != "Encode" {
		return false
	}
	recv := c.Args[0].Type()
	if !recv.IsPtr() {
		return false
	}
	s := recv.Elem().Sym()
	if s == nil || s.Pkg == nil || s.Pkg.Path != "encoding/json" || s.Name != "Encoder" {
		return false
	}
	writer, ok := httpJSONWriter(c.Args[0]).(*ir.ConvExpr)
	if !ok || !writer.Implicit() || writer.Op() != ir.OCONVIFACE {
		return false
	}
	w, ok := writer.X.(*ir.Name)
	if !ok || w.Canonical() != u.w {
		return false
	}
	box, ok := c.Args[1].(*ir.ConvExpr)
	if !ok || box.Op() != ir.OCONVIFACE || !box.Implicit() || !box.Type().IsEmptyInterface() {
		return false
	}
	if u.input != nil && box.X == u.input.dst {
		return true
	}
	lit, ok := box.X.(*ir.CompLitExpr)
	if !ok || lit.Op() != ir.OSTRUCTLIT {
		return false
	}
	return httpJSONRecord(lit.Type(), buildcfg.Experiment.HybridGC)
}

func httpJSONScalar(t *types.Type) bool {
	return t == types.Types[types.TSTRING] || t == types.Types[types.TBOOL] || t == types.Types[types.TINT]
}

// Allow one level of unnamed slices or flat maps in hybrid builds. The interface
// box is temporary. Backing arrays keep their original escape results.
// Check element records for methods too, including pointer receivers.
func httpJSONRecord(t *types.Type, allowCollections bool) bool {
	if !t.IsStruct() || t.HasShape() || len(t.Methods()) != 0 || t.Size() > 256 || t.Size() == 0 {
		return false
	}
	for _, f := range t.Fields() {
		if f.Embedded != 0 || !types.IsExported(f.Sym.Name) {
			return false
		}
		ft := f.Type
		if httpJSONScalar(ft) {
			continue
		}
		if !allowCollections || ft.Sym() != nil {
			return false
		}
		if ft.IsMap() && ft.Key() == types.Types[types.TSTRING] && (ft.Elem() == types.Types[types.TINT] || ft.Elem() == types.Types[types.TSTRING]) {
			continue
		}
		if !ft.IsSlice() {
			return false
		}
		if elem := ft.Elem(); !httpJSONScalar(elem) && !httpJSONRecord(elem, false) {
			return false
		}
	}
	return true
}

func (u *httpUses) lowerHTTPJSON() {
	if u.input != nil {
		u.input.lower()
	}
	for _, c := range u.jsonCalls {
		// httpEncode copies the entire value before entering the encoder. It
		// never stores the temporary interface or passes it to arbitrary code.
		c.Args[1].(*ir.ConvExpr).SetEsc(ir.EscNone)
		name, sig := "httpEncode", c.Fun.Type()
		// Some large middleware closures keep the constructor out of line.
		// Do not discard any statements attached to that call.
		if ctor, ok := c.Args[0].(*ir.CallExpr); ok && len(ctor.Init()) == 0 && len(ctor.Fun.Init()) == 0 {
			name = "httpEncodeTo"
			c.Args[0] = ctor.Args[0]
			field := func(t *types.Type) *types.Field { return types.NewField(c.Pos(), nil, t) }
			sig = types.NewSignature(nil, []*types.Field{field(c.Args[0].Type()), field(c.Args[1].Type())}, []*types.Field{field(c.Type())})
		}
		if buildcfg.Experiment.HybridGC {
			name += "Slot"
			sig = addHTTPJSONCache(c)
		}
		sym := types.NewPkg("encoding/json", "json").Lookup(name)
		c.Fun = ir.NewFunc(c.Pos(), c.Pos(), sym, sig).Nname
	}
}
