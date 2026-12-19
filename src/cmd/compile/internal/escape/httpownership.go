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

// Escape summaries alone cannot certify r.Header. For example, the
// ordinary escape graph assumes pointers loaded from a map already
// point into the heap. Reusing the map's value slices breaks that
// assumption. Check every use of the mutable roots before walk lowers
// calls, including the code in any nonescaping deferred closures.
type httpProof struct {
	batch
	seen      map[*ir.Func]bool
	text      bool
	noAdapter bool
	plans     map[*ir.Func]*httpUses
}

func httpProfile() string {
	if buildcfg.Experiment.HybridGC {
		return "hybridgc"
	}
	return "processheap"
}

func reportHTTPProof() bool {
	return base.Debug.HTTPOwnership > 1 || !buildcfg.Experiment.HybridGC && base.Debug.HTTPOwnership != 0
}

func checkHTTPHandlers(all []*ir.Func, oracles map[*ir.Func]*ir.ReassignOracle) {
	if buildcfg.GOOS != "linux" || buildcfg.GOARCH != "amd64" {
		return
	}
	if !(buildcfg.Experiment.ProcessHeap || (buildcfg.Experiment.HybridGC || base.Flag.Race) && base.Debug.HTTPOwnership != 0) || base.Flag.N != 0 || base.Flag.CompilingRuntime {
		return
	}
	b := batch{reassignOracles: oracles}
	p := httpProof{batch: b, seen: make(map[*ir.Func]bool), plans: make(map[*ir.Func]*httpUses)}
	text := httpProof{batch: b, seen: make(map[*ir.Func]bool), text: true}
	for _, fn := range all {
		if httpHandler(fn) && p.prove(fn) {
			fn.SetHTTPPrivate(true)
			fn.SetHTTPText(text.prove(fn))
			if base.Debug.NoGCReport != 0 || reportHTTPProof() {
				base.WarnfAt(fn.Pos(), httpProfile()+": private HTTP handler %s", ir.FuncName(fn))
			}
		}
	}
	// Mutating the IR earlier could change a later caller's proof.
	for _, fn := range all {
		if plan := p.plans[fn]; plan != nil {
			plan.lowerHTTPLog()
			plan.lowerHTTPJSON()
		}
	}
}

func httpNamed(t *types.Type, name string) bool {
	s := t.Sym()
	return s != nil && s.Pkg != nil && s.Pkg.Path == "net/http" && s.Name == name
}

func httpHandler(fn *ir.Func) bool {
	if fn == nil || fn.Dupok() || fn.Type().HasShape() || fn.Wrapper() || fn.ABIWrapper() || len(fn.Body) == 0 || fn.Type().Recv() != nil || fn.Type().NumResults() != 0 {
		return false
	}
	args := fn.Type().Params()
	return len(args) == 2 && httpNamed(args[0].Type, "ResponseWriter") && args[1].Type.IsPtr() && httpNamed(args[1].Type.Elem(), "Request")
}

// A cycle, unexamined callee, or missing escape summary is a negative
// result. The ordinary heap path remains valid for every rejected case.
func (p *httpProof) prove(fn *ir.Func) bool {
	if safe, ok := p.seen[fn]; ok {
		return safe
	}
	p.seen[fn] = false
	if !httpHandler(fn) {
		return false
	}
	args := fn.Type().Params()
	if parseLeaks(args[1].Note).Heap() == 0 {
		return false
	}
	r, _ := args[1].Nname.(*ir.Name)
	w, _ := args[0].Nname.(*ir.Name)
	if r == nil || w == nil {
		return false
	}
	u := httpUses{proof: p, fn: fn, r: r, w: w}
	u.findHTTPDecode()
	if u.unsafe(fn) {
		return false
	}
	if p.plans != nil {
		p.plans[fn] = &u
	}
	p.seen[fn] = true
	return true
}

// Like escape.call, follow static calls and immutable closure bindings,
// including captures specialized by the inliner. Verify every possible
// destination, not just the first handler registered at a route.
func (p *httpProof) forwards(fn *ir.Func, c *ir.CallExpr) bool {
	if c.Op() != ir.OCALLFUNC || len(c.Args) != 2 {
		return false
	}
	ro := p.reassignOracle(fn)
	v := ro.StaticValue(c.Fun)
	if target := ir.StaticCalleeName(v); target != nil {
		return p.prove(target.Func)
	}
	if name, ok := v.(*ir.Name); ok {
		set := resolveAssignedCallees(ro.FuncAssignments(name.Canonical()))
		for _, callee := range set {
			if !p.prove(callee.Func) {
				return false
			}
		}
		return len(set) > 0
	}
	return false
}

type httpUses struct {
	proof     *httpProof
	fn        *ir.Func
	r, w      *ir.Name
	path      []ir.Node
	logs      []*ir.CallExpr
	jsonCalls []*ir.CallExpr
	input     *httpDecodePlan
	adapters  []*ir.Name
}

