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

// The standalone scheduler has a fixed number of stacks. Recognize a
// closed producer/consumer pair before inlining and escape analysis. Never
// change the escape result of an arbitrary send or general Go channel.
func LowerNoGCPipelines(funcs []*ir.Func) {
	for _, fn := range funcs {
		if fn.Sym().Name != "main" || fn.Sym().Pkg != types.LocalPkg {
			continue
		}
		for i, stmt := range fn.Body {
			def, ok := stmt.(*ir.AssignStmt)
			if !ok || !def.Def || def.Y == nil || def.Y.Op() != ir.OMAKECHAN {
				continue
			}
			q, ok := def.X.(*ir.Name)
			if !ok || !types.Identical(q.Type(), types.NewChan(types.NewSlice(types.ByteType), types.Cboth)) {
				continue
			}
			if !lowerPipe(funcs, fn, i, q, def.Y.(*ir.MakeExpr)) {
				base.ErrorfAt(def.Pos(), 0, "nogc: expected one chan []byte of capacity 1..64, a direct worker, a producer loop and close")
			}
			return
		}
	}
}

// A go statement is already normalized to a wrapper with a single
// evaluated argument. Accept only the compiler's capture of q and a
// static same-package worker. Nothing with side effects may be dropped.
func pipeWorker(stmt ir.Node, q *ir.Name) *ir.Func {
	g, ok := stmt.(*ir.GoDeferStmt)
	if !ok || g.Op() != ir.OGO || len(g.Init()) != 2 || g.Init()[0].Op() != ir.ODCL {
		return nil
	}
	as, ok := g.Init()[1].(*ir.AssignListStmt)
	if !ok || len(as.Init()) != 0 || len(as.Lhs) != 1 || len(as.Rhs) != 1 || as.Rhs[0] != q {
		return nil
	}
	c, ok := g.Call.(*ir.CallExpr)
	if !ok || len(c.Args) != 0 || len(c.Init()) != 0 {
		return nil
	}
	cl, ok := c.Fun.(*ir.ClosureExpr)
	if !ok || !cl.Func.Wrapper() || len(cl.Func.Body) != 1 || len(cl.Func.ClosureVars) != 1 ||
		cl.Func.ClosureVars[0].Outer != as.Lhs[0] {
		return nil
	}
	inner, ok := cl.Func.Body[0].(*ir.CallExpr)
	if !ok || len(inner.Init()) != 0 || len(inner.Args) != 1 || inner.Args[0] != cl.Func.ClosureVars[0] {
		return nil
	}
	name, ok := inner.Fun.(*ir.Name)
	if !ok || name.Class != ir.PFUNC || name.Sym().Pkg != types.LocalPkg || name.Func == nil || name.Func.IsClosure() ||
		name.Func.Pragma&ir.Nosplit != 0 || name.Sym().Linkname != "" {
		return nil
	}
	sig := name.Type()
	if sig.NumParams() != 1 || sig.NumResults() != 0 || sig.Recv() != nil || !types.Identical(sig.Param(0).Type, q.Type()) {
		return nil
	}
	return name.Func
}

func pipeUses(fn *ir.Func, x ir.Node) int {
	count := 0
	ir.Visit(fn, func(n ir.Node) {
		if n == x {
			count++
		}
	})
	return count
}

// An index denotes a byte value. Reject every use that might create a
// second slice, retain an interior pointer, or bypass a transfer.
func messageBody(body ir.Nodes, b *ir.Name) bool {
	var bad func(ir.Node, ir.Node, ir.Node) bool
	bad = func(n, p, g ir.Node) bool {
		switch n.Op() {
		case ir.OCLOSURE, ir.OGO, ir.ODEFER, ir.OGOTO, ir.OCONTINUE, ir.OBREAK, ir.ORETURN, ir.OSEND:
			return true
		}
		if n == b {
			switch v := p.(type) {
			case *ir.IndexExpr:
				return v.X != b || (g != nil && g.Op() == ir.OADDR)
			case *ir.UnaryExpr:
				return v.Op() != ir.OLEN && v.Op() != ir.OCAP
			}
			return true
		}
		return ir.DoChildren(n, func(child ir.Node) bool { return bad(child, n, p) })
	}
	for _, s := range body {
		if bad(s, nil, nil) {
			return false
		}
	}
	return true
}

