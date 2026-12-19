// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ld

import (
	"cmd/internal/objabi"
	"cmd/link/internal/loader"
	"internal/abi"
	"internal/buildcfg"
	"slices"
	"strings"
)

// checkStandalone runs after the reachability fixpoint, including methods,
// wrappers, function values and init tasks. Never infer safety just from
// the absence of a few known GC entry points.
func (d *deadcodePass) checkStandalone() {
	ctxt, ldr := d.ctxt, d.ldr
	entry, stack := "_rt0_amd64_linux", "runtime.nogcStack"
	if ctxt.IsWindows() {
		entry, stack = "_rt0_amd64_windows", "runtime.wintls"
	}
	exe := ctxt.BuildMode == BuildModeExe || (ctxt.IsWindows() && ctxt.BuildMode == BuildModePIE)
	if !exe || !ctxt.IsInternal() || iscgo || d.dynlink || *flagEntrySymbol != entry {
		Exitf("nogc: require internal linking, an executable and the %s entry point", entry)
	}
	if s := ctxt.mainInittasks; s != 0 && ldr.SymSize(s) != 0 {
		Exitf("nogc: dynamic package initialization is unsupported")
	}
	if s := ldr.Lookup(stack, 0); s == 0 || !ldr.AttrReachable(s) {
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
	var unchecked, indirect, rawSyscall loader.Sym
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
			pkg := ldr.SymPkg(s)
			if ldr.SymType(s).IsData() && objabi.NoGCImport(pkg) && strings.HasPrefix(name, pkg+".") &&
				!standaloneData(name, ldr.SymSize(s)) {
				fail(s, "unreviewed standard library data")
			}
			continue
		}
		if ldr.SymPkg(s) == "main" || !ctxt.IsWindows() && objabi.NoGCModule(ldr.SymPkg(s)) {
			fi := ldr.FuncInfo(s)
			if !fi.Valid() || fi.FuncFlag()&abi.FuncFlagAsm != 0 {
				fail(s, "unaudited application assembly")
			}
		} else if !ctxt.IsWindows() && objabi.NoGCLeaf(name) && objabi.NoGCImport(ldr.SymPkg(s)) {
			// Still check every relocation below.
		} else if !standaloneText(name) && unchecked == 0 {
			unchecked = s
		}
		// amd64 marks register calls with R_CALLIND. Accept the stack
		// callback and tightly scoped calls to imported Win64 functions.
		relocs := ldr.Relocs(s)
		callback := ldr.SymPkg(s) == "runtime" && (name == "runtime.nogcRunDefers" ||
			!ctxt.IsWindows() && (name == "runtime.nogcRunWorker" || name == "runtime.nogcNetWorker"))
		for j := 0; j < relocs.Count(); j++ {
			r := relocs.At(j)
			if r.Sym() != 0 && ldr.SymName(r.Sym()) == "internal/runtime/syscall/linux.Syscall6" &&
				(ldr.SymPkg(s) != "nogcio" || !objabi.NoGCLeaf(name) || !r.Type().IsDirectCall()) {
				rawSyscall = s
			}
			if r.Type() == objabi.R_CALLIND {
				if ctxt.IsWindows() && ldr.SymPkg(s) == "runtime" && winConsoleCall(ldr, s, j) {
					continue
				}
				if !callback && indirect == 0 {
					indirect = s
				}
				callback = false
			}
		}
	}
	if rawSyscall != 0 {
		fail(rawSyscall, "raw syscall outside nogcio")
	}
	if indirect != 0 {
		fail(indirect, "unclassified indirect call")
	}
	if unchecked != 0 {
		fail(unchecked, "unaudited runtime or dependency")
	}
}

// These unexported decoder tables are statically initialized and only
// read by the audited UTF-8 functions. Check their expected byte sizes.
func standaloneData(name string, size int64) bool {
	return objabi.NoGCMarker(name) && size == 0 ||
		name == "unicode/utf8.first" && size == 256 ||
		name == "unicode/utf8.acceptRanges" && size == 32
}

