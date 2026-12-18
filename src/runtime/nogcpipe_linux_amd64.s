// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build goexperiment.nogc

#include "textflag.h"
#include "go_asm.h"
#include "go_tls.h"

// A cooperative yield is an ordinary Go call boundary. The return PC
// stays on the suspended stack. Save its SP and frame pointer together.
// Restore both Go's dedicated g register and the ABI0 TLS slot.
TEXT runtime·nogcSwitch(SB),NOSPLIT|NOFRAME,$0-8
	MOVQ	to+0(FP), AX
	get_tls(CX)
	MOVQ	g(CX), DX
	MOVQ	SP, (g_sched+gobuf_sp)(DX)
	MOVQ	BP, (g_sched+gobuf_bp)(DX)
	MOVQ	AX, g(CX)
	MOVQ	AX, R14
	MOVQ	g_m(AX), BX
	MOVQ	AX, m_curg(BX)
	MOVQ	(g_sched+gobuf_sp)(AX), DX
	TESTQ	DX, DX
	JEQ	first
	MOVQ	(g_sched+gobuf_bp)(AX), BP
	MOVQ	DX, SP
	RET
first:
	MOVQ	(g_stack+stack_hi)(AX), SP
	ANDQ	$~15, SP
	XORQ	BP, BP
	CALL	runtime·nogcRunWorker<ABIInternal>(SB)
	INT	$3
