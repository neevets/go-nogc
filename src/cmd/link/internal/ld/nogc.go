// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ld

import (
	"cmd/internal/objabi"
	"cmd/link/internal/loader"
	"internal/abi"
	"slices"
	"strings"
)

// checkStandalone runs after the reachability fixpoint, including methods,
// wrappers, function values and init tasks. Never infer safety just from
// the absence of a few known GC entry points.
func (d *deadcodePass) checkStandalone() {
	ctxt, ldr := d.ctxt, d.ldr
	if ctxt.BuildMode != BuildModeExe || !ctxt.IsInternal() || iscgo || d.dynlink || *flagEntrySymbol != "_rt0_amd64_linux" {
		Exitf("nogc: require internal linking, a static executable and the linux/amd64 entry point")
	}
	if s := ctxt.mainInittasks; s != 0 && ldr.SymSize(s) != 0 {
		Exitf("nogc: dynamic package initialization is unsupported")
	}
	if s := ldr.Lookup("runtime.nogcStack", 0); s == 0 || !ldr.AttrReachable(s) {
		Exitf("nogc: missing standalone runtime stack")
	}
	fail := func(s loader.Sym, reason string) {
		var path []string
		for ; s != 0; s = ldr.Reachparent[s] {
			path = append(path, ldr.SymName(s))
		}
		slices.Reverse(path)
		Exitf("nogc: %s: %s", reason, strings.Join(path, " -> "))
	}
	// Check data references as well as code. Type layouts and stack maps
	// (runtime.gcbits.*) are ordinary pointer metadata.
	var unchecked, indirect loader.Sym
	for i, n := 1, ldr.NSym(); i < n; i++ {
		s := loader.Sym(i)
		if !ldr.AttrReachable(s) {
			continue
		}
		name := ldr.SymName(s)
		if strings.HasPrefix(name, "runtime.gc") && !strings.HasPrefix(name, "runtime.gcbits.") ||
			strings.HasPrefix(name, "runtime.writeBarrier") || strings.HasPrefix(name, "runtime.wbBuf") ||
			name == "runtime.bgsweep" || name == "runtime.sweepone" || name == "runtime.mallocgc" {
			fail(s, "collector, heap or write barrier reachable")
		}
		if !ldr.SymType(s).IsText() {
			continue
		}
		if ldr.SymPkg(s) == "main" {
			fi := ldr.FuncInfo(s)
			if !fi.Valid() || fi.FuncFlag()&abi.FuncFlagAsm != 0 {
				fail(s, "unaudited application assembly")
			}
		} else if !standaloneText(name) && unchecked == 0 {
			unchecked = s
		}
		// amd64 emits R_CALLIND for register calls. The sole permitted
		// indirect site consumes stack records checked by the compiler.
		relocs := ldr.Relocs(s)
		callback := name == "runtime.nogcRunDefers" && ldr.SymPkg(s) == "runtime"
		for j := 0; j < relocs.Count(); j++ {
			if relocs.At(j).Type() == objabi.R_CALLIND {
				if !callback && indirect == 0 {
					indirect = s
				}
				callback = false
			}
		}
	}
	if indirect != 0 {
		fail(indirect, "unclassified indirect call")
	}
	if unchecked != 0 {
		fail(unchecked, "unaudited runtime or dependency")
	}
}

// Keep this list deliberately small. Any change to the runtime's live
// code, including assembler helpers, must be reviewed before admission.
func standaloneText(name string) bool {
	switch name {
	case "go:textfipsstart", "go:textfipsend",
		"_rt0_amd64_linux", "runtime.settls", "runtime.schedinit", "runtime.main",
		"runtime.morestack", "runtime.morestack_noctxt", "runtime.exit", "runtime.unreachableMethod",
		"runtime.deferprocStack", "runtime.deferreturn", "runtime.nogcRunDefers",
		"runtime.gopanic", "runtime.nogcPanic", "runtime.panicBounds", "runtime.panicBounds64",
		"runtime.panicshift", "runtime.panicdivide", "runtime.panicoverflow",
		"runtime.nogcFinish", "runtime.nogcInstallSignals", "runtime.nogcFault",
		"runtime.sigreturn__sigaction",
		"runtime.nogcRegionAcquire", "runtime.nogcRegionStatic", "runtime.nogcRegionSliceOS",
		"runtime.nogcRegionReleaseOS", "runtime.sysAllocOS", "runtime.sysMmap", "runtime.sysMunmap",
		"runtime.memclrNoHeapPointers", "runtime.memequal", "runtime.memequal64",
		"runtime.strequal", "memeqbody",
		"runtime.gwrite", "runtime.write1", "runtime.printlock", "runtime.printunlock",
		"runtime.printint", "runtime.printuint", "runtime.printsp", "runtime.printstring", "runtime.printnl",
		"internal/strconv.RuntimeFormatBase10", "internal/strconv.formatBase10":
		return true
	}
	return false
}