func pipeCall(n ir.Node, name string, args ...ir.Node) ir.Node {
	return typecheck.Call(n.Pos(), typecheck.LookupRuntime(name), args, false)
}

func lowerPipe(funcs []*ir.Func, main *ir.Func, start int, q *ir.Name, mk *ir.MakeExpr) bool {
	if start+4 > len(main.Body) || len(mk.Init()) != 0 || !ir.IsSmallIntConst(mk.Len) {
		return false
	}
	capacity := ir.Int64Val(mk.Len)
	if capacity < 1 || capacity > 64 {
		return false
	}
	group := main.Body[start : start+4]
	// A constant number of identical launches has no side effects
	// beyond registering the consumer. Do not elide a variable bound,
	// an iteration variable, a captured value or another statement.
	launch := group[1]
	count := int64(1)
	if r, ok := launch.(*ir.RangeStmt); ok {
		if len(r.Init()) != 0 || r.Key != nil || r.Value != nil || r.Label != nil || len(r.Body) != 1 ||
			!r.X.Type().IsInteger() || !ir.IsSmallIntConst(r.X) || len(r.X.Init()) != 0 {
			return false
		}
		count = ir.Int64Val(r.X)
		if count < 1 || count > 4 {
			base.ErrorfAt(r.Pos(), 0, "nogc: worker count must be in 1..4")
			return true
		}
		launch = r.Body[0]
	}
	worker := pipeWorker(launch, q)
	close, ok := group[3].(*ir.UnaryExpr)
	if worker == nil || !ok || close.Op() != ir.OCLOSE || close.X != q || len(close.Init()) != 0 {
		return false
	}
	loop, ok := group[2].(*ir.RangeStmt)
	if !ok || !loop.X.Type().IsInteger() || len(loop.Body) < 2 ||
		ir.Any(loop, func(n ir.Node) bool { return n.Op() == ir.ORETURN }) {
		return false
	}
	var def *ir.AssignStmt
	var msg *ir.Name
	sendAt := -1
	for i, stmt := range loop.Body {
		if send, ok := stmt.(*ir.SendStmt); ok && send.Chan == q {
			if i != len(loop.Body)-1 {
				for _, later := range loop.Body[i+1:] {
					if ir.Any(later, func(n ir.Node) bool { return n == send.Value }) {
						base.ErrorfAt(later.Pos(), 0, "nogc: use after send of %v", send.Value)
						return true
					}
				}
				base.ErrorfAt(loop.Body[i+1].Pos(), 0, "nogc: ownership transfer must end the producer iteration")
				return true
			}
			msg, _ = send.Value.(*ir.Name)
			if msg == nil || len(send.Init()) != 0 {
				return false
			}
			sendAt = i
		}
	}
	// q occurs only in its declaration, definition, launch capture, send and close.
	if sendAt < 1 || pipeUses(main, q) != 5 {
		return false
	}
	defAt := -1
	for i, stmt := range loop.Body[:sendAt] {
		if a, ok := stmt.(*ir.AssignStmt); ok && a.Def && a.X == msg {
			def = a
			defAt = i
		}
	}
	if def == nil || msg.Class != ir.PAUTO || len(def.Init()) != 1 || def.Init()[0].Op() != ir.ODCL {
		return false
	}
	alloc, ok := def.Y.(*ir.MakeExpr)
	if !ok || alloc.Op() != ir.OMAKESLICE || !types.Identical(alloc.Type(), q.Type().Elem()) || alloc.Cap != nil ||
		len(alloc.Init()) != 0 || (!ir.IsSmallIntConst(alloc.Len) && alloc.Len.Type() != types.Types[types.TINT]) {
		return false
	}
	if !messageBody(loop.Body[defAt+1:sendAt], msg) {
		base.ErrorfAt(def.Pos(), 0, "nogc: sent buffer must have exclusive ownership")
		return true
	}
	// The range variable is scoped to one delivery. Reject escape paths
	// before replacing the range and its receive with scheduler operations.
	in, ok := worker.Type().Param(0).Nname.(*ir.Name)
	if !ok || pipeUses(worker, in) != 1 {
		return false
	}
	var recv *ir.RangeStmt
	recvAt := -1
	for i, stmt := range worker.Body {
		if r, ok := stmt.(*ir.RangeStmt); ok && r.X == in {
			recv = r
			recvAt = i
		}
	}
	if recv == nil || !recv.Def || recv.Value != nil || recv.Label != nil || len(recv.Init()) != 1 || recv.Init()[0].Op() != ir.ODCL {
		return false
	}
	value, ok := recv.Key.(*ir.Name)
	if !ok || value.Class != ir.PAUTO || !messageBody(recv.Body, value) {
		base.ErrorfAt(recv.Pos(), 0, "nogc: received buffer may not escape its iteration")
		return true
	}
	// The wrapper is the only permitted reference to this worker. In
	// particular, the rewritten receiver must never run on the main stack.
	wrap := launch.(*ir.GoDeferStmt).Call.(*ir.CallExpr).Fun.(*ir.ClosureExpr)
	for _, f := range funcs {
		refs := 0
		recursive := false
		ir.VisitFuncAndClosures(f, func(n ir.Node) {
			if n == worker.Nname {
				refs++
			}
			if n == main.Nname {
				recursive = true
			}
		})
		expected := 0
		if f == main || f == wrap.Func {
			expected = 1
		}
		if recursive || refs != expected {
			return false
		}
	}
	for _, f := range []*ir.Func{main, worker} {
		if ir.Any(f, func(n ir.Node) bool {
			switch n.Op() {
			case ir.OGOTO, ir.OLABEL:
				return true
			case ir.OCLOSURE:
				return n != wrap
			}
			return false
		}) {
			return false
		}
	}
	ir.WithFunc(worker, func() {
		get := ir.NewAssignStmt(recv.Pos(), value, pipeCall(recv, "nogcCurrent"))
		get.Def = true
		get.SetInit(ir.TakeInit(recv))
		value.Defn = get
		body := append(ir.Nodes{typecheck.Stmt(get)}, recv.Body...)
		r := ir.NewForStmt(recv.Pos(), nil, pipeCall(recv, "nogcNext"), nil, body, false)
		r.SetTypecheck(1)
		worker.Body[recvAt] = r
	})
	ir.WithFunc(main, func() {
		stop := ir.NewGoDeferStmt(group[0].Pos(), ir.ODEFER, pipeCall(group[0], "nogcStop"))
		group[0] = typecheck.Stmt(stop)
		group[1] = pipeCall(group[1], "nogcLaunch", ir.NewInt(mk.Pos(), capacity), ir.NewInt(launch.Pos(), count), worker.Nname)
		def.Y = pipeCall(alloc, "nogcProduce", typecheck.Conv(alloc.Len, types.Types[types.TINT]))
		loop.Body[sendAt] = pipeCall(loop.Body[sendAt], "nogcSend", msg)
		group[3] = pipeCall(close, "nogcClose")
	})
	if base.Debug.NoGCReport != 0 {
		base.WarnfAt(def.Pos(), "nogc: exclusive transfer through bounded channel, capacity %d, workers %d", capacity, count)
	}
	return true
}

