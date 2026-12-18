// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package walk

import (
	"cmd/compile/internal/base"
	"cmd/compile/internal/ir"
	"cmd/compile/internal/typecheck"
	"cmd/compile/internal/types"
)

// A constructor starts with make([]byte, n), initializes elements and
// returns that same slice or a view. No call, alias, alternate control
// flow or store to a different object is permitted in this first subset.
type byteConstructor struct {
	alloc  *ir.MakeExpr
	result *ir.Node // the expression containing the original make
	refs   int
	calls  []*ir.CallExpr
}

func byteConstructorFor(fn *ir.Func) *byteConstructor {
	t := fn.Type()
	if fn.IsClosure() || fn.Wrapper() || fn.ABIWrapper() || fn.Sym().Linkname != "" ||
		fn.Pragma&ir.Nosplit != 0 || t.Recv() != nil || t.NumParams() != 1 || t.NumResults() != 1 ||
		t.Param(0).Type != types.Types[types.TINT] || len(fn.Body) == 0 {
		return nil
	}
	last := len(fn.Body) - 1
	ret, ok := fn.Body[last].(*ir.ReturnStmt)
	if !ok || len(ret.Results) != 1 || len(ret.Init()) != 0 {
		return nil
	}
	slot := &ret.Results[0]
	resultType := t.Result(0).Type
	// The single-field holder carries the view. Its owner token remains
	// in the caller, outside the Go-visible struct and its copies.
	if lit, ok := (*slot).(*ir.CompLitExpr); ok && lit.Op() == ir.OSTRUCTLIT {
		if len(lit.List) != 1 || len(lit.Init()) != 0 || !resultType.IsStruct() || resultType.NumFields() != 1 {
			return nil
		}
		field, ok := lit.List[0].(*ir.StructKeyExpr)
		if !ok {
			return nil
		}
		resultType = field.Field.Type
		slot = &field.Value
	}
	if view, ok := (*slot).(*ir.SliceExpr); ok {
		if len(view.Init()) != 0 {
			return nil
		}
		for _, bound := range []ir.Node{view.Low, view.High, view.Max} {
			if bound != nil && !ir.IsSmallIntConst(bound) {
				return nil
			}
		}
		slot = &view.X
	}
	if last > 0 {
		as, ok := fn.Body[0].(*ir.AssignStmt)
		if !ok || !as.Def {
			return nil
		}
		b, ok := as.X.(*ir.Name)
		if !ok || b.Class != ir.PAUTO || b.Curfn != fn {
			return nil
		}
		for _, init := range as.Init() {
			if init.Op() != ir.ODCL {
				return nil
			}
		}
		for _, stmt := range fn.Body[1:last] {
			store, ok := stmt.(*ir.AssignStmt)
			if !ok || len(store.Init()) != 0 {
				return nil
			}
			index, ok := store.X.(*ir.IndexExpr)
			if !ok || index.X != b || !ir.IsSmallIntConst(index.Index) || store.Y == nil || store.Y.Op() != ir.OLITERAL {
				return nil
			}
		}
		if *slot != b {
			return nil
		}
		slot = &as.Y
	}
	m, ok := (*slot).(*ir.MakeExpr)
	if !ok || m.Op() != ir.OMAKESLICE || m.Len != t.Param(0).Nname || m.Cap != nil ||
		len(m.Init()) != 0 || !types.Identical(m.Type().Elem(), types.ByteType) || !types.Identical(m.Type(), resultType) {
		return nil
	}
	// Do not drop any hidden uses of the length or side effects.
	uses := 0
	ir.Visit(fn, func(n ir.Node) {
		if n == m.Len {
			uses++
		}
	})
	if uses != 1 {
		return nil
	}
	return &byteConstructor{alloc: m, result: slot}
}

// MarkNoGCConstructors keeps the allocator visible until specialization.
func MarkNoGCConstructors(funcs []*ir.Func) {
	for _, fn := range funcs {
		if byteConstructorFor(fn) != nil {
			fn.Pragma |= ir.Noinline
		}
	}
}

// LowerNoGCConstructors uses destination passing in the closed main package.
// Before escape analysis, rewrite create(n) to create(make([]byte, n)) and
// change the private callee's length parameter into that backing slice.
// The only use of n was the make. Its argument is evaluated exactly once.
// The ordinary escape graph now connects the original allocation to every
// use of the returned view, including transitive escapes through callers.
func LowerNoGCConstructors(funcs []*ir.Func) {
	constructors := make(map[*ir.Name]*byteConstructor)
	for _, fn := range funcs {
		if c := byteConstructorFor(fn); c != nil {
			constructors[fn.Nname] = c
		}
	}
	if len(constructors) == 0 {
		return
	}
	for _, fn := range funcs {
		ir.VisitFuncAndClosures(fn, func(n ir.Node) {
			switch n := n.(type) {
			case *ir.Name:
				if c := constructors[n]; c != nil {
					c.refs++
				}
			case *ir.CallExpr:
				if name, ok := n.Fun.(*ir.Name); ok && n.Op() == ir.OCALLFUNC && len(n.Args) == 1 {
					if c := constructors[name]; c != nil {
						c.calls = append(c.calls, n)
					}
				}
			}
		})
	}
	// Closures may occur both in funcs and in their enclosing bodies.
	rewritten := make(map[*ir.CallExpr]bool)
	for _, fn := range funcs {
		c := constructors[fn.Nname]
		if c == nil || c.refs == 0 || c.refs != len(c.calls) {
			continue // Taking a function value would expose the old ABI.
		}
		typ := fn.Type()
		old := fn.Dcl[0]
		if old != typ.Param(0).Nname {
			continue
		}
		backing := ir.NewNameAt(old.Pos(), typecheck.Lookup(".nogcBacking"), c.alloc.Type())
		backing.Curfn, backing.Class = fn, ir.PPARAM
		backing.SetUsed(true)
		field := types.NewField(backing.Pos(), backing.Sym(), backing.Type())
		field.Nname = backing
		fn.Nname.SetType(types.NewSignature(nil, []*types.Field{field}, typ.Results()))
		fn.Dcl[0] = backing
		*c.result = backing
		for _, call := range c.calls {
			if rewritten[call] {
				continue
			}
			rewritten[call] = true
			m := ir.Copy(c.alloc).(*ir.MakeExpr)
			m.CallerOwned = true
			m.SetPos(call.Pos())
			m.Len = call.Args[0]
			call.Args[0] = m
			if base.Debug.NoGCReport != 0 {
				base.WarnfAt(call.Pos(), "nogc: caller owns backing for %s", ir.FuncName(fn))
			}
		}
	}
}
