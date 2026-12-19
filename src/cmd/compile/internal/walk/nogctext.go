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

func boundedBuffer(t *types.Type) bool {
	if t == nil || !t.IsStruct() {
		return false
	}
	s := t.Sym()
	return s != nil && s.Pkg != nil && (s.Pkg.Path == "bytes" && s.Name == "Buffer" || s.Pkg.Path == "strings" && s.Name == "Builder")
}

// Classify every reference, including explicit address taking. Only
// direct calls on the original zero-value local can use fixed storage.
func bufferUse(x *ir.Name, p, g ir.Node) bool {
	switch a := p.(type) {
	case *ir.Decl:
		return true
	case *ir.AssignStmt:
		return a.X == x && a.Y == nil
	case *ir.AddrExpr:
		c, ok := g.(*ir.CallExpr)
		if !ok || !a.Implicit() || len(a.Init()) != 0 || c.Op() != ir.OCALLFUNC || c.GoDefer || c.Fun.Op() != ir.OMETHEXPR || len(c.Args) == 0 || c.Args[0] != a {
			return false
		}
		switch c.Fun.(*ir.SelectorExpr).Sel.Name {
		case "WriteString", "WriteByte", "Write", "String", "Len", "Reset":
			return true
		}
	}
	return false
}

// Each helper either copies its input or returns a view consumed only
// by an immediate snapshot. No helper retains a pointer across calls.
func textCall(c *ir.CallExpr, name string, args []ir.Node, subst ...*types.Type) ir.Node {
	f := typecheck.LookupRuntime(name, subst...)
	params := typecheck.NewFuncParams(f.Type().Params())
	for _, p := range params {
		p.Note = "esc:"
	}
	sig := types.NewSignature(nil, params, typecheck.NewFuncParams(f.Type().Results()))
	sym := ir.NewFunc(c.Pos(), c.Pos(), f.Sym(), sig)
	out := typecheck.Call(c.Pos(), sym.Nname, args, false)
	if name == "nogcFormatInteger" || name == "nogcBufferView" {
		out = typecheck.Conv(out, types.Types[types.TSTRING])
	}
	out.(ir.InitNode).PtrInit().Prepend(ir.TakeInit(c)...)
	return out
}

func LowerNoGCText(funcs []*ir.Func) {
	for _, fn := range funcs {
		ir.WithFunc(fn, func() { lowerText(fn) })
	}
}

func lowerText(fn *ir.Func) {
	buffers := make(map[*ir.Name]*ir.Name)
	var visit func(ir.Node, ir.Node, ir.Node)
	visit = func(n, p, g ir.Node) {
		if x, ok := n.(*ir.Name); ok && boundedBuffer(x.Type()) && x.Class != ir.PFUNC {
			if x.Class != ir.PAUTO || x.Curfn != fn || !bufferUse(x, p, g) {
				base.ErrorfAt(x.Pos(), 0, "nogcstrict: buffer must be a private zero-value local with direct bounded operations")
				return
			}
			if buffers[x] == nil {
				buffers[x] = typecheck.TempAt(x.Pos(), fn, types.NewArray(types.ByteType, 4098))
			}
		}
		ir.DoChildren(n, func(child ir.Node) bool { visit(child, n, p); return false })
	}
	visit(fn, nil, nil)
	if base.Errors() != 0 {
		return
	}
	var edit func(ir.Node) ir.Node
	edit = func(n ir.Node) ir.Node {
		ir.EditChildren(n, edit)
		if a, ok := n.(*ir.AssignStmt); ok {
			if x, ok := a.X.(*ir.Name); ok && buffers[x] != nil {
				a.X = buffers[x]
			}
		}
		c, ok := n.(*ir.CallExpr)
		if !ok || c.Op() != ir.OCALLFUNC || len(c.Args) == 0 {
			return n
		}
		if f, ok := c.Fun.(*ir.Name); ok && f.Class == ir.PFUNC && f.Sym().Pkg.Path == "strconv" && (f.Sym().Name == "Itoa" || f.Sym().Name == "FormatInt") {
			if c.GoDefer {
				base.ErrorfAt(c.Pos(), 0, "nogcstrict: integer formatting requires a direct call")
				return n
			}
			tmp := typecheck.TempAt(c.Pos(), fn, types.NewArray(types.ByteType, 65))
			var radix ir.Node = ir.NewInt(c.Pos(), 10)
			if len(c.Args) == 2 {
				radix = c.Args[1]
			}
			return textCall(c, "nogcFormatInteger", []ir.Node{typecheck.NodAddrAt(c.Pos(), tmp), typecheck.Conv(c.Args[0], types.Types[types.TINT64]), radix})
		}
		if c.Fun.Op() != ir.OMETHEXPR {
			return n
		}
		recv, ok := c.Args[0].(*ir.AddrExpr)
		if !ok {
			return n
		}
		x, ok := recv.X.(*ir.Name)
		if !ok || buffers[x] == nil {
			return n
		}
		name := c.Fun.(*ir.SelectorExpr).Sel.Name
		var subst []*types.Type
		switch name {
		case "WriteString", "WriteByte", "Write":
			subst = []*types.Type{types.ErrorType}
		case "String":
			name = "View"
		}
		c.Args[0] = typecheck.NodAddrAt(c.Pos(), buffers[x])
		return textCall(c, "nogcBuffer"+name, c.Args, subst...)
	}
	ir.EditChildren(fn, edit)
}
