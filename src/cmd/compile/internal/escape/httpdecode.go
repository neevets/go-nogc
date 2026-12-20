// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package escape

import (
	"cmd/compile/internal/ir"
	"cmd/compile/internal/typecheck"
	"cmd/compile/internal/types"
	"internal/buildcfg"
)

// Recognize one immediate Decode into a private, addressable record.
// The reader, limiter and destination must never be published separately.
type httpDecodePlan struct {
	dst                 *ir.Name
	limit, ctor, decode *ir.CallExpr
}

func httpFunction(n ir.Node, pkg, name string, arity int) *ir.CallExpr {
	c, ok := n.(*ir.CallExpr)
	if !ok || c.Op() != ir.OCALLFUNC || c.GoDefer || len(c.Args) != arity {
		return nil
	}
	f, ok := c.Fun.(*ir.Name)
	if !ok || f.Class != ir.PFUNC || f.Sym().Name != name || f.Sym().Pkg.Path != pkg {
		return nil
	}
	return c
}

func (u *httpUses) findHTTPDecode() {
	if !buildcfg.Experiment.JSONv2 {
		return
	}
	ir.Visit(u.fn, func(n ir.Node) {
		c, ok := n.(*ir.CallExpr)
		if !ok || c.Op() != ir.OCALLFUNC || c.GoDefer || len(c.Args) != 2 || c.Fun.Op() != ir.OMETHEXPR || c.Fun.(*ir.SelectorExpr).Sel.Name != "Decode" {
			return
		}
		ctor := httpFunction(c.Args[0], "encoding/json", "NewDecoder", 1)
		if ctor == nil || len(ctor.Init()) != 0 || len(ctor.Fun.Init()) != 0 {
			return
		}
		reader := ctor.Args[0]
		if cv, ok := reader.(*ir.ConvExpr); ok && cv.Op() == ir.OCONVIFACE && cv.Implicit() {
			reader = cv.X
		}
		limit := httpFunction(reader, "net/http", "MaxBytesReader", 3)
		if limit == nil || limit.Args[0] != u.w || !ir.IsSmallIntConst(limit.Args[2]) || ir.Int64Val(limit.Args[2]) < 1 || ir.Int64Val(limit.Args[2]) > 64<<10 {
			return
		}
		body, ok := limit.Args[1].(*ir.SelectorExpr)
		if !ok || body.Op() != ir.ODOTPTR || body.X != u.r || body.Sel.Name != "Body" {
			return
		}
		box, ok := c.Args[1].(*ir.ConvExpr)
		if !ok || box.Op() != ir.OCONVIFACE || !box.Implicit() {
			return
		}
		addr, ok := box.X.(*ir.AddrExpr)
		if !ok || addr.Op() != ir.OADDR {
			return
		}
		dst, ok := addr.X.(*ir.Name)
		if !ok || dst.Class != ir.PAUTO || dst.Curfn != u.fn || !httpJSONRecord(dst.Type(), buildcfg.Experiment.HybridGC) {
			return
		}
		u.input = &httpDecodePlan{dst, limit, ctor, c}
	})
	if u.input != nil && !u.privateDestination() {
		u.input = nil
	}
}

// Whitelist the declaration, this address, field writes and immediate
// value encoding. Even a local alias or a closure capture rejects reuse.
func (u *httpUses) privateDestination() bool {
	d := u.input
	dst := d.dst
	addr := d.decode.Args[1].(*ir.ConvExpr).X
	var bad func(ir.Node, ir.Node, ir.Node) bool
	bad = func(n, p, g ir.Node) bool {
		if n.Op() == ir.OCLOSURE || n.Op() == ir.OGO || n.Op() == ir.ODEFER {
			return true
		}
		if n == dst {
			switch x := p.(type) {
			case *ir.Decl:
				return false
			case *ir.AssignStmt:
				return x.X != dst || x.Y != nil
			case *ir.AddrExpr:
				return x != addr
			case *ir.SelectorExpr:
				// Decode can append into an existing slice. Preloading a
				// slice can publish borrowed strings through an external
				// backing array even when the record itself stays local.
				a, ok := g.(*ir.AssignStmt)
				return !ok || a.X != x || x.Op() != ir.ODOT || a.Op() != ir.OAS || x.Type().IsSlice()
			case *ir.ConvExpr:
				c, ok := g.(*ir.CallExpr)
				return !ok || !u.httpJSON(c) || c.Args[1] != x
			}
			return true
		}
		return ir.DoChildren(n, func(child ir.Node) bool { return bad(child, n, p) })
	}
	return !bad(u.fn, nil, nil)
}

func (d *httpDecodePlan) lower() {
	d.dst.SetEsc(ir.EscNone)
	redirectHTTP(d.limit, "privateMaxBytesReader")
	pkg := types.NewPkg("encoding/json", "json")
	d.ctor.Fun = ir.NewFunc(d.ctor.Pos(), d.ctor.Pos(), pkg.Lookup("httpNewDecoder"), d.ctor.Fun.Type()).Nname
	c := d.decode
	pos := c.Pos()
	field := func(t *types.Type) *types.Field { return types.NewField(pos, nil, t) }
	text := types.NewPtr(types.NewSlice(types.ByteType))
	helper := ir.NewFunc(pos, pos, types.NewPkg("net/http", "http").Lookup("privateJSONText"), types.NewSignature(nil, nil, []*types.Field{field(text)}))
	c.Args = append(c.Args, typecheck.Call(pos, helper.Nname, nil, false))
	sig := types.NewSignature(nil, []*types.Field{field(c.Args[0].Type()), field(c.Args[1].Type()), field(text)}, []*types.Field{field(c.Type())})
	name := "httpDecode"
	if buildcfg.Experiment.HybridGC {
		// Pass the original io.Reader, preserving argument evaluation.
		// The slot supplies both the decoder and its typed destination.
		c.Args[0] = d.ctor.Args[0]
		name = "httpDecodeSlot"
		sig = addHTTPJSONCache(c)
	}
	c.Fun = ir.NewFunc(pos, pos, pkg.Lookup(name), sig).Nname
}

// Pass a typed slot handle explicitly. Avoid any new implicit runtime
// roots or untyped pointers into Go objects. A direct call outside a
// certified server dispatch receives nil and keeps the ordinary lifetime.
func addHTTPJSONCache(c *ir.CallExpr) *types.Type {
	pos := c.Pos()
	field := func(t *types.Type) *types.Field { return types.NewField(pos, nil, t) }
	result := field(types.NewPtr(types.Types[types.TINTER]))
	helper := ir.NewFunc(pos, pos, types.NewPkg("net/http", "http").Lookup("privateJSONCache"), types.NewSignature(nil, nil, []*types.Field{result}))
	c.Args = append(c.Args, typecheck.Call(pos, helper.Nname, nil, false))
	params := make([]*types.Field, len(c.Args))
	for i, arg := range c.Args {
		params[i] = field(arg.Type())
	}
	return types.NewSignature(nil, params, []*types.Field{field(c.Type())})
}
