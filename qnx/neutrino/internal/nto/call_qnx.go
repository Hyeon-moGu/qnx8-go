// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

// Package nto is the C-library layer under packages neutrino,
// neutrino/resmgr, neutrino/sched and neutrino/slog2. It is internal. Its
// functions take raw numbers and pointers and return the C results
// undecoded.
//
// # How a call reaches the C library
//
// The package does not use cgo, so that the module stays pure Go. A
// program that uses it builds with CGO_ENABLED=0 and needs no C compiler,
// neither on the build host nor on the target. Every C function is reached
// through an assembly trampoline, as golang.org/x/sys/unix does on darwin
// and openbsd. The trampoline is a JMP to a symbol bound with
// //go:cgo_import_dynamic. The call goes through the runtime's entry point
// for package syscall, here syscall.syscall6X, pulled in with
// //go:linkname. The runtime pushes that symbol itself
// (runtime/sys_qnx.go), so no change to the standard library is needed.
// syscall6X is the blocking entry point. It calls entersyscall before the
// C function runs, so a thread blocked in MsgReceive or MsgSend gives up
// its P and the scheduler runs other goroutines meanwhile.
//
// syscall6X does not call the C function directly. It calls callHelper
// (asm_qnx_$GOARCH.s), a function with the C calling convention that
// takes a *Call. On the system stack, after entersyscall, the helper
// optionally blocks signals and optionally arms TimerTimeout. It then
// calls the C function with up to eight arguments, reads errno and
// restores the signal mask. Doing this in one C-level call matters on
// QNX 8.0:
//
//   - TimerTimeout applies to the next kernel call the thread makes, even
//     one that does not block. With a ClockTime call between TimerTimeout
//     and MsgReceive, the receive never times out
//     (qnx/tests/neutrino/facts.c, "timeout-consumed"). The runtime may
//     make kernel calls on the same thread between two separate Go calls.
//     For example, entersyscall wakes sysmon with a semaphore post. So the
//     timeout must be armed after entersyscall.
//   - QNX has no SA_RESTART. An EINTR from MsgSend can leave it unknown
//     whether the server has the message (see "Blocking, signals and
//     threads" in the documentation of package neutrino). Blocking
//     signals for the duration of the call makes such an EINTR impossible.
//
// Every argument slot of Call has an integer part and a pointer part, and
// the helper passes their sum. Pointer arguments are thus held in
// unsafe.Pointer fields. The garbage collector keeps their targets alive,
// and the stack copier adjusts them if the goroutine stack moves before
// the call. The Call itself is passed as a uintptr converted in the call
// expression of a function without a Go body. This keeps it alive and in
// place until the call returns.
package nto

import (
	"syscall"
	"unsafe"
)

// syscall6X is the runtime's blocking C-call entry point for package
// syscall (runtime/sys_qnx.go). It returns the 64-bit result of fn.
//
//go:linkname syscall6X syscall.syscall6X
func syscall6X(fn, a1, a2, a3, a4, a5, a6 uintptr) (r1, r2, err uintptr)

// Call is the argument block of callHelper. The layout is private to this
// package and its assembly, which reads it through go_asm.h.
type Call struct {
	Fn     uintptr
	Args   [8]uintptr
	Ptrs   [8]unsafe.Pointer
	Mask   *Sigset // if not nil, signals in *Mask are blocked during the call
	TFlags uintptr // if not 0, TimerTimeout(CLOCK_MONOTONIC, TFlags, NULL, &NTime, NULL) first
	NTime  uint64  // relative timeout in nanoseconds
	Errno  int32   // errno after the call (meaningful only if the function failed)
	_      int32
	Old    Sigset // the signal mask saved by the helper
}

// Do runs c and returns the C function's result.
func (c *Call) Do() uintptr {
	r1, _, _ := syscall6X(callHelperAddr, uintptr(unsafe.Pointer(c)), 0, 0, 0, 0, 0)
	return r1
}

// Set by asm_qnx_$GOARCH.s.
var callHelperAddr uintptr

// BlockSignals is the set the helper blocks for calls that must not be
// interrupted. It holds every signal except the synchronous ones, which
// cannot be deferred meaningfully. It is filled in by init and never
// changed.
var BlockSignals Sigset

