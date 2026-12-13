// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

#include "textflag.h"
#include "go_asm.h"

// callHelper(c *Call) is called by runtime·syscall6X on the system stack
// with the C calling convention (AAPCS64), so R0 holds c. See
// call_qnx.go. It returns the result of c.Fn in R0.
//
// The frame is 32 bytes, which keeps RSP 16-byte aligned. It holds FP
// and LR at 0(RSP), R19 at 16(RSP) and the result at 24(RSP). R19 is
// callee-saved, and it holds c across the calls.
TEXT callHelper<>(SB),NOSPLIT|NOFRAME,$0
	SUB	$32, RSP
	STP	(R29, R30), (RSP)
	MOVD	R19, 16(RSP)
	MOVD	RSP, R29
	MOVD	R0, R19

	// pthread_sigmask(SIG_BLOCK, c.Mask, &c.Old)
	MOVD	Call_Mask(R19), R1
	CBZ	R1, nomask
	MOVD	$const_SIG_BLOCK, R0
	ADD	$Call_Old, R19, R2
	CALL	libc_pthread_sigmask(SB)
nomask:
	// TimerTimeout(CLOCK_MONOTONIC, c.TFlags, NULL, &c.NTime, NULL)
	MOVD	Call_TFlags(R19), R1
	CBZ	R1, notimeout
	MOVD	$const_CLOCK_MONOTONIC, R0
	MOVD	ZR, R2
	ADD	$Call_NTime, R19, R3
	MOVD	ZR, R4
	CALL	libc_TimerTimeout(SB)
notimeout:
	// c.Fn(c.Args[i] + c.Ptrs[i], i = 0..7)
	MOVD	(Call_Args+0*8)(R19), R0
	MOVD	(Call_Ptrs+0*8)(R19), R8
	ADD	R8, R0
	MOVD	(Call_Args+1*8)(R19), R1
	MOVD	(Call_Ptrs+1*8)(R19), R8
	ADD	R8, R1
	MOVD	(Call_Args+2*8)(R19), R2
	MOVD	(Call_Ptrs+2*8)(R19), R8
	ADD	R8, R2
	MOVD	(Call_Args+3*8)(R19), R3
	MOVD	(Call_Ptrs+3*8)(R19), R8
	ADD	R8, R3
	MOVD	(Call_Args+4*8)(R19), R4
	MOVD	(Call_Ptrs+4*8)(R19), R8
	ADD	R8, R4
	MOVD	(Call_Args+5*8)(R19), R5
	MOVD	(Call_Ptrs+5*8)(R19), R8
	ADD	R8, R5
	MOVD	(Call_Args+6*8)(R19), R6
	MOVD	(Call_Ptrs+6*8)(R19), R8
	ADD	R8, R6
	MOVD	(Call_Args+7*8)(R19), R7
	MOVD	(Call_Ptrs+7*8)(R19), R8
	ADD	R8, R7
	MOVD	Call_Fn(R19), R9
	CALL	R9
	MOVD	R0, 24(RSP)

	// c.Errno = errno
	CALL	libc_errno(SB)
	MOVW	(R0), R0
	MOVW	R0, Call_Errno(R19)

	// pthread_sigmask(SIG_SETMASK, &c.Old, NULL)
	MOVD	Call_Mask(R19), R1
	CBZ	R1, done
	MOVD	$const_SIG_SETMASK, R0
	ADD	$Call_Old, R19, R1
	MOVD	ZR, R2
	CALL	libc_pthread_sigmask(SB)
done:
	MOVD	24(RSP), R0
	MOVD	16(RSP), R19
	LDP	(RSP), (R29, R30)
	ADD	$32, RSP
	RET

GLOBL	·callHelperAddr(SB), RODATA, $8
DATA	·callHelperAddr(SB)/8, $callHelper<>(SB)

// The address of each trampoline below is stored in
// libc_NAME_trampoline_addr (call_qnx.go) and passed to callHelper as
// Call.Fn.

TEXT libc_ChannelCreate_r_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_ChannelCreate_r(SB)
GLOBL	·libc_ChannelCreate_r_trampoline_addr(SB), RODATA, $8
DATA	·libc_ChannelCreate_r_trampoline_addr(SB)/8, $libc_ChannelCreate_r_trampoline<>(SB)

