// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package escape

import (
	"cmd/compile/internal/base"
	"cmd/compile/internal/ir"
	"cmd/compile/internal/types"
	"go/constant"
	"strings"
)

// Only compiler-created, transient variadics can be stack boxed. Reject
// explicit slices, dynamic formats, custom methods and complex verbs.
func httpPrint(c *ir.CallExpr) bool {
	name, ok := c.Fun.(*ir.Name)
	if !ok || name.Class != ir.PFUNC || name.Sym().Pkg.Path != "fmt" || c.GoDefer || !c.IsDDD {
		return false
	}
	var format string
	ln := name.Sym().Name == "Fprintln"
	if ln {
		if len(c.Args) != 2 {
			return false
		}
	} else {
		if name.Sym().Name != "Fprintf" || len(c.Args) != 3 || !ir.IsConst(c.Args[1], constant.String) {
			return false
		}
		format = ir.StringVal(c.Args[1])
	}
	list, ok := c.Args[len(c.Args)-1].(*ir.CompLitExpr)
	if !ok || list.Op() != ir.OSLICELIT || !list.Implicit() || !list.Transient() || list.Esc() != ir.EscNone || len(list.List) > 16 {
		return false
	}
	for _, arg := range list.List {
		box, ok := arg.(*ir.ConvExpr)
		if !ok || box.Op() != ir.OCONVIFACE || !box.Implicit() {
			return false
		}
		verb := byte('v')
		if !ln {
			i := strings.IndexByte(format, '%')
			if i < 0 || i+1 == len(format) {
				return false
			}
			verb, format = format[i+1], format[i+2:]
		}
		t := box.X.Type()
		switch {
		case t == types.Types[types.TSTRING]:
			if verb != 'v' && verb != 's' {
				return false
			}
		case t == types.Types[types.TINT]:
			if verb != 'v' && verb != 'd' {
				return false
			}
		case !ln && t.Sym() != nil && t.Sym().Pkg.Path == "time" && t.Sym().Name == "Duration":
			if verb != 'v' {
				return false
			}
		default:
			return false
		}
	}
	return !strings.Contains(format, "%")
}

// The value must be an immediate scalar argument to the audited print
// operation. A local alias, an inlined accessor with untracked uses or
// a write to an external header retains ordinary immutable storage.
func (u *httpUses) printedString(depth int) bool {
	value := u.parent(depth)
	box, ok := u.parent(depth + 1).(*ir.ConvExpr)
	if !ok || box.X != value {
		return false
	}
	list, ok := u.parent(depth + 2).(*ir.CompLitExpr)
	c, call := u.parent(depth + 3).(*ir.CallExpr)
	return ok && call && c.Op() == ir.OCALLFUNC && httpPrint(c) && c.Args[len(c.Args)-1] == list
}

// Both private functions have the same ABI as the call they replace.
// net/http is already a dependency of any certified HandlerFunc.
func redirectHTTP(c *ir.CallExpr, name string) {
	sym := types.NewPkg("net/http", "http").Lookup(name)
	c.Fun = ir.NewFunc(c.Pos(), c.Pos(), sym, c.Fun.Type()).Nname
}

func (u *httpUses) lowerHTTPLog() {
	for _, a := range u.adapters {
		a.SetEsc(ir.EscNone)
	}
	for _, c := range u.logs {
		ln := len(c.Args) == 2
		for _, arg := range c.Args[len(c.Args)-1].(*ir.CompLitExpr).List {
			box := arg.(*ir.ConvExpr)
			box.SetEsc(ir.EscNone)
			// Format returns a string consumed once. Do not change
			// its lifetime if another expression can observe it.
			if f, ok := box.X.(*ir.CallExpr); !ln && ok && f.Op() == ir.OCALLFUNC && f.Fun.Op() == ir.OMETHEXPR && len(f.Args) == 2 {
				t := f.Args[0].Type().Sym()
				if t != nil && t.Pkg.Path == "time" && t.Name == "Time" && f.Fun.(*ir.SelectorExpr).Sel.Name == "Format" {
					redirectHTTP(f, "privateLogTime")
				}
			}
		}
		// fmt.Fprintln consumes primitive string/int values synchronously
		// and only hands the completed byte buffer to its writer.
		if !ln {
			redirectHTTP(c, "privateLogf")
		}
	}
	if base.Debug.HTTPOwnership != 0 && len(u.logs)+len(u.adapters) > 0 {
		base.WarnfAt(u.fn.Pos(), "processheap: %s synchronous prints=%d local adapters=%d", ir.FuncName(u.fn), len(u.logs), len(u.adapters))
	}
}