func (u *httpUses) parent(i int) ir.Node {
	if i > len(u.path) {
		return nil
	}
	return u.path[len(u.path)-i]
}

func (u *httpUses) unsafe(n ir.Node) bool {
	switch n.Op() {
	case ir.OCALLFUNC:
		c := n.(*ir.CallExpr)
		if u.proof.plans != nil && u.httpJSON(c) {
			u.jsonCalls = append(u.jsonCalls, c)
		}
		if u.proof.plans != nil && httpPrint(c) {
			u.logs = append(u.logs, c)
		}
	case ir.OGO:
		return true
	case ir.OCLOSURE:
		cl := n.(*ir.ClosureExpr)
		if cl.Esc() != ir.EscNone || u.unsafe(cl.Func) {
			return true
		}
	case ir.ONAME:
		name := n.(*ir.Name).Canonical()
		if name == u.r && !u.request(n) || name == u.w && !u.writer(n) {
			if reportHTTPProof() {
				base.WarnfAt(n.Pos(), httpProfile()+": unproven %v in %s, use %v", n, ir.FuncName(u.fn), u.parent(1).Op())
			}
			return true
		}
	}
	u.path = append(u.path, n)
	bad := ir.DoChildren(n, u.unsafe)
	u.path = u.path[:len(u.path)-1]
	return bad
}

func httpMethod(n ir.Node, recv ir.Node, method string) bool {
	if a, ok := n.(*ir.AssignListStmt); ok {
		want := "net/http.Header." + method
		if method == "UserAgent" || method == "PathValue" {
			want = "net/http.(*Request)." + method
		}
		return httpInlineIndex(a, recv, want) >= 0
	}
	c, ok := n.(*ir.CallExpr)
	if !ok || c.Op() != ir.OCALLFUNC || len(c.Args) == 0 || c.Args[0] != recv || c.Fun.Op() != ir.OMETHEXPR {
		return false
	}
	return c.Fun.(*ir.SelectorExpr).Sel.Name == method
}

func (u *httpUses) request(n ir.Node) bool {
	if httpMethod(u.parent(1), n, "UserAgent") || httpMethod(u.parent(1), n, "PathValue") {
		return !u.proof.text || u.consumedString(1)
	}
	switch x := u.parent(1).(type) {
	case *ir.CallExpr:
		return len(x.Args) == 2 && x.Args[1] == n && u.proof.forwards(u.fn, x)
	case *ir.SelectorExpr:
		if x.Op() != ir.ODOTPTR || x.X != n {
			return false
		}
		next := u.parent(2)
		switch x.Sel.Name {
		case "Body":
			return u.input != nil && u.input.limit == next && u.input.limit.Args[1] == x
		case "Header":
			return httpMethod(next, x, "Get") && (!u.proof.text || u.consumedString(2))
		case "URL":
			y, ok := next.(*ir.SelectorExpr)
			if !ok || y.Op() != ir.ODOTPTR || y.X != x || !y.Type().IsString() {
				return false
			}
			return u.parent(3) != nil && u.parent(3).Op() != ir.OADDR && (!u.proof.text || u.consumedString(2))
		default:
			// Even a bare string assignment can publish input bytes.
			if next == nil || next.Op() == ir.OADDR {
				return false
			}
			return !x.Type().HasPointers() || x.Type().IsString() && (!u.proof.text || u.consumedString(1))
		}
	}
	return false
}

// A ResponseWriter may expose its mutable Header. A direct Write or
// WriteHeader is synchronous on the server writer. Header is allowed
// only as the receiver of an immediately consumed header operation.
func (u *httpUses) writer(n ir.Node) bool {
	switch x := u.parent(1).(type) {
	case *ir.SelectorExpr:
		c, ok := u.parent(2).(*ir.CallExpr)
		if !ok || c.Op() != ir.OCALLINTER || c.Fun != x || x.X != n {
			return false
		}
		switch x.Sel.Name {
		case "Write", "WriteHeader":
			return true
		case "Header":
			next := u.parent(3)
			return httpMethod(next, c, "Set") || httpMethod(next, c, "Get")
		}
	case *ir.CallExpr:
		if u.input != nil && u.input.limit == x && x.Args[0] == n {
			return true
		}
		return len(x.Args) == 2 && x.Args[0] == n && u.proof.forwards(u.fn, x)
	case *ir.ConvExpr:
		// A stored encoder could retain the writer past the response.
		if x.Op() == ir.OCONVIFACE && x.Implicit() {
			depth := 2
			if _, ok := u.parent(depth).(*ir.AssignListStmt); ok {
				depth++
			}
			if c, ok := u.parent(depth + 1).(*ir.CallExpr); ok && u.httpJSON(c) && c.Args[0] == u.parent(depth) && httpJSONWriter(c.Args[0]) == x {
				return true
			}
		}
		// fmt uses its first argument solely as the destination of Write.
		c, ok := u.parent(2).(*ir.CallExpr)
		if !ok || c.Op() != ir.OCALLFUNC || len(c.Args) == 0 || c.Args[0] != x || x.Op() != ir.OCONVIFACE {
			return false
		}
		target := ir.StaticCalleeName(c.Fun)
		if target != nil && target.Sym().Pkg.Path == "fmt" {
			switch target.Sym().Name {
			case "Fprint", "Fprintf", "Fprintln":
				return true
			}
		}
	case *ir.AssignStmt:
		// A logging middleware may count bytes in a local wrapper.
		if x.Y == n && x.Op() == ir.OAS {
			return u.forwardingWriter(x)
		}
	}
	return false
}