TEXT libc_ChannelDestroy_r_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_ChannelDestroy_r(SB)
GLOBL	·libc_ChannelDestroy_r_trampoline_addr(SB), RODATA, $8
DATA	·libc_ChannelDestroy_r_trampoline_addr(SB)/8, $libc_ChannelDestroy_r_trampoline<>(SB)

TEXT libc_ConnectAttach_r_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_ConnectAttach_r(SB)
GLOBL	·libc_ConnectAttach_r_trampoline_addr(SB), RODATA, $8
DATA	·libc_ConnectAttach_r_trampoline_addr(SB)/8, $libc_ConnectAttach_r_trampoline<>(SB)

TEXT libc_ConnectDetach_r_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_ConnectDetach_r(SB)
GLOBL	·libc_ConnectDetach_r_trampoline_addr(SB), RODATA, $8
DATA	·libc_ConnectDetach_r_trampoline_addr(SB)/8, $libc_ConnectDetach_r_trampoline<>(SB)

TEXT libc_MsgSend_r_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_MsgSend_r(SB)
GLOBL	·libc_MsgSend_r_trampoline_addr(SB), RODATA, $8
DATA	·libc_MsgSend_r_trampoline_addr(SB)/8, $libc_MsgSend_r_trampoline<>(SB)

TEXT libc_MsgReceive_r_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_MsgReceive_r(SB)
GLOBL	·libc_MsgReceive_r_trampoline_addr(SB), RODATA, $8
DATA	·libc_MsgReceive_r_trampoline_addr(SB)/8, $libc_MsgReceive_r_trampoline<>(SB)

TEXT libc_MsgReceivePulse_r_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_MsgReceivePulse_r(SB)
GLOBL	·libc_MsgReceivePulse_r_trampoline_addr(SB), RODATA, $8
DATA	·libc_MsgReceivePulse_r_trampoline_addr(SB)/8, $libc_MsgReceivePulse_r_trampoline<>(SB)

TEXT libc_MsgReply_r_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_MsgReply_r(SB)
GLOBL	·libc_MsgReply_r_trampoline_addr(SB), RODATA, $8
DATA	·libc_MsgReply_r_trampoline_addr(SB)/8, $libc_MsgReply_r_trampoline<>(SB)

TEXT libc_MsgError_r_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_MsgError_r(SB)
GLOBL	·libc_MsgError_r_trampoline_addr(SB), RODATA, $8
DATA	·libc_MsgError_r_trampoline_addr(SB)/8, $libc_MsgError_r_trampoline<>(SB)

TEXT libc_MsgRead_r_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_MsgRead_r(SB)
GLOBL	·libc_MsgRead_r_trampoline_addr(SB), RODATA, $8
DATA	·libc_MsgRead_r_trampoline_addr(SB)/8, $libc_MsgRead_r_trampoline<>(SB)

TEXT libc_MsgWrite_r_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_MsgWrite_r(SB)
GLOBL	·libc_MsgWrite_r_trampoline_addr(SB), RODATA, $8
DATA	·libc_MsgWrite_r_trampoline_addr(SB)/8, $libc_MsgWrite_r_trampoline<>(SB)

TEXT libc_MsgSendPulse_r_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_MsgSendPulse_r(SB)
GLOBL	·libc_MsgSendPulse_r_trampoline_addr(SB), RODATA, $8
DATA	·libc_MsgSendPulse_r_trampoline_addr(SB)/8, $libc_MsgSendPulse_r_trampoline<>(SB)

TEXT libc_MsgInfo_r_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_MsgInfo_r(SB)
GLOBL	·libc_MsgInfo_r_trampoline_addr(SB), RODATA, $8
DATA	·libc_MsgInfo_r_trampoline_addr(SB)/8, $libc_MsgInfo_r_trampoline<>(SB)

TEXT libc_MsgSendv_r_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_MsgSendv_r(SB)
GLOBL	·libc_MsgSendv_r_trampoline_addr(SB), RODATA, $8
DATA	·libc_MsgSendv_r_trampoline_addr(SB)/8, $libc_MsgSendv_r_trampoline<>(SB)

TEXT libc_MsgReplyv_r_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_MsgReplyv_r(SB)
GLOBL	·libc_MsgReplyv_r_trampoline_addr(SB), RODATA, $8
DATA	·libc_MsgReplyv_r_trampoline_addr(SB)/8, $libc_MsgReplyv_r_trampoline<>(SB)