// LowerNoGCServe verifies the target before inlining. The Serve
// declaration has no implementation to fall back to through an alias.
// Keep the original argument list and evaluation order.
func LowerNoGCServe(funcs []*ir.Func) {
	isServe := func(n ir.Node) bool {
		name, ok := n.(*ir.Name)
		return ok && name.Class == ir.PFUNC && name.Sym().Pkg != nil &&
			name.Sym().Pkg.Path == "nogcio" && name.Sym().Name == "Serve"
	}
	for _, fn := range funcs {
		ir.Visit(fn, func(n ir.Node) {
			if isServe(n) {
				base.ErrorfAt(fn.Pos(), 0, "nogc: nogcio.Serve must be called directly")
				return
			}
			call, ok := n.(*ir.CallExpr)
			if !ok || !isServe(call.Fun) || len(call.Args) != 5 {
				return
			}
			// Rewrite before descending into the callee, so invalid handlers
			// get one diagnostic instead of a spurious alias error too.
			call.Fun = typecheck.LookupRuntime("nogcServe")
			handler, ok := call.Args[4].(*ir.Name)
			if !ok || handler.Class != ir.PFUNC || handler.Func == nil || handler.Func.IsClosure() ||
				handler.Sym().Pkg != types.LocalPkg || handler.Sym().Linkname != "" ||
				handler.Func.Pragma&ir.Nosplit != 0 || handler.Type().Recv() != nil ||
				handler.Type().NumParams() != 0 || handler.Type().NumResults() != 0 {
				base.ErrorfAt(call.Pos(), 0, "nogc: Serve requires a named local handler of type func()")
				return
			}
		})
	}
}