// Permit a narrowly defined forwarding adapter. It must have a single
// ResponseWriter field, integer counters and locally inspectable methods.
// Never infer that an adapter is transparent just from its interface.
func (u *httpUses) forwardingWriter(bind *ir.AssignStmt) bool {
	field, ok := bind.X.(*ir.SelectorExpr)
	if !ok || field.Op() != ir.ODOT || !httpNamed(field.Type(), "ResponseWriter") {
		return false
	}
	local, ok := field.X.(*ir.Name)
	if !ok || local.Class != ir.PAUTO || local.Curfn != u.fn || u.proof.noAdapter {
		return false
	}
	t := local.Type()
	if !t.IsStruct() || t.Sym() == nil || len(t.Methods()) != 3 {
		return false
	}
	for _, f := range t.Fields() {
		if f.Sym != field.Sel && !f.Type.IsInteger() {
			return false
		}
	}
	for _, m := range t.Methods() {
		f, ok := m.Nname.(*ir.Name)
		if !ok || f.Func == nil || len(f.Func.Body) == 0 || m.Embedded != 0 {
			return false
		}
		recv, ok := f.Func.Type().Recv().Nname.(*ir.Name)
		if !ok || !recv.Type().IsPtr() || recv.Type().Elem() != t {
			return false
		}
		switch m.Sym.Name {
		case "Header", "Write", "WriteHeader":
		default:
			return false
		}
		if !u.adapterUses(f.Func, recv, field, m.Sym.Name) {
			return false
		}
	}
	if !u.adapterUses(u.fn, local, field, "") {
		return false
	}
	// Never move an adapter to the stack if a downstream adapter
	// could store its address in a heap-allocated interface field.
	if u.proof.plans != nil && t.Size() <= 128 && HeapAllocReason(local) == "" {
		leaf := httpProof{batch: u.proof.batch, seen: make(map[*ir.Func]bool), noAdapter: true}
		v := httpUses{proof: &leaf}
		if v.adapterUses(u.fn, local, field, "") {
			u.adapters = append(u.adapters, local)
		}
	}
	return true
}

// Inspect every occurrence of the adapter and its receiver, including
// uses in closure bodies. A published wrapper also publishes the writer.
func (u *httpUses) adapterUses(fn *ir.Func, root *ir.Name, field *ir.SelectorExpr, method string) bool {
	a := httpUses{fn: fn}
	var bad func(ir.Node) bool
	bad = func(n ir.Node) bool {
		if n.Op() == ir.OGO {
			return true
		}
		if cl, ok := n.(*ir.ClosureExpr); ok && (cl.Esc() != ir.EscNone || bad(cl.Func)) {
			return true
		}
		if v, ok := n.(*ir.Name); ok && v.Canonical() == root {
			parent := a.parent(1)
			switch x := parent.(type) {
			case *ir.Decl:
				return method != ""
			case *ir.AssignStmt:
				return method != "" || x.X != v || x.Y != nil
			case *ir.SelectorExpr:
				if x.X != v || x.Op() != ir.ODOT && x.Op() != ir.ODOTPTR {
					return true
				}
				if x.Type().IsInteger() {
					return a.parent(2) == nil || a.parent(2).Op() == ir.OADDR
				}
				if method == "" {
					return x != field
				}
				s, ok := a.parent(2).(*ir.SelectorExpr)
				if x.Sel != field.Sel || !ok || s.X != x || s.Sel.Name != method {
					return true
				}
				c, ok := a.parent(3).(*ir.CallExpr)
				if !ok || c.Op() != ir.OCALLINTER || c.Fun != s {
					return true
				}
				if method == "Header" {
					ret, ok := a.parent(4).(*ir.ReturnStmt)
					return !ok || len(ret.Results) != 1 || ret.Results[0] != c
				}
				return false
			case *ir.AddrExpr:
				conv, ok := a.parent(2).(*ir.ConvExpr)
				if method != "" || !ok || conv.Op() != ir.OCONVIFACE || !httpNamed(conv.Type(), "ResponseWriter") {
					return true
				}
				c, ok := a.parent(3).(*ir.CallExpr)
				return !ok || len(c.Args) != 2 || c.Args[0] != conv || !u.proof.forwards(fn, c)
			}
			return true
		}
		a.path = append(a.path, n)
		found := ir.DoChildren(n, bad)
		a.path = a.path[:len(a.path)-1]
		return found
	}
	return !bad(fn)
}