TEXT libc_MsgReadv_r_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_MsgReadv_r(SB)
GLOBL	·libc_MsgReadv_r_trampoline_addr(SB), RODATA, $8
DATA	·libc_MsgReadv_r_trampoline_addr(SB)/8, $libc_MsgReadv_r_trampoline<>(SB)

TEXT libc_MsgWritev_r_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_MsgWritev_r(SB)
GLOBL	·libc_MsgWritev_r_trampoline_addr(SB), RODATA, $8
DATA	·libc_MsgWritev_r_trampoline_addr(SB)/8, $libc_MsgWritev_r_trampoline<>(SB)

TEXT libc_MsgDeliverEvent_r_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_MsgDeliverEvent_r(SB)
GLOBL	·libc_MsgDeliverEvent_r_trampoline_addr(SB), RODATA, $8
DATA	·libc_MsgDeliverEvent_r_trampoline_addr(SB)/8, $libc_MsgDeliverEvent_r_trampoline<>(SB)

TEXT libc_MsgRegisterEvent_r_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_MsgRegisterEvent_r(SB)
GLOBL	·libc_MsgRegisterEvent_r_trampoline_addr(SB), RODATA, $8
DATA	·libc_MsgRegisterEvent_r_trampoline_addr(SB)/8, $libc_MsgRegisterEvent_r_trampoline<>(SB)

TEXT libc_MsgUnregisterEvent_r_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_MsgUnregisterEvent_r(SB)
GLOBL	·libc_MsgUnregisterEvent_r_trampoline_addr(SB), RODATA, $8
DATA	·libc_MsgUnregisterEvent_r_trampoline_addr(SB)/8, $libc_MsgUnregisterEvent_r_trampoline<>(SB)

TEXT libc_name_attach_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_name_attach(SB)
GLOBL	·libc_name_attach_trampoline_addr(SB), RODATA, $8
DATA	·libc_name_attach_trampoline_addr(SB)/8, $libc_name_attach_trampoline<>(SB)

TEXT libc_name_detach_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_name_detach(SB)
GLOBL	·libc_name_detach_trampoline_addr(SB), RODATA, $8
DATA	·libc_name_detach_trampoline_addr(SB)/8, $libc_name_detach_trampoline<>(SB)

TEXT libc_name_open_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_name_open(SB)
GLOBL	·libc_name_open_trampoline_addr(SB), RODATA, $8
DATA	·libc_name_open_trampoline_addr(SB)/8, $libc_name_open_trampoline<>(SB)

TEXT libc_name_close_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_name_close(SB)
GLOBL	·libc_name_close_trampoline_addr(SB), RODATA, $8
DATA	·libc_name_close_trampoline_addr(SB)/8, $libc_name_close_trampoline<>(SB)

TEXT libc_pathmgr_link_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_pathmgr_link(SB)
GLOBL	·libc_pathmgr_link_trampoline_addr(SB), RODATA, $8
DATA	·libc_pathmgr_link_trampoline_addr(SB)/8, $libc_pathmgr_link_trampoline<>(SB)

TEXT libc_close_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_close(SB)
GLOBL	·libc_close_trampoline_addr(SB), RODATA, $8
DATA	·libc_close_trampoline_addr(SB)/8, $libc_close_trampoline<>(SB)

TEXT libc_memcpy_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_memcpy(SB)
GLOBL	·libc_memcpy_trampoline_addr(SB), RODATA, $8
DATA	·libc_memcpy_trampoline_addr(SB)/8, $libc_memcpy_trampoline<>(SB)

TEXT libc_sigfillset_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_sigfillset(SB)
GLOBL	·libc_sigfillset_trampoline_addr(SB), RODATA, $8
DATA	·libc_sigfillset_trampoline_addr(SB)/8, $libc_sigfillset_trampoline<>(SB)

TEXT libc_sigdelset_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_sigdelset(SB)
GLOBL	·libc_sigdelset_trampoline_addr(SB), RODATA, $8
DATA	·libc_sigdelset_trampoline_addr(SB)/8, $libc_sigdelset_trampoline<>(SB)

TEXT libc_pthread_self_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_pthread_self(SB)
GLOBL	·libc_pthread_self_trampoline_addr(SB), RODATA, $8
DATA	·libc_pthread_self_trampoline_addr(SB)/8, $libc_pthread_self_trampoline<>(SB)

