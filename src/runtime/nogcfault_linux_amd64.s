// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.nogc

#include "textflag.h"

// Linux x86-64 kernel ABI. This target has no scheduler or signal goroutine.
// Pin a separate stack so even a fault near the stack guard can be reported.
GLOBL runtime·nogcSignalStack(SB), NOPTR, $65536

TEXT runtime·nogcInstallSignals(SB),NOSPLIT,$32-0
	LEAQ	runtime·nogcSignalStack(SB), AX
	MOVQ	AX, 0(SP)
	MOVQ	$0, 8(SP)
	MOVQ	$65536, 16(SP)
	MOVQ	SP, DI
	XORL	SI, SI
	MOVL	$131, AX // sigaltstack
	SYSCALL
	TESTQ	AX, AX
	JNE	failed

	LEAQ	runtime·nogcFault(SB), AX
	MOVQ	AX, 0(SP)
	MOVQ	$0x0c000000, 8(SP) // SA_ONSTACK | SA_RESTORER
	LEAQ	runtime·sigreturn__sigaction(SB), AX
	MOVQ	AX, 16(SP)
	MOVQ	$-1, 24(SP) // block other signals during the fatal diagnostic
	MOVL	$0x4c8, R8 // SIGILL, SIGBUS, SIGFPE, SIGSEGV
install:
	BSFQ	R8, DI
	BTRQ	DI, R8
	INCQ	DI
	MOVQ	SP, SI
	XORL	DX, DX
	MOVL	$8, R10
	MOVL	$13, AX // rt_sigaction
	SYSCALL
	TESTQ	AX, AX
	JNE	failed
	TESTQ	R8, R8
	JNE	install

	// An exec can inherit a blocked signal mask.
	MOVQ	$0x4c8, 0(SP)
	MOVL	$1, DI // SIG_UNBLOCK
	MOVQ	SP, SI
	XORL	DX, DX
	MOVL	$8, R10
	MOVL	$14, AX // rt_sigprocmask
	SYSCALL
	TESTQ	AX, AX
	JNE	failed
	RET
failed:
	MOVL	$72, DI
	MOVL	$231, AX // exit_group
	SYSCALL
	HLT

// No Go calls, allocation, locks, stack unwinding or return to the fault.
TEXT runtime·nogcFault(SB),NOSPLIT|NOFRAME,$0
	LEAL	128(DI), R8
	LEAQ	segv<>(SB), SI
	MOVL	$14, DX
	CMPL	DI, $11
	JE	write
	MOVL	$13, DX
	LEAQ	bus<>(SB), SI
	CMPL	DI, $7
	JE	write
	LEAQ	fpe<>(SB), SI
	CMPL	DI, $8
	JE	write
	LEAQ	ill<>(SB), SI
write:
	MOVL	$2, DI
	MOVL	$1, AX // write
	SYSCALL
	MOVL	R8, DI
	MOVL	$231, AX // exit_group
	SYSCALL
	HLT

DATA segv<>+0(SB)/8, $"nogc: SI"
DATA segv<>+8(SB)/6, $"GSEGV\n"
GLOBL segv<>(SB), RODATA, $14
DATA bus<>+0(SB)/8, $"nogc: SI"
DATA bus<>+8(SB)/5, $"GBUS\n"
GLOBL bus<>(SB), RODATA, $13
DATA fpe<>+0(SB)/8, $"nogc: SI"
DATA fpe<>+8(SB)/5, $"GFPE\n"
GLOBL fpe<>(SB), RODATA, $13
DATA ill<>+0(SB)/8, $"nogc: SI"
DATA ill<>+8(SB)/5, $"GILL\n"
GLOBL ill<>(SB), RODATA, $13