func init() {
	c := Call{Fn: libc_sigfillset_trampoline_addr}
	c.Ptrs[0] = unsafe.Pointer(&BlockSignals)
	c.Do()
	for _, s := range []syscall.Signal{syscall.SIGSEGV, syscall.SIGBUS, syscall.SIGFPE, syscall.SIGILL, syscall.SIGTRAP} {
		c = Call{Fn: libc_sigdelset_trampoline_addr}
		c.Ptrs[0] = unsafe.Pointer(&BlockSignals)
		c.Args[1] = uintptr(s)
		c.Do()
	}
}

// Bytes returns the address of the first byte of b, or nil if b is empty.
func Bytes(b []byte) unsafe.Pointer {
	if len(b) == 0 {
		return nil
	}
	return unsafe.Pointer(&b[0])
}

// CString returns a NUL-terminated copy of s, or EINVAL if s contains NUL.
func CString(s string) (*byte, error) {
	p, err := syscall.BytePtrFromString(s)
	if err != nil {
		return nil, syscall.EINVAL
	}
	return p, nil
}

// The C functions used by packages neutrino, resmgr and sched are all in
// libc.so.6. Those of package slog2 are in libslog2.so.1 (slog2_qnx.go).
// scripts/gen-neutrino.sh checks both. The _r forms of the kernel calls
// return an error number on failure and leave errno alone. Most return
// -errno (facts.c, "r-convention"). ThreadCtl_r returns +errno
// (TestThreadCtlErrno).

//go:cgo_import_dynamic libc_ChannelCreate_r ChannelCreate_r "libc.so.6"
//go:cgo_import_dynamic libc_ChannelDestroy_r ChannelDestroy_r "libc.so.6"
//go:cgo_import_dynamic libc_ConnectAttach_r ConnectAttach_r "libc.so.6"
//go:cgo_import_dynamic libc_ConnectDetach_r ConnectDetach_r "libc.so.6"
//go:cgo_import_dynamic libc_MsgSend_r MsgSend_r "libc.so.6"
//go:cgo_import_dynamic libc_MsgReceive_r MsgReceive_r "libc.so.6"
//go:cgo_import_dynamic libc_MsgReceivePulse_r MsgReceivePulse_r "libc.so.6"
//go:cgo_import_dynamic libc_MsgReply_r MsgReply_r "libc.so.6"
//go:cgo_import_dynamic libc_MsgError_r MsgError_r "libc.so.6"
//go:cgo_import_dynamic libc_MsgRead_r MsgRead_r "libc.so.6"
//go:cgo_import_dynamic libc_MsgWrite_r MsgWrite_r "libc.so.6"
//go:cgo_import_dynamic libc_MsgSendPulse_r MsgSendPulse_r "libc.so.6"
//go:cgo_import_dynamic libc_MsgInfo_r MsgInfo_r "libc.so.6"
//go:cgo_import_dynamic libc_MsgSendv_r MsgSendv_r "libc.so.6"
//go:cgo_import_dynamic libc_MsgReplyv_r MsgReplyv_r "libc.so.6"
//go:cgo_import_dynamic libc_MsgReadv_r MsgReadv_r "libc.so.6"
//go:cgo_import_dynamic libc_MsgWritev_r MsgWritev_r "libc.so.6"
//go:cgo_import_dynamic libc_MsgDeliverEvent_r MsgDeliverEvent_r "libc.so.6"
//go:cgo_import_dynamic libc_MsgRegisterEvent_r MsgRegisterEvent_r "libc.so.6"
//go:cgo_import_dynamic libc_MsgUnregisterEvent_r MsgUnregisterEvent_r "libc.so.6"
//go:cgo_import_dynamic libc_TimerTimeout TimerTimeout "libc.so.6"
//go:cgo_import_dynamic libc_name_attach name_attach "libc.so.6"
//go:cgo_import_dynamic libc_name_detach name_detach "libc.so.6"
//go:cgo_import_dynamic libc_name_open name_open "libc.so.6"
//go:cgo_import_dynamic libc_name_close name_close "libc.so.6"
//go:cgo_import_dynamic libc_pathmgr_link pathmgr_link "libc.so.6"
//go:cgo_import_dynamic libc_close close "libc.so.6"
//go:cgo_import_dynamic libc_memcpy memcpy "libc.so.6"
//go:cgo_import_dynamic libc_sigfillset sigfillset "libc.so.6"
//go:cgo_import_dynamic libc_sigdelset sigdelset "libc.so.6"
//go:cgo_import_dynamic libc_pthread_sigmask pthread_sigmask "libc.so.6"
//go:cgo_import_dynamic libc_pthread_self pthread_self "libc.so.6"
//go:cgo_import_dynamic libc_pthread_kill pthread_kill "libc.so.6"
//go:cgo_import_dynamic libc_SchedGet_r SchedGet_r "libc.so.6"
//go:cgo_import_dynamic libc_SchedSet_r SchedSet_r "libc.so.6"
//go:cgo_import_dynamic libc_ConnectClientInfo_r ConnectClientInfo_r "libc.so.6"
//go:cgo_import_dynamic libc_ConnectClientInfoAble ConnectClientInfoAble "libc.so.6"
//go:cgo_import_dynamic libc_ConnectDupFd_r ConnectDupFd_r "libc.so.6"
//go:cgo_import_dynamic libc_procmgr_ability_lookup procmgr_ability_lookup "libc.so.6"
//go:cgo_import_dynamic libc_ThreadCtl_r ThreadCtl_r "libc.so.6"
//go:cgo_import_dynamic libc_SchedGetCpuNum SchedGetCpuNum "libc.so.6"
//go:cgo_import_dynamic libc_sched_get_priority_min sched_get_priority_min "libc.so.6"
//go:cgo_import_dynamic libc_sched_get_priority_max sched_get_priority_max "libc.so.6"
//go:cgo_import_dynamic libc_sysconf sysconf "libc.so.6"
//go:cgo_import_dynamic libc_devctl devctl "libc.so.6"
//go:cgo_import_dynamic libc_devctlv devctlv "libc.so.6"
//go:cgo_import_dynamic libc_errno __get_errno_ptr "libc.so.6"