TEXT libc_pthread_kill_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_pthread_kill(SB)
GLOBL	·libc_pthread_kill_trampoline_addr(SB), RODATA, $8
DATA	·libc_pthread_kill_trampoline_addr(SB)/8, $libc_pthread_kill_trampoline<>(SB)

TEXT libc_SchedGet_r_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_SchedGet_r(SB)
GLOBL	·libc_SchedGet_r_trampoline_addr(SB), RODATA, $8
DATA	·libc_SchedGet_r_trampoline_addr(SB)/8, $libc_SchedGet_r_trampoline<>(SB)

TEXT libc_SchedSet_r_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_SchedSet_r(SB)
GLOBL	·libc_SchedSet_r_trampoline_addr(SB), RODATA, $8
DATA	·libc_SchedSet_r_trampoline_addr(SB)/8, $libc_SchedSet_r_trampoline<>(SB)

TEXT libc_ConnectClientInfo_r_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_ConnectClientInfo_r(SB)
GLOBL	·libc_ConnectClientInfo_r_trampoline_addr(SB), RODATA, $8
DATA	·libc_ConnectClientInfo_r_trampoline_addr(SB)/8, $libc_ConnectClientInfo_r_trampoline<>(SB)

TEXT libc_ConnectClientInfoAble_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_ConnectClientInfoAble(SB)
GLOBL	·libc_ConnectClientInfoAble_trampoline_addr(SB), RODATA, $8
DATA	·libc_ConnectClientInfoAble_trampoline_addr(SB)/8, $libc_ConnectClientInfoAble_trampoline<>(SB)

TEXT libc_ConnectDupFd_r_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_ConnectDupFd_r(SB)
GLOBL	·libc_ConnectDupFd_r_trampoline_addr(SB), RODATA, $8
DATA	·libc_ConnectDupFd_r_trampoline_addr(SB)/8, $libc_ConnectDupFd_r_trampoline<>(SB)

TEXT libc_procmgr_ability_lookup_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_procmgr_ability_lookup(SB)
GLOBL	·libc_procmgr_ability_lookup_trampoline_addr(SB), RODATA, $8
DATA	·libc_procmgr_ability_lookup_trampoline_addr(SB)/8, $libc_procmgr_ability_lookup_trampoline<>(SB)

TEXT libc_ThreadCtl_r_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_ThreadCtl_r(SB)
GLOBL	·libc_ThreadCtl_r_trampoline_addr(SB), RODATA, $8
DATA	·libc_ThreadCtl_r_trampoline_addr(SB)/8, $libc_ThreadCtl_r_trampoline<>(SB)

TEXT libc_SchedGetCpuNum_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_SchedGetCpuNum(SB)
GLOBL	·libc_SchedGetCpuNum_trampoline_addr(SB), RODATA, $8
DATA	·libc_SchedGetCpuNum_trampoline_addr(SB)/8, $libc_SchedGetCpuNum_trampoline<>(SB)

TEXT libc_sched_get_priority_min_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_sched_get_priority_min(SB)
GLOBL	·libc_sched_get_priority_min_trampoline_addr(SB), RODATA, $8
DATA	·libc_sched_get_priority_min_trampoline_addr(SB)/8, $libc_sched_get_priority_min_trampoline<>(SB)

TEXT libc_sched_get_priority_max_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_sched_get_priority_max(SB)
GLOBL	·libc_sched_get_priority_max_trampoline_addr(SB), RODATA, $8
DATA	·libc_sched_get_priority_max_trampoline_addr(SB)/8, $libc_sched_get_priority_max_trampoline<>(SB)

TEXT libc_sysconf_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_sysconf(SB)
GLOBL	·libc_sysconf_trampoline_addr(SB), RODATA, $8
DATA	·libc_sysconf_trampoline_addr(SB)/8, $libc_sysconf_trampoline<>(SB)

TEXT libc_devctl_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_devctl(SB)
GLOBL	·libc_devctl_trampoline_addr(SB), RODATA, $8
DATA	·libc_devctl_trampoline_addr(SB)/8, $libc_devctl_trampoline<>(SB)

TEXT libc_devctlv_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_devctlv(SB)
GLOBL	·libc_devctlv_trampoline_addr(SB), RODATA, $8
DATA	·libc_devctlv_trampoline_addr(SB)/8, $libc_devctlv_trampoline<>(SB)