// Keep this list deliberately small. Any change to the runtime's live
// code, including assembler helpers, must be reviewed before admission.
func standaloneText(name string) bool {
	switch name {
	case "unicode/utf8.decodeRuneInStringSlow", "unicode/utf8.decodeRuneSlow", "unicode/utf8.encodeRuneNonASCII",
		"internal/runtime/syscall/linux.Syscall6", "internal/strconv.FormatBool", "internal/stringslite.HasPrefix", "internal/stringslite.HasSuffix",
		"internal/stringslite.CutPrefix", "internal/stringslite.CutSuffix",
		"_rt0_amd64_windows", "runtime.wintls", "runtime.nogcWindowsExit",
		"runtime.nogcExitCode", "runtime.nogcWindowsWrite",
		"go:textfipsstart", "go:textfipsend",
		"_rt0_amd64_linux", "runtime.settls", "runtime.schedinit", "runtime.main",
		"runtime.morestack", "runtime.morestack_noctxt", "runtime.exit", "runtime.unreachableMethod",
		"runtime.deferprocStack", "runtime.deferreturn", "runtime.nogcRunDefers",
		"runtime.gopanic", "runtime.nogcPanic", "runtime.panicBounds", "runtime.panicBounds64",
		"runtime.panicshift", "runtime.panicdivide", "runtime.panicoverflow",
		"runtime.nogcFinish", "runtime.nogcInstallSignals", "runtime.nogcFault",
		"runtime.sigreturn__sigaction",
		"runtime.nogcByteString", "runtime.nogcRegionAcquire", "runtime.nogcRegionStatic", "runtime.nogcRegionSliceOS",
		"runtime.nogcServe", "runtime.nogcNetStop", "runtime.nogcNetWorker", "runtime.nogcNetDispatch",
		"runtime.nogcReceive", "runtime.nogcReply", "runtime.nogcSocketIO",
		"runtime.nogcLaunch", "runtime.nogcSwitch", "runtime.nogcResume", "runtime.nogcRunWorker",
		"runtime.nogcWorkerExit", "runtime.nogcProduce", "runtime.nogcSend", "runtime.nogcNext",
		"runtime.nogcCurrent", "runtime.nogcClose", "runtime.nogcStop",
		"runtime.nogcFormatInteger", "runtime.nogcBufferLen", "runtime.nogcBufferReset", "runtime.nogcBufferSet",
		"runtime.nogcBufferView", "runtime.nogcBufferWrite", "runtime.nogcBufferWriteString", "runtime.nogcBufferWriteByte",
		"runtime.nogcGrow", "runtime.memmove", "runtime.nogcMapInit", "runtime.nogcMapAlloc",
		"runtime.nogcMapGet", "runtime.nogcMapRead", "runtime.nogcMapLen", "runtime.nogcMapStore",
		"runtime.nogcTableInit", "runtime.nogcTableGet", "runtime.nogcTableDelete", "runtime.nogcTableStore",
		"runtime.nogcTextMapInit", "runtime.nogcTextMapGet", "runtime.nogcTextMapRead", "runtime.nogcTextMapStore", "runtime.nogcTextMapDelete",
		"runtime.nogcKeyAt", "runtime.nogcKeyEqual", "runtime.nogcKeyHash",
		"runtime.nogcMapDelete", "runtime.nogcMapGrow", "runtime.nogcTableFor", "runtime.nogcHead", "runtime.nogcAt",
		"runtime.nogcRegionReleaseOS", "runtime.sysAllocOS", "runtime.sysMmap", "runtime.sysMunmap",
		"runtime.memclrNoHeapPointers", "runtime.memequal", "runtime.memequal64",
		"runtime.strequal", "memeqbody",
		"runtime.gwrite", "runtime.write1", "runtime.printlock", "runtime.printunlock",
		"runtime.printint", "runtime.printuint", "runtime.printbool", "runtime.printsp", "runtime.printstring", "runtime.printnl",
		"internal/strconv.RuntimeFormatBase10", "internal/strconv.formatBase10":
		return true
	}
	return false
}

// winConsoleCall checks MOVQ <import>(SB), AX followed immediately by
// CALL AX in the three audited Windows assembly helpers.
func winConsoleCall(ldr *loader.Loader, s loader.Sym, index int) bool {
	if index == 0 {
		return false
	}
	rs := ldr.Relocs(s)
	load, call := rs.At(index-1), rs.At(index)
	off := int(call.Off())
	code := ldr.Data(s)
	if load.Type() != objabi.R_PCREL || load.Off()+4 != call.Off() || off < 7 ||
		off+2 > len(code) || string(code[off-7:off-4]) != "\x48\x8b\x05" || string(code[off:off+2]) != "\xff\xd0" {
		return false
	}
	imported := ldr.SymName(load.Sym())
	switch ldr.SymName(s) {
	case "runtime.wintls":
		return imported == "runtime._TlsAlloc"
	case "runtime.nogcExitCode":
		return imported == "runtime._ExitProcess"
	case "runtime.nogcWindowsWrite":
		return imported == "runtime._GetStdHandle" || imported == "runtime._WriteFile"
	}
	return false
}

// checkProcessHeap is independent of the standalone allowlist. It must
// reject an ordinary runtime linked with barriers disabled and the reverse
// mismatch caused by passing a goexperiment build tag by hand.
func (d *deadcodePass) checkProcessHeap() {
	live := func(name string) bool {
		s := d.ldr.Lookup("runtime."+name, abiInternalVer)
		return s != 0 && d.ldr.AttrReachable(s)
	}
	if live("initProcessHeap") != buildcfg.Experiment.ProcessHeap {
		Exitf("processheap: runtime and linker experiment mismatch")
	}
	if !buildcfg.Experiment.ProcessHeap {
		return
	}
	if d.ctxt.BuildMode != BuildModeExe || !d.ctxt.IsInternal() || iscgo || d.dynlink {
		Exitf("processheap: require an internally linked executable without cgo")
	}
	for _, name := range []string{"gcenable", "forcegchelper", "gcBgMarkStartWorkers", "gcBgMarkWorker", "gcMarkDone", "gcMarkTermination", "bgsweep", "sweepone"} {
		if live(name) {
			Exitf("processheap: collector entry point runtime.%s reachable", name)
		}
	}
}
