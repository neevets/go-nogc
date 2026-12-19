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

// A growth operation may retire the previous backing immediately only if
// no slice, pointer, copied struct or captured variable can still name it.
var byteAppendTokens map[*ir.CallExpr]*ir.Name

type collection struct {
	def     *ir.AssignStmt
	name    *ir.Name
	field   *types.Field
	alloc   *ir.MakeExpr
	appends []*ir.CallExpr
}

func planCollections(fn *ir.Func) map[*ir.MakeExpr]*collection {
	owners := make(map[*ir.MakeExpr]*collection)
	ir.Visit(fn, func(n ir.Node) {
		as, ok := n.(*ir.AssignStmt)
		if !ok || !as.Def || as.Y == nil {
			return
		}
		x, ok := as.X.(*ir.Name)
		if !ok || x.Class != ir.PAUTO || x.Addrtaken() || x.Curfn != fn {
			return
		}
		c := &collection{def: as, name: x}
		rhs := as.Y
		if call, ok := rhs.(*ir.CallExpr); ok && call.Op() == ir.OCALLFUNC {
			for _, arg := range call.Args {
				if m, ok := arg.(*ir.MakeExpr); ok && m.CallerOwned {
					rhs = m
					c.field = ownedByteField(x.Type())
					break
				}
			}
		}
		m, ok := rhs.(*ir.MakeExpr)
		if !ok || m.Esc() != ir.EscNone {
			return
		}
		c.alloc = m
		switch m.Op() {
		case ir.OMAKEMAP:
			t := m.Type()
			if (t.Key() != types.Types[types.TUINT64] && t.Key() != types.Types[types.TSTRING]) || t.Elem() != types.Types[types.TINT64] ||
				(!ir.IsSmallIntConst(m.Len) && m.Len.Type() != types.Types[types.TINT]) || !c.exclusive(fn) {
				return
			}
		case ir.OMAKESLICE:
			if !types.Identical(m.Type(), types.NewSlice(types.ByteType)) {
				return
			}
			if !c.exclusive(fn) || len(c.appends) == 0 {
				return
			}
			// A dynamically growing site needs a real token even if the
			// initial capacity was known or zero.
			m.CallerOwned = true
			delete(byteSliceBounds, m)
		default:
			return
		}
		owners[m] = c
	})
	return owners
}

func (c *collection) matches(n ir.Node) bool {
	if c.field == nil {
		return n == c.name
	}
	s, ok := n.(*ir.SelectorExpr)
	return ok && s.Op() == ir.ODOT && s.X == c.name && s.Selection == c.field
}

// Recognize uses, not just assignments. A local alias need not escape the
// function to become dangling when the next append retires its region.
func (c *collection) exclusive(fn *ir.Func) bool {
	isMap := c.alloc.Op() == ir.OMAKEMAP
	var visit func(ir.Node, ir.Node, ir.Node) bool
	visit = func(n, parent, grand ir.Node) bool {
		if cl, ok := n.(*ir.ClosureExpr); ok {
			for _, cv := range cl.Func.ClosureVars {
				if cv.Outer == c.name {
					return true
				}
			}
		}
		if n == c.name && (parent == c.def || parent.Op() == ir.ODCL) {
			return false
		}
		if n == c.name && c.field != nil {
			s, ok := parent.(*ir.SelectorExpr)
			return !ok || s.Op() != ir.ODOT || s.X != n || (!c.matches(s) && !s.Type().IsScalar())
		}
		if c.matches(n) {
			switch p := parent.(type) {
			case *ir.IndexExpr:
				if p.X != n || grand.Op() == ir.OADDR {
					return true
				}
				if !isMap || !p.Assigned {
					return false
				}
				switch a := grand.(type) {
				case *ir.AssignStmt:
					return a.X != p
				case *ir.AssignOpStmt:
					return a.X != p || (a.AsOp != ir.OADD && a.AsOp != ir.OSUB)
				}
			case *ir.UnaryExpr:
				return p.Op() != ir.OLEN && (isMap || p.Op() != ir.OCAP)
			case *ir.CallExpr:
				if isMap {
					return p.Op() != ir.ODELETE || p.Args[0] != n
				}
				a, ok := grand.(*ir.AssignStmt)
				if !ok || p.Op() != ir.OAPPEND || !c.matches(a.X) || a.Y != p || p.Args[0] != n || isAppendOfMake(p) {
					return true
				}
				if p.IsDDD && p.Args[1] == n {
					return true // append(b, b...) reads the old backing after growth
				}
				c.appends = append(c.appends, p)
				return false
			case *ir.AssignStmt:
				return isMap || p.X != n || p.Y == nil || p.Y.Op() != ir.OAPPEND && p.Y.Op() != ir.OSLICE
			case *ir.SliceExpr:
				a, ok := grand.(*ir.AssignStmt)
				return !ok || !c.matches(a.X) || a.Y != p || p.Op() != ir.OSLICE || p.Low != nil && !ir.IsZero(p.Low)
			}
			return true
		}
		// A different source must never replace our single owner.
		if a, ok := n.(*ir.AssignStmt); ok && a != c.def && c.matches(a.X) {
			switch y := a.Y.(type) {
			case *ir.CallExpr:
				if y.Op() != ir.OAPPEND || !c.matches(y.Args[0]) {
					return true
				}
			case *ir.SliceExpr:
				if !c.matches(y.X) {
					return true
				}
			default:
				return true
			}
		}
		return ir.DoChildren(n, func(child ir.Node) bool { return visit(child, n, parent) })
	}
	return !visit(fn, nil, nil)
}

