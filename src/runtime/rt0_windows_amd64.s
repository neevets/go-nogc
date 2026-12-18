// Copyright 2011 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

#include "go_asm.h"
#include "go_tls.h"
#include "textflag.h"

#ifdef GOEXPERIMENT_nogc
// Stay on the initial OS stack for all Win64 calls. Use a conservative
// 64 KiB window with a 16 KiB reserve for system calls and the exit path.
TEXT _rt0_amd64_windows(SB),NOSPLIT,$-8
	ANDQ	$~15, SP
	XORQ	BP, BP
	CLD
	CALL	runtime·wintls(SB)
	LEAQ	runtime·m0+m_tls(SB), DI
	CALL	runtime·settls(SB)
	get_tls(BX)
	LEAQ	runtime·g0(SB), R14
	MOVQ	R14, g(BX)
	LEAQ	runtime·m0(SB), AX
	MOVQ	R14, m_g0(AX)
	MOVQ	R14, m_curg(AX)
	MOVQ	AX, g_m(R14)
	LEAQ	-65536(SP), CX
	MOVQ	CX, (g_stack+stack_lo)(R14)
	MOVQ	SP, (g_stack+stack_hi)(R14)
	ADDQ	$16384, CX
	MOVQ	CX, g_stackguard0(R14)
	MOVQ	CX, g_stackguard1(R14)
	PXOR	X15, X15
	CALL	runtime·schedinit<ABIInternal>(SB)
	CALL	runtime·main<ABIInternal>(SB)
	INT	$3

TEXT runtime·nogcWindowsExit(SB),NOSPLIT|NOFRAME,$0-4
	MOVL	code+0(FP), CX
	JMP	runtime·nogcExitCode(SB)

TEXT runtime·nogcExitCode(SB),NOSPLIT|NOFRAME,$0
	ANDQ	$~15, SP
	SUBQ	$32, SP
	MOVQ	runtime·_ExitProcess(SB), AX
	CALL	AX
	INT	$3

// Keep the Win64 home area and fifth parameter below our saved SP.
// GetStdHandle and WriteFile work for both the console and redirection.
TEXT runtime·nogcWindowsWrite(SB),NOSPLIT|NOFRAME,$0-20
	MOVQ	buf+0(FP), DX
	MOVL	n+8(FP), R8
	MOVQ	SP, AX
	ANDQ	$~15, SP
	SUBQ	$80, SP
	MOVQ	AX, 48(SP)
	MOVQ	DX, 56(SP)
	MOVL	R8, 64(SP)
	MOVL	$-12, CX // STD_ERROR_HANDLE, as used by println
	MOVQ	runtime·_GetStdHandle(SB), AX
	CALL	AX
	MOVQ	AX, CX
	MOVQ	56(SP), DX
	MOVL	64(SP), R8
	LEAQ	40(SP), R9
	MOVQ	$0, 32(SP)
	MOVQ	runtime·_WriteFile(SB), AX
	CALL	AX
	TESTL	AX, AX
	JE	failed
	MOVL	40(SP), AX
	JMP	done
failed:
	MOVL	$-1, AX
done:
	MOVQ	48(SP), SP
	MOVL	AX, ret+16(FP)
	RET
#else
TEXT _rt0_amd64_windows(SB),NOSPLIT,$0
	JMP	_rt0_amd64(SB)
#endif

// When building with -buildmode=(c-shared or c-archive), this
// symbol is called.
TEXT _rt0_amd64_windows_lib(SB),NOSPLIT,$0
	JMP	_rt0_amd64_lib(SB)
