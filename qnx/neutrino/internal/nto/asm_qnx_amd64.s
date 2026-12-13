// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

#include "textflag.h"
#include "go_asm.h"

// callHelper(c *Call) is called by runtime·syscall6X on the system stack
// with the C calling convention (System V AMD64), so DI holds c. See
// call_qnx.go. It returns the result of c.Fn in AX.
//
// The frame starts with BP and BX, which are callee-saved and pushed
// first. Then 24 bytes hold the seventh and eighth C argument at 0(SP)
// and 8(SP), and the result at 16(SP). On entry SP is 8 mod 16, so every
// CALL below is made with SP 16-byte aligned, as the ABI requires.
TEXT callHelper<>(SB),NOSPLIT|NOFRAME,$0
	PUSHQ	BP
	MOVQ	SP, BP
	PUSHQ	BX
	SUBQ	$24, SP
	MOVQ	DI, BX

	// pthread_sigmask(SIG_BLOCK, c.Mask, &c.Old)
	MOVQ	Call_Mask(BX), SI
	TESTQ	SI, SI
	JZ	nomask
	MOVL	$const_SIG_BLOCK, DI
	LEAQ	Call_Old(BX), DX
	XORL	AX, AX // AL=0, no vector registers for a variadic call
	CALL	libc_pthread_sigmask(SB)
nomask:
	// TimerTimeout(CLOCK_MONOTONIC, c.TFlags, NULL, &c.NTime, NULL)
	MOVQ	Call_TFlags(BX), SI
	TESTQ	SI, SI
	JZ	notimeout
	MOVL	$const_CLOCK_MONOTONIC, DI
	XORL	DX, DX
	LEAQ	Call_NTime(BX), CX
	XORL	R8, R8
	XORL	AX, AX // AL=0, as above
	CALL	libc_TimerTimeout(SB)
notimeout:
	// c.Fn(c.Args[i] + c.Ptrs[i], i = 0..7)
	MOVQ	(Call_Args+6*8)(BX), AX
	ADDQ	(Call_Ptrs+6*8)(BX), AX
	MOVQ	AX, 0(SP)
	MOVQ	(Call_Args+7*8)(BX), AX
	ADDQ	(Call_Ptrs+7*8)(BX), AX
	MOVQ	AX, 8(SP)
	MOVQ	(Call_Args+0*8)(BX), DI
	ADDQ	(Call_Ptrs+0*8)(BX), DI
	MOVQ	(Call_Args+1*8)(BX), SI
	ADDQ	(Call_Ptrs+1*8)(BX), SI
	MOVQ	(Call_Args+2*8)(BX), DX
	ADDQ	(Call_Ptrs+2*8)(BX), DX
	MOVQ	(Call_Args+3*8)(BX), CX
	ADDQ	(Call_Ptrs+3*8)(BX), CX
	MOVQ	(Call_Args+4*8)(BX), R8
	ADDQ	(Call_Ptrs+4*8)(BX), R8
	MOVQ	(Call_Args+5*8)(BX), R9
	ADDQ	(Call_Ptrs+5*8)(BX), R9
	MOVQ	Call_Fn(BX), R11
	XORL	AX, AX // AL=0, as above
	CALL	R11
	MOVQ	AX, 16(SP)

	// c.Errno = errno
	CALL	libc_errno(SB)
	MOVL	(AX), AX
	MOVL	AX, Call_Errno(BX)

	// pthread_sigmask(SIG_SETMASK, &c.Old, NULL)
	MOVQ	Call_Mask(BX), SI
	TESTQ	SI, SI
	JZ	done
	MOVL	$const_SIG_SETMASK, DI
	LEAQ	Call_Old(BX), SI
	XORL	DX, DX
	XORL	AX, AX // AL=0, as above
	CALL	libc_pthread_sigmask(SB)
done:
	MOVQ	16(SP), AX
	ADDQ	$24, SP
	POPQ	BX
	POPQ	BP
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