// lowerMap replaces every use of a checked scalar map before ordering.
// Neither a Go map header nor a pointer into a bucket escapes to user code.
func (c *collection) lowerMap(fn *ir.Func, token *ir.Name) {
	call := func(n ir.Node, name string, args ...ir.Node) ir.Node {
		if c.name.Type().Key().IsString() && name != "nogcMapLen" {
			name = "nogcText" + name[4:]
		}
		pos := n.Pos()
		args = append([]ir.Node{typecheck.NodAddrAt(pos, token)}, args...)
		r := typecheck.Call(pos, typecheck.LookupRuntime(name), args, false).(*ir.CallExpr)
		r.PtrInit().Prepend(ir.TakeInit(n)...)
		return r
	}
	index := func(n ir.Node) *ir.IndexExpr {
		if x, ok := n.(*ir.IndexExpr); ok && x.Op() == ir.OINDEXMAP && x.X == c.name {
			return x
		}
		return nil
	}
	var edit func(ir.Node) ir.Node
	edit = func(n ir.Node) ir.Node {
		if a, ok := n.(*ir.AssignListStmt); ok && a.Op() == ir.OAS2MAPR {
			if x := index(a.Rhs[0]); x != nil {
				a.Rhs[0] = call(x, "nogcMapGet", x.Index)
				a.SetOp(ir.OAS2FUNC)
			}
		}
		ir.EditChildren(n, edit)
		switch x := n.(type) {
		case *ir.AssignStmt:
			if x == c.def {
				return call(n, "nogcMapInit", typecheck.Conv(c.alloc.Len, types.Types[types.TINT]))
			}
			if i := index(x.X); i != nil {
				return call(n, "nogcMapStore", i.Index, x.Y, ir.NewInt(n.Pos(), 0))
			}
		case *ir.AssignOpStmt:
			if i := index(x.X); i != nil {
				op := int64(1)
				if x.AsOp == ir.OSUB {
					op = 2
				}
				return call(n, "nogcMapStore", i.Index, x.Y, ir.NewInt(n.Pos(), op))
			}
		case *ir.CallExpr:
			if x.Op() == ir.ODELETE && x.Args[0] == c.name {
				return call(n, "nogcMapDelete", x.Args[1])
			}
		case *ir.IndexExpr:
			if x.X == c.name && !x.Assigned {
				return call(n, "nogcMapRead", x.Index)
			}
		case *ir.UnaryExpr:
			if x.Op() == ir.OLEN && x.X == c.name {
				return call(n, "nogcMapLen")
			}
		}
		return n
	}
	ir.EditChildren(fn, edit)
	if base.Debug.NoGCReport != 0 {
		base.WarnfAt(c.def.Pos(), "nogc: local scalar map with region-backed free list")
	}
}

// Mark only the puts of an exclusive local map before escape analysis.
// Its lowered store copies every key byte. If lowering fails, reject the
// original put rather than passing temporary strings to a Go map.
func MarkNoGCMapKeys(funcs []*ir.Func) {
	for _, fn := range funcs {
		ir.Visit(fn, func(n ir.Node) {
			a, ok := n.(*ir.AssignStmt)
			if !ok || !a.Def {
				return
			}
			x, ok := a.X.(*ir.Name)
			if !ok || x.Class != ir.PAUTO || x.Curfn != fn || x.Addrtaken() {
				return
			}
			m, ok := a.Y.(*ir.MakeExpr)
			if !ok || m.Op() != ir.OMAKEMAP || m.Type().Key() != types.Types[types.TSTRING] || m.Type().Elem() != types.Types[types.TINT64] {
				return
			}
			c := collection{def: a, name: x, alloc: m}
			if !c.exclusive(fn) {
				return
			}
			ir.Visit(fn, func(n ir.Node) {
				if idx, ok := n.(*ir.IndexExpr); ok && idx.Op() == ir.OINDEXMAP && idx.X == x && idx.Assigned {
					idx.NoGCCopyKey = true
				}
			})
		})
	}
}
