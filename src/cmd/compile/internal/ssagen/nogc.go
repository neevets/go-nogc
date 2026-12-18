// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ssagen

import (
	"strings"

	"cmd/compile/internal/base"
	"cmd/compile/internal/ssa"
)

// reportAllocCalls examines the calls that survived SSA optimization.
// A call can be conditional or use a fast path that allocates nothing.
// This is a diagnostic, not a transitive check of the call graph.
func reportAllocCalls(f *ssa.Func) {
	for _, block := range f.Blocks {
		for _, v := range block.Values {
			if !v.Op.IsCall() {
				continue
			}
			call, ok := v.Aux.(*ssa.AuxCall)
			if !ok {
				continue
			}
			if call.Fn == nil {
				base.WarnfAt(v.Pos, "nogc: %s: unresolved indirect call", f.Name)
				continue
			}
			if call.Fn.Name == "runtime.nogcRegionSliceOS" {
				base.WarnfAt(v.Pos, "nogc: %s: possible OS mapping via %s", f.Name, call.Fn.Name)
				continue
			}
			if mayAllocate(call.Fn.Name) {
				base.WarnfAt(v.Pos, "nogc: %s: possible allocation via %s", f.Name, call.Fn.Name)
			}
		}
	}
}

// Include the specialized variants of each helper, e.g. growsliceNoAlias
// and mallocgcSmallNoScanSC*. This list deliberately excludes panic calls.
func mayAllocate(name string) bool {
	name, ok := strings.CutPrefix(name, "runtime.")
	if !ok {
		return false
	}
	for _, prefix := range [...]string{
		"nogcRegionSlice", "makeslice", "growslice", "moveSlice", "mallocgc", "newobject",
		"makemap", "mapassign", "makechan", "newproc", "convT",
		"concatstring", "slicebytetostring", "slicerunetostring",
		"stringtoslicebyte", "stringtoslicerune",
	} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}