// Trampoline addresses, set by asm_qnx_$GOARCH.s.
var (
	libc_ChannelCreate_r_trampoline_addr        uintptr
	libc_ChannelDestroy_r_trampoline_addr       uintptr
	libc_ConnectAttach_r_trampoline_addr        uintptr
	libc_ConnectDetach_r_trampoline_addr        uintptr
	libc_MsgSend_r_trampoline_addr              uintptr
	libc_MsgReceive_r_trampoline_addr           uintptr
	libc_MsgReceivePulse_r_trampoline_addr      uintptr
	libc_MsgReply_r_trampoline_addr             uintptr
	libc_MsgError_r_trampoline_addr             uintptr
	libc_MsgRead_r_trampoline_addr              uintptr
	libc_MsgWrite_r_trampoline_addr             uintptr
	libc_MsgSendPulse_r_trampoline_addr         uintptr
	libc_MsgInfo_r_trampoline_addr              uintptr
	libc_MsgSendv_r_trampoline_addr             uintptr
	libc_MsgReplyv_r_trampoline_addr            uintptr
	libc_MsgReadv_r_trampoline_addr             uintptr
	libc_MsgWritev_r_trampoline_addr            uintptr
	libc_MsgDeliverEvent_r_trampoline_addr      uintptr
	libc_MsgRegisterEvent_r_trampoline_addr     uintptr
	libc_MsgUnregisterEvent_r_trampoline_addr   uintptr
	libc_name_attach_trampoline_addr            uintptr
	libc_name_detach_trampoline_addr            uintptr
	libc_name_open_trampoline_addr              uintptr
	libc_name_close_trampoline_addr             uintptr
	libc_pathmgr_link_trampoline_addr           uintptr
	libc_close_trampoline_addr                  uintptr
	libc_memcpy_trampoline_addr                 uintptr
	libc_sigfillset_trampoline_addr             uintptr
	libc_sigdelset_trampoline_addr              uintptr
	libc_pthread_self_trampoline_addr           uintptr
	libc_pthread_kill_trampoline_addr           uintptr
	libc_SchedGet_r_trampoline_addr             uintptr
	libc_SchedSet_r_trampoline_addr             uintptr
	libc_ConnectClientInfo_r_trampoline_addr    uintptr
	libc_ConnectClientInfoAble_trampoline_addr  uintptr
	libc_ConnectDupFd_r_trampoline_addr         uintptr
	libc_procmgr_ability_lookup_trampoline_addr uintptr
	libc_ThreadCtl_r_trampoline_addr            uintptr
	libc_SchedGetCpuNum_trampoline_addr         uintptr
	libc_sched_get_priority_min_trampoline_addr uintptr
	libc_sched_get_priority_max_trampoline_addr uintptr
	libc_sysconf_trampoline_addr                uintptr
	libc_devctl_trampoline_addr                 uintptr
	libc_devctlv_trampoline_addr                uintptr
)
