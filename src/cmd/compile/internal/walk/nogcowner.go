// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package walk

import (
	"cmd/compile/internal/base"
	"cmd/compile/internal/ir"
	"cmd/compile/internal/types"
)

// A constructor starts with make([]byte, n), initializes elements and
// returns that same slice or a view. No call, alias, alternate control
// flow or store to a different object is permitted in this first subset.
type byteConstructor struct {
	length int // index of the int parameter replaced by the backing slice
	alloc  *ir.MakeExpr
	result *ir.Node // the expression containing the original make
	refs   int
	calls  []*ir.CallExpr
	more   []*byteConstructor
	text   *ir.ConvExpr
}

// ownedByteField rejects additional pointer-bearing fields, even omitted
// ones. Scalar fields have ordinary value semantics and carry no token.
func ownedByteField(t *types.Type) *types.Field {
	if !t.IsStruct() {
		return nil
	}
	var owner *types.Field
	for _, f := range t.Fields() {
		if f.Type.IsScalar() {
			continue
		}
		if owner != nil || !types.Identical(f.Type, types.NewSlice(types.ByteType)) {
			return nil
		}
		owner = f
	}
	return owner
}

func byteConstructorFor(fn *ir.Func) *byteConstructor {
	t := fn.Type()
	if fn.IsClosure() || fn.Wrapper() || fn.ABIWrapper() || fn.Sym().Linkname != "" ||
		fn.Pragma&ir.Nosplit != 0 || t.Recv() != nil || t.NumParams() == 0 || t.NumResults() != 1 ||
		len(fn.Body) == 0 {
		return nil
	}
	for _, param := range t.Params() {
		if !param.Type.IsScalar() {
			return nil
		}
	}
	last := len(fn.Body) - 1
	ret, ok := fn.Body[last].(*ir.ReturnStmt)
	if !ok || len(ret.Results) != 1 || len(ret.Init()) != 0 {
		return nil
	}
	slot := &ret.Results[0]
	resultType := t.Result(0).Type
	var text *ir.ConvExpr
	if resultType == types.Types[types.TSTRING] {
		conv, ok := (*slot).(*ir.ConvExpr)
		if !ok || conv.Op() != ir.OBYTES2STR || len(conv.Init()) != 0 {
			return nil
		}
		text = conv
		slot = &conv.X
		resultType = types.NewSlice(types.ByteType)
	}
	// Copy scalar arguments or constants verbatim. Reject calls, loads and
	// other expressions that could change evaluation order around make.
	if lit, ok := (*slot).(*ir.CompLitExpr); ok && lit.Op() == ir.OSTRUCTLIT {
		owner := ownedByteField(resultType)
		if owner == nil && last == 0 {
			return multiByteConstructor(fn, lit)
		}
		if owner == nil || len(lit.Init()) != 0 {
			return nil
		}
		slot = nil
		for _, elem := range lit.List {
			field, ok := elem.(*ir.StructKeyExpr)
			if !ok || len(field.Init()) != 0 || len(field.Value.Init()) != 0 {
				return nil
			}
			if field.Field == owner {
				slot = &field.Value
			} else if field.Value.Op() != ir.OLITERAL {
				if name, ok := field.Value.(*ir.Name); !ok || name.Class != ir.PPARAM {
					return nil
				}
			}
		}
		if slot == nil {
			return nil
		}
		resultType = owner.Type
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
			if !ok || index.X != b || !ir.IsSmallIntConst(index.Index) || store.Y == nil || len(store.Y.Init()) != 0 || !constructorScalar(store.Y) {
				return nil
			}
		}
		if *slot != b {
			return nil
		}
		slot = &as.Y
	}
	m, ok := (*slot).(*ir.MakeExpr)
	if !ok || m.Op() != ir.OMAKESLICE || m.Cap != nil ||
		len(m.Init()) != 0 || !types.Identical(m.Type().Elem(), types.ByteType) || !types.Identical(m.Type(), resultType) {
		return nil
	}
	length := -1
	for i, param := range t.Params() {
		if param.Type == types.Types[types.TINT] && param.Nname == m.Len {
			length = i
			break
		}
	}
	if length < 0 {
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
	return &byteConstructor{length: length, alloc: m, result: slot, text: text}
}

