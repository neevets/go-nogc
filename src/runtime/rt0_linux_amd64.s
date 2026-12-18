// Copyright 2009 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

#include "textflag.h"
#ifdef GOEXPERIMENT_nogc
#include "go_asm.h"
#include "go_tls.h"

// Single fixed stack, never scanned or moved. Leave 4 KiB below the
// guard for NOSPLIT calls. No scheduler or cgo initialization.
GLOBL runtime·nogcStack(SB), NOPTR, $1048576
#endif

TEXT _rt0_amd64_linux(SB),NOSPLIT,$-8
#ifdef GOEXPERIMENT_nogc
	LEAQ	runtime·nogcStack+1048576(SB), SP
	ANDQ	$~15, SP
	XORQ	BP, BP
	CLD
	LEAQ	runtime·m0+m_tls(SB), DI
	CALL	runtime·settls(SB)
	get_tls(BX)
	LEAQ	runtime·g0(SB), R14
	MOVQ	R14, g(BX)
	LEAQ	runtime·m0(SB), AX
	MOVQ	R14, m_g0(AX)
	MOVQ	R14, m_curg(AX)
	MOVQ	AX, g_m(R14)
	LEAQ	runtime·nogcStack(SB), CX
	MOVQ	CX, (g_stack+stack_lo)(R14)
	MOVQ	SP, (g_stack+stack_hi)(R14)
	ADDQ	$4096, CX
	MOVQ	CX, g_stackguard0(R14)
	MOVQ	CX, g_stackguard1(R14)
	PXOR	X15, X15
	CALL	runtime·nogcInstallSignals(SB)
	CALL	runtime·schedinit<ABIInternal>(SB)
	CALL	runtime·main<ABIInternal>(SB)
	INT	$3
#else
	JMP	_rt0_amd64(SB)
#endif

TEXT _rt0_amd64_linux_lib(SB),NOSPLIT,$0
	JMP	_rt0_amd64_lib(SB)
