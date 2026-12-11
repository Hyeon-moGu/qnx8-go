// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

#include "textflag.h"

// ClockCycles reads the virtual counter, as ClockCycles does in
// aarch64/neutrino.h: an ISB, so that the read happens in program order,
// then CNTVCT_EL0.
TEXT ·ClockCycles(SB),NOSPLIT,$0-8
	ISB	$15
	MRS	CNTVCT_EL0, R0
	MOVD	R0, ret+0(FP)
	RET

// The trampolines of the timer, clock, memory-locking and dlsym functions
// (timer_qnx.go), passed to callHelper as Call.Fn like those of
// asm_qnx_arm64.s.

TEXT libc_timer_create_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_timer_create(SB)
GLOBL	·libc_timer_create_trampoline_addr(SB), RODATA, $8
DATA	·libc_timer_create_trampoline_addr(SB)/8, $libc_timer_create_trampoline<>(SB)

TEXT libc_timer_delete_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_timer_delete(SB)
GLOBL	·libc_timer_delete_trampoline_addr(SB), RODATA, $8
DATA	·libc_timer_delete_trampoline_addr(SB)/8, $libc_timer_delete_trampoline<>(SB)

TEXT libc_timer_settime_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_timer_settime(SB)
GLOBL	·libc_timer_settime_trampoline_addr(SB), RODATA, $8
DATA	·libc_timer_settime_trampoline_addr(SB)/8, $libc_timer_settime_trampoline<>(SB)

TEXT libc_timer_gettime_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_timer_gettime(SB)
GLOBL	·libc_timer_gettime_trampoline_addr(SB), RODATA, $8
DATA	·libc_timer_gettime_trampoline_addr(SB)/8, $libc_timer_gettime_trampoline<>(SB)

TEXT libc_timer_getoverrun_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_timer_getoverrun(SB)
GLOBL	·libc_timer_getoverrun_trampoline_addr(SB), RODATA, $8
DATA	·libc_timer_getoverrun_trampoline_addr(SB)/8, $libc_timer_getoverrun_trampoline<>(SB)

TEXT libc_TimerInfo_r_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_TimerInfo_r(SB)
GLOBL	·libc_TimerInfo_r_trampoline_addr(SB), RODATA, $8
DATA	·libc_TimerInfo_r_trampoline_addr(SB)/8, $libc_TimerInfo_r_trampoline<>(SB)

TEXT libc_ClockPeriod_r_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_ClockPeriod_r(SB)
GLOBL	·libc_ClockPeriod_r_trampoline_addr(SB), RODATA, $8
DATA	·libc_ClockPeriod_r_trampoline_addr(SB)/8, $libc_ClockPeriod_r_trampoline<>(SB)

TEXT libc_clock_gettime_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_clock_gettime(SB)
GLOBL	·libc_clock_gettime_trampoline_addr(SB), RODATA, $8
DATA	·libc_clock_gettime_trampoline_addr(SB)/8, $libc_clock_gettime_trampoline<>(SB)

TEXT libc_clock_getres_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_clock_getres(SB)
GLOBL	·libc_clock_getres_trampoline_addr(SB), RODATA, $8
DATA	·libc_clock_getres_trampoline_addr(SB)/8, $libc_clock_getres_trampoline<>(SB)

TEXT libc_mlockall_r_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_mlockall_r(SB)
GLOBL	·libc_mlockall_r_trampoline_addr(SB), RODATA, $8
DATA	·libc_mlockall_r_trampoline_addr(SB)/8, $libc_mlockall_r_trampoline<>(SB)

TEXT libc_munlockall_r_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_munlockall_r(SB)
GLOBL	·libc_munlockall_r_trampoline_addr(SB), RODATA, $8
DATA	·libc_munlockall_r_trampoline_addr(SB)/8, $libc_munlockall_r_trampoline<>(SB)

TEXT libc_dlsym_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_dlsym(SB)
GLOBL	·libc_dlsym_trampoline_addr(SB), RODATA, $8
DATA	·libc_dlsym_trampoline_addr(SB)/8, $libc_dlsym_trampoline<>(SB)
