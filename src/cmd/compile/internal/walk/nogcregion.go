// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package walk

import (
	"cmd/compile/internal/base"
	"cmd/compile/internal/ir"
	"cmd/compile/internal/typecheck"
	"cmd/compile/internal/types"
	"internal/buildcfg"
)

// byteRegionTokens is scoped to Walk. Each site gets its own stack token
// even when two makes have identical lengths and element types.
var byteRegionTokens map[ir.Node]*ir.Name

// For a single, non-repeating site without user defers we can register
// cleanup in the slow branch. Never defer once per loop iteration.
var byteRegionCleanup ir.Nodes

func planByteRegions(fn *ir.Func) {
	if base.Flag.CompilingRuntime || base.Flag.N != 0 || base.Flag.ASan || base.Flag.MSan ||
		fn.Pragma&ir.Nosplit != 0 || fn.Wrapper() || fn.ABIWrapper() {
		return
	}

	// move2heap only recognizes stack addresses. A borrowed buffer must
	// never reach it. Tail calls can bypass our normal exit sequence.
	var collections map[*ir.MakeExpr]*collection
	if buildcfg.Experiment.NoGC && base.Debug.NoGCStrict == 2 && base.Debug.NoGCRegion == 2 {
		collections = planCollections(fn)
	}
	// order changes direct string comparisons and read-only map
	// lookups to OBYTES2STRTMP. Planning a loan before that rewrite
	// would leave a cleanup for a conversion that never took a loan.
	// Do not change the conversion here: order must still enforce the
	// evaluation order, including side effects of the other operand.
	var temporary map[ir.Node]bool
	markTemporary := func(x ir.Node) {
		if x.Op() == ir.OBYTES2STR {
			if temporary == nil {
				temporary = make(map[ir.Node]bool)
			}
			temporary[x] = true
		}
	}
	var sites, snapshots []ir.Node
	var appends []*ir.CallExpr
	lazy := true
	skip := ir.Any(fn, func(n ir.Node) bool {
		switch n.Op() {
		case ir.ODEFER, ir.OFOR, ir.ORANGE, ir.OGOTO:
			lazy = false
		case ir.OMOVE2HEAP, ir.OTAILCALL:
			return true
		case ir.OAPPEND:
			call := n.(*ir.CallExpr)
			if call.AppendNoAlias && call.Type().Elem().IsKind(types.TUINT8) {
				appends = append(appends, call)
			}
		case ir.OEQ, ir.ONE, ir.OLT, ir.OLE, ir.OGT, ir.OGE:
			if buildcfg.Experiment.HybridGC {
				e := n.(*ir.BinaryExpr)
				markTemporary(e.X)
				markTemporary(e.Y)
			}
		case ir.OINDEXMAP:
			if e := n.(*ir.IndexExpr); buildcfg.Experiment.HybridGC && !e.Assigned {
				markTemporary(e.Index)
			}
		case ir.OBYTES2STR:
			// A conversion must snapshot its input even when the result
			// never escapes. Never turn this into a writable alias.
			if base.Debug.NoGCRegion == 2 && (buildcfg.Experiment.ProcessHeap || buildcfg.Experiment.HybridGC || buildcfg.Experiment.NoGC) &&
				n.Esc() == ir.EscNone && !temporary[n] && len(snapshots) < 4 {
				snapshots = append(snapshots, n)
			}
		case ir.OMAKEMAP:
			m := n.(*ir.MakeExpr)
			if collections[m] != nil && len(sites) < 4 {
				sites = append(sites, m)
				lazy = false
			}
		case ir.OMAKESLICE:
			m := n.(*ir.MakeExpr)
			if len(sites) < 4 && regionCandidate(m) {
				sites = append(sites, m)
			}
		}
		return false
	})
	// Reserve the limited token budget for existing slice sites first.
	if len(sites) < 4 && len(snapshots) > 0 {
		sites = append(sites, snapshots[:min(4-len(sites), len(snapshots))]...)
		lazy = false
	}
	if skip || len(sites) == 0 {
		return
	}
	// The no-alias growth helpers may call freegc on the old backing
	// store. They cannot distinguish a borrowed slot from heap memory.
	for _, call := range appends {
		call.AppendNoAlias = false
	}

	// If there are user defers, register cleanup first. A defer installed before
	// a make may read the buffer via a closure, even during unwinding.
	byteRegionTokens = make(map[ir.Node]*ir.Name, len(sites))
	var prefix ir.Nodes
	tokenType := types.Types[types.TINT]
	release := "nogcRegionRelease"
	if base.Debug.NoGCRegion == 2 {
		tokenType = types.NewArray(tokenType, 3)
		release = "nogcRegionReleaseOS"
	}
	for _, site := range sites {
		token := typecheck.TempAt(fn.Pos(), fn, tokenType)
		byteRegionTokens[site] = token
		m, _ := site.(*ir.MakeExpr)
		if c := collections[m]; c != nil {
			if site.Op() == ir.OMAKEMAP {
				c.lowerMap(fn, token)
			}
			if len(c.appends) > 0 {
				if byteAppendTokens == nil {
					byteAppendTokens = make(map[*ir.CallExpr]*ir.Name)
				}
				for _, a := range c.appends {
					byteAppendTokens[a] = token
				}
			}
		}
		prefix.Append(typecheck.Stmt(ir.NewAssignStmt(fn.Pos(), token, nil)))
		call := typecheck.Call(fn.Pos(), typecheck.LookupRuntime(release),
			[]ir.Node{typecheck.NodAddrAt(fn.Pos(), token)}, false)
		d := ir.NewGoDeferStmt(fn.Pos(), ir.ODEFER, call)
		typecheck.Stmt(d)
		// Escape analysis has already run. This defer runs exactly once
		// per invocation and the wrapper captures only &token by value.
		d.SetEsc(ir.EscNever)
		clo := d.Call.(*ir.CallExpr).Fun.(*ir.ClosureExpr)
		clo.SetEsc(ir.EscNone)
		clo.Func.ClosureVars[0].Outer.SetByval(true)
		prefix.Append(d)
	}
	if lazy && len(sites) == 1 {
		orderBlock(&prefix, map[string][]*ir.Name{})
		byteRegionCleanup = prefix
	} else {
		fn.Body.Prepend(prefix...)
	}
}

func regionCandidate(n *ir.MakeExpr) bool {
	if n.Esc() != ir.EscNone || !n.Type().Elem().IsKind(types.TUINT8) || byteSliceBounds[n] != 0 {
		return false
	}
	capacity := n.Cap
	if capacity == nil {
		capacity = n.Len
	}
	// Match the existing makeslice path. Leave 64-bit arguments on
	// 32-bit targets to makeslice64, which checks for truncation.
	return (n.CallerOwned || !ir.IsSmallIntConst(capacity)) && n.Len.Type().Size() <= int64(types.PtrSize) &&
		capacity.Type().Size() <= int64(types.PtrSize)
}