func constructorScalar(n ir.Node) bool {
	if n.Op() == ir.OLITERAL {
		return true
	}
	x, ok := n.(*ir.Name)
	return ok && x.Class == ir.PPARAM && x.Type().IsScalar()
}

// A direct literal may transfer up to four independent region tokens.
// Require distinct length parameters and explicit backing for every slice.
func multiByteConstructor(fn *ir.Func, lit *ir.CompLitExpr) *byteConstructor {
	t := fn.Type()
	if len(lit.Init()) != 0 {
		return nil
	}
	count := 0
	for _, f := range lit.Type().Fields() {
		if f.Type.IsScalar() {
			continue
		}
		if !types.Identical(f.Type, types.NewSlice(types.ByteType)) {
			return nil
		}
		count++
	}
	if count < 2 || count > 4 {
		return nil
	}
	var parts []*byteConstructor
	used := map[int]bool{}
	for _, elem := range lit.List {
		field, ok := elem.(*ir.StructKeyExpr)
		if !ok || len(field.Init()) != 0 || len(field.Value.Init()) != 0 {
			return nil
		}
		if field.Field.Type.IsScalar() {
			if !constructorScalar(field.Value) {
				return nil
			}
			continue
		}
		m, ok := field.Value.(*ir.MakeExpr)
		if !ok || m.Op() != ir.OMAKESLICE || m.Cap != nil {
			return nil
		}
		index := -1
		for i, p := range t.Params() {
			if p.Type == types.Types[types.TINT] && p.Nname == m.Len {
				index = i
				break
			}
		}
		if index < 0 || used[index] {
			return nil
		}
		uses := 0
		ir.Visit(fn, func(n ir.Node) {
			if n == m.Len {
				uses++
			}
		})
		if uses != 1 {
			return nil
		}
		used[index] = true
		parts = append(parts, &byteConstructor{length: index, alloc: m, result: &field.Value})
	}
	if len(parts) != count {
		return nil
	}
	parts[0].more = parts[1:]
	return parts[0]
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
				if name, ok := n.Fun.(*ir.Name); ok && n.Op() == ir.OCALLFUNC && len(n.Args) == name.Type().NumParams() {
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
		parts := append([]*byteConstructor{c}, c.more...)
		valid := true
		// Moving a make into the argument list must not move a
		// length panic ahead of other side effects. Require plain
		// arguments after the first allocation and preserve make order.
		for _, call := range c.calls {
			if call.GoDefer {
				valid = false
			}
			for _, arg := range call.Args[c.length+1:] {
				if len(arg.Init()) != 0 || arg.Op() != ir.ONAME && arg.Op() != ir.OLITERAL {
					valid = false
				}
			}
		}
		for i, part := range parts {
			if i != 0 && part.length <= parts[i-1].length {
				valid = false
			}
			if len(fn.Dcl) <= part.length || fn.Dcl[part.length] != typ.Param(part.length).Nname {
				valid = false
			}
		}
		if !valid {
			continue
		}
		params := append([]*types.Field(nil), typ.Params()...)
		for _, part := range parts {
			old := fn.Dcl[part.length]
			backing := ir.NewNameAt(old.Pos(), old.Sym(), part.alloc.Type())
			backing.Curfn, backing.Class = fn, ir.PPARAM
			backing.SetUsed(true)
			field := types.NewField(backing.Pos(), backing.Sym(), backing.Type())
			field.Nname = backing
			params[part.length] = field
			fn.Dcl[part.length] = backing
			*part.result = backing
		}
		if c.text != nil {
			// No alias to the initialized bytes exists. Propagate the original
			// allocation through the string result in the escape graph.
			c.text.SetOp(ir.OBYTES2STRTMP)
		}
		fn.Nname.SetType(types.NewSignature(nil, params, typ.Results()))
		for _, call := range c.calls {
			if rewritten[call] {
				continue
			}
			rewritten[call] = true
			for _, part := range parts {
				m := ir.Copy(part.alloc).(*ir.MakeExpr)
				m.CallerOwned = true
				m.SetPos(call.Pos())
				m.Len = call.Args[part.length]
				call.Args[part.length] = m
			}
			if base.Debug.NoGCReport != 0 {
				base.WarnfAt(call.Pos(), "nogc: caller owns backing for %s", ir.FuncName(fn))
			}
		}
	}
}
