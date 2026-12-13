// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package nto

import (
	"syscall"
	"unsafe"
)

// The wrappers below decode the result of a kernel call into a value and
// an error number, 0 for success. The kernel calls are the _r forms, which
// do not use errno. The sign of the error number is not the same for all
// of them on QNX 8.0 (facts.c, "r-convention"):
//
//   - MsgReply_r and the calls that return a value return -errno. The
//     calls that return a value are ChannelCreate_r, ConnectAttach_r,
//     MsgSend_r, MsgReceive_r, MsgReceivePulse_r, MsgRead_r and
//     MsgWrite_r.
//   - ChannelDestroy_r, ConnectDetach_r, MsgError_r, MsgSendPulse_r and
//     MsgInfo_r return +errno.
//
// Functions declared in C to return int are truncated to 32 bits, because
// the upper half of the result register is not defined for them.

// val decodes the result of a call that returns a value or -errno.
func val(r int64) (int64, syscall.Errno) {
	if r < 0 {
		return r, syscall.Errno(-r)
	}
	return r, 0
}

// eok decodes the result of a call that returns EOK or an error number of
// either sign.
func eok(r int32) syscall.Errno {
	if r < 0 {
		r = -r
	}
	return syscall.Errno(r)
}

// ChannelCreate is ChannelCreate_r(flags).
func ChannelCreate(flags uint32) (int32, syscall.Errno) {
	c := Call{Fn: libc_ChannelCreate_r_trampoline_addr}
	c.Args[0] = uintptr(flags)
	v, e := val(int64(int32(c.Do())))
	return int32(v), e
}

// ChannelDestroy is ChannelDestroy_r(chid).
func ChannelDestroy(chid int32) syscall.Errno {
	c := Call{Fn: libc_ChannelDestroy_r_trampoline_addr}
	c.Args[0] = uintptr(chid)
	return eok(int32(c.Do()))
}

// ConnectAttach is ConnectAttach_r(nd, pid, chid, index, flags).
func ConnectAttach(nd uint32, pid int32, chid int32, index uint32, flags int32) (int32, syscall.Errno) {
	c := Call{Fn: libc_ConnectAttach_r_trampoline_addr}
	c.Args[0] = uintptr(nd)
	c.Args[1] = uintptr(pid)
	c.Args[2] = uintptr(chid)
	c.Args[3] = uintptr(index)
	c.Args[4] = uintptr(flags)
	v, e := val(int64(int32(c.Do())))
	return int32(v), e
}

// ConnectDetach is ConnectDetach_r(coid).
func ConnectDetach(coid int32) syscall.Errno {
	c := Call{Fn: libc_ConnectDetach_r_trampoline_addr}
	c.Args[0] = uintptr(coid)
	return eok(int32(c.Do()))
}

// MsgSend is MsgSend_r(coid, smsg, slen, rmsg, rlen) with signals in mask
// blocked. If tflags is not 0, a TimerTimeout of ntime nanoseconds is
// armed first.
func MsgSend(coid int32, smsg unsafe.Pointer, slen int, rmsg unsafe.Pointer, rlen int, mask *Sigset, tflags uint32, ntime uint64) (int64, syscall.Errno) {
	c := Call{Fn: libc_MsgSend_r_trampoline_addr, Mask: mask, TFlags: uintptr(tflags), NTime: ntime}
	c.Args[0] = uintptr(coid)
	c.Ptrs[1] = smsg
	c.Args[2] = uintptr(slen)
	c.Ptrs[3] = rmsg
	c.Args[4] = uintptr(rlen)
	return val(int64(c.Do()))
}

// MsgReceive is MsgReceive_r(chid, msg, n, info), with the same options
// as MsgSend. It returns the rcvid, 0 for a pulse.
func MsgReceive(chid int32, msg unsafe.Pointer, n int, info *MsgInfo, mask *Sigset, tflags uint32, ntime uint64) (int64, syscall.Errno) {
	c := Call{Fn: libc_MsgReceive_r_trampoline_addr, Mask: mask, TFlags: uintptr(tflags), NTime: ntime}
	c.Args[0] = uintptr(chid)
	c.Ptrs[1] = msg
	c.Args[2] = uintptr(n)
	c.Ptrs[3] = unsafe.Pointer(info)
	return val(int64(c.Do()))
}

// MsgReceivePulse is MsgReceivePulse_r(chid, pulse, sizeof *pulse, info).
func MsgReceivePulse(chid int32, p *Pulse, info *MsgInfo, mask *Sigset, tflags uint32, ntime uint64) syscall.Errno {
	c := Call{Fn: libc_MsgReceivePulse_r_trampoline_addr, Mask: mask, TFlags: uintptr(tflags), NTime: ntime}
	c.Args[0] = uintptr(chid)
	c.Ptrs[1] = unsafe.Pointer(p)
	c.Args[2] = unsafe.Sizeof(*p)
	c.Ptrs[3] = unsafe.Pointer(info)
	_, e := val(int64(int32(c.Do())))
	return e
}

// MsgReply is MsgReply_r(rcvid, status, msg, n).
func MsgReply(rcvid int64, status int64, msg unsafe.Pointer, n int) syscall.Errno {
	c := Call{Fn: libc_MsgReply_r_trampoline_addr}
	c.Args[0] = uintptr(rcvid)
	c.Args[1] = uintptr(status)
	c.Ptrs[2] = msg
	c.Args[3] = uintptr(n)
	return eok(int32(c.Do()))
}

// MsgError is MsgError_r(rcvid, err).
func MsgError(rcvid int64, err int32) syscall.Errno {
	c := Call{Fn: libc_MsgError_r_trampoline_addr}
	c.Args[0] = uintptr(rcvid)
	c.Args[1] = uintptr(err)
	return eok(int32(c.Do()))
}

// MsgRead is MsgRead_r(rcvid, msg, n, offset).
func MsgRead(rcvid int64, msg unsafe.Pointer, n int, offset int) (int64, syscall.Errno) {
	c := Call{Fn: libc_MsgRead_r_trampoline_addr}
	c.Args[0] = uintptr(rcvid)
	c.Ptrs[1] = msg
	c.Args[2] = uintptr(n)
	c.Args[3] = uintptr(offset)
	return val(int64(c.Do()))
}

// MsgWrite is MsgWrite_r(rcvid, msg, n, offset).
func MsgWrite(rcvid int64, msg unsafe.Pointer, n int, offset int) (int64, syscall.Errno) {
	c := Call{Fn: libc_MsgWrite_r_trampoline_addr}
	c.Args[0] = uintptr(rcvid)
	c.Ptrs[1] = msg
	c.Args[2] = uintptr(n)
	c.Args[3] = uintptr(offset)
	return val(int64(c.Do()))
}

// MsgSendPulse is MsgSendPulse_r(coid, priority, code, value).
func MsgSendPulse(coid int32, priority int32, code int32, value int64) syscall.Errno {
	c := Call{Fn: libc_MsgSendPulse_r_trampoline_addr}
	c.Args[0] = uintptr(coid)
	c.Args[1] = uintptr(priority)
	c.Args[2] = uintptr(code)
	c.Args[3] = uintptr(value)
	return eok(int32(c.Do()))
}

// MsgInfoOf is MsgInfo_r(rcvid, info).
func MsgInfoOf(rcvid int64, info *MsgInfo) syscall.Errno {
	c := Call{Fn: libc_MsgInfo_r_trampoline_addr}
	c.Args[0] = uintptr(rcvid)
	c.Ptrs[1] = unsafe.Pointer(info)
	return eok(int32(c.Do()))
}

// The vectored forms take an array of Iovec, whose Base fields point to Go
// memory. The array is passed in a Ptrs slot. This keeps the array alive,
// and through its typed Base pointers the buffers too. It also lets the
// stack copier adjust the array before the call. During the call the
// goroutine is in a system call and its stack does not move. MsgSendv_r,
// MsgReplyv_r, MsgReadv_r and MsgWritev_r return -errno (facts.c,
// "r-convention").

// MsgSendv is MsgSendv_r(coid, siov, sparts, riov, rparts), with the
// options of MsgSend.
func MsgSendv(coid int32, siov *Iovec, sparts int, riov *Iovec, rparts int, mask *Sigset, tflags uint32, ntime uint64) (int64, syscall.Errno) {
	c := Call{Fn: libc_MsgSendv_r_trampoline_addr, Mask: mask, TFlags: uintptr(tflags), NTime: ntime}
	c.Args[0] = uintptr(coid)
	c.Ptrs[1] = unsafe.Pointer(siov)
	c.Args[2] = uintptr(sparts)
	c.Ptrs[3] = unsafe.Pointer(riov)
	c.Args[4] = uintptr(rparts)
	return val(int64(c.Do()))
}

// MsgReplyv is MsgReplyv_r(rcvid, status, iov, parts).
func MsgReplyv(rcvid int64, status int64, iov *Iovec, parts int) syscall.Errno {
	c := Call{Fn: libc_MsgReplyv_r_trampoline_addr}
	c.Args[0] = uintptr(rcvid)
	c.Args[1] = uintptr(status)
	c.Ptrs[2] = unsafe.Pointer(iov)
	c.Args[3] = uintptr(parts)
	return eok(int32(c.Do()))
}

// MsgReadv is MsgReadv_r(rcvid, iov, parts, offset).
func MsgReadv(rcvid int64, iov *Iovec, parts int, offset int) (int64, syscall.Errno) {
	c := Call{Fn: libc_MsgReadv_r_trampoline_addr}
	c.Args[0] = uintptr(rcvid)
	c.Ptrs[1] = unsafe.Pointer(iov)
	c.Args[2] = uintptr(parts)
	c.Args[3] = uintptr(offset)
	return val(int64(c.Do()))
}

// MsgWritev is MsgWritev_r(rcvid, iov, parts, offset).
func MsgWritev(rcvid int64, iov *Iovec, parts int, offset int) (int64, syscall.Errno) {
	c := Call{Fn: libc_MsgWritev_r_trampoline_addr}
	c.Args[0] = uintptr(rcvid)
	c.Ptrs[1] = unsafe.Pointer(iov)
	c.Args[2] = uintptr(parts)
	c.Args[3] = uintptr(offset)
	return val(int64(c.Do()))
}

// The event calls return +errno (facts.c, "r-convention"). Like the name
// and path calls below, they are made with signals blocked, so that an
// EINTR cannot leave it open whether the event was registered or
// delivered (see the documentation of package neutrino).

// MsgDeliverEvent is MsgDeliverEvent_r(rcvid, event).
func MsgDeliverEvent(rcvid int64, ev *Sigevent) syscall.Errno {
	c := Call{Fn: libc_MsgDeliverEvent_r_trampoline_addr, Mask: &BlockSignals}
	c.Args[0] = uintptr(rcvid)
	c.Ptrs[1] = unsafe.Pointer(ev)
	return eok(int32(c.Do()))
}

// MsgRegisterEvent is MsgRegisterEvent_r(event, coid). On success the
// kernel has rewritten *ev into the registered form. That form has
// SIGEV_FLAG_HANDLE set and a handle in place of the connection ID.
func MsgRegisterEvent(ev *Sigevent, coid int32) syscall.Errno {
	c := Call{Fn: libc_MsgRegisterEvent_r_trampoline_addr, Mask: &BlockSignals}
	c.Ptrs[0] = unsafe.Pointer(ev)
	c.Args[1] = uintptr(coid)
	return eok(int32(c.Do()))
}

// MsgUnregisterEvent is MsgUnregisterEvent_r(event).
func MsgUnregisterEvent(ev *Sigevent) syscall.Errno {
	c := Call{Fn: libc_MsgUnregisterEvent_r_trampoline_addr, Mask: &BlockSignals}
	c.Ptrs[0] = unsafe.Pointer(ev)
	return eok(int32(c.Do()))
}

// devctl and devctlv send one message and take the same options as
// MsgSend. They return their result undecoded. It is EOK, a positive
// error number, or the negated status of a server that replied with a
// status other than 0 (qnx/tests/neutrino/devctlfacts.c, "return" and
// "reply-status"). A call that fails leaves errno alone ("return").

// Devctl is devctl(fd, dcmd, data, n, info).
func Devctl(fd int32, dcmd uint32, data unsafe.Pointer, n int, info *int32, mask *Sigset, tflags uint32, ntime uint64) int32 {
	c := Call{Fn: libc_devctl_trampoline_addr, Mask: mask, TFlags: uintptr(tflags), NTime: ntime}
	c.Args[0] = uintptr(fd)
	c.Args[1] = uintptr(dcmd)
	c.Ptrs[2] = data
	c.Args[3] = uintptr(n)
	c.Ptrs[4] = unsafe.Pointer(info)
	return int32(c.Do())
}

// Devctlv is devctlv(fd, dcmd, sparts, rparts, siov, riov, info).
func Devctlv(fd int32, dcmd uint32, siov *Iovec, sparts int, riov *Iovec, rparts int, info *int32, mask *Sigset, tflags uint32, ntime uint64) int32 {
	c := Call{Fn: libc_devctlv_trampoline_addr, Mask: mask, TFlags: uintptr(tflags), NTime: ntime}
	c.Args[0] = uintptr(fd)
	c.Args[1] = uintptr(dcmd)
	c.Args[2] = uintptr(sparts)
	c.Args[3] = uintptr(rparts)
	c.Ptrs[4] = unsafe.Pointer(siov)
	c.Ptrs[5] = unsafe.Pointer(riov)
	c.Ptrs[6] = unsafe.Pointer(info)
	return int32(c.Do())
}

// The C library functions below report errors in errno, which callHelper
// reads right after the call. They are called with signals blocked, so
// that an EINTR cannot leave it open whether the name or path was
// registered.

// NameAttachTo is name_attach(NULL, path, flags). It returns the
// name_attach_t pointer as a number, or 0 and the error. The structure is
// C memory, so read it with Memcpy.
func NameAttachTo(path *byte, flags uint32) (uintptr, syscall.Errno) {
	c := Call{Fn: libc_name_attach_trampoline_addr, Mask: &BlockSignals}
	c.Ptrs[1] = unsafe.Pointer(path)
	c.Args[2] = uintptr(flags)
	if r := c.Do(); r != 0 {
		return r, 0
	}
	return 0, syscall.Errno(c.Errno)
}

// NameDetach is name_detach(attach, flags).
func NameDetach(attach uintptr, flags uint32) syscall.Errno {
	c := Call{Fn: libc_name_detach_trampoline_addr, Mask: &BlockSignals}
	c.Args[0] = attach
	c.Args[1] = uintptr(flags)
	return minusOne(int32(c.Do()), c.Errno)
}

// NameOpen is name_open(name, flags).
func NameOpen(name *byte, flags int32) (int32, syscall.Errno) {
	c := Call{Fn: libc_name_open_trampoline_addr, Mask: &BlockSignals}
	c.Ptrs[0] = unsafe.Pointer(name)
	c.Args[1] = uintptr(flags)
	r := int32(c.Do())
	return r, minusOne(r, c.Errno)
}

// NameClose is name_close(coid).
func NameClose(coid int32) syscall.Errno {
	c := Call{Fn: libc_name_close_trampoline_addr, Mask: &BlockSignals}
	c.Args[0] = uintptr(coid)
	return minusOne(int32(c.Do()), c.Errno)
}

// PathmgrLink is pathmgr_link(path, nd, pid, chid, handle, ftype, flags).
// It returns the link ID, which close() removes.
func PathmgrLink(path *byte, nd uint32, pid int32, chid int32, handle uint32, ftype uint32, flags uint32) (int32, syscall.Errno) {
	c := Call{Fn: libc_pathmgr_link_trampoline_addr, Mask: &BlockSignals}
	c.Ptrs[0] = unsafe.Pointer(path)
	c.Args[1] = uintptr(nd)
	c.Args[2] = uintptr(pid)
	c.Args[3] = uintptr(chid)
	c.Args[4] = uintptr(handle)
	c.Args[5] = uintptr(ftype)
	c.Args[6] = uintptr(flags)
	r := int32(c.Do())
	return r, minusOne(r, c.Errno)
}

// Close is close(fd).
func Close(fd int32) syscall.Errno {
	c := Call{Fn: libc_close_trampoline_addr, Mask: &BlockSignals}
	c.Args[0] = uintptr(fd)
	return minusOne(int32(c.Do()), c.Errno)
}

// PthreadSelf is pthread_self(), the ID of the calling thread. It is only
// meaningful for a goroutine locked to its thread.
func PthreadSelf() int32 {
	c := Call{Fn: libc_pthread_self_trampoline_addr}
	return int32(c.Do())
}

// PthreadKill is pthread_kill(tid, sig), which returns an error number.
func PthreadKill(tid int32, sig syscall.Signal) syscall.Errno {
	c := Call{Fn: libc_pthread_kill_trampoline_addr}
	c.Args[0] = uintptr(tid)
	c.Args[1] = uintptr(sig)
	return eok(int32(c.Do()))
}

// SchedGet is SchedGet_r(pid, tid, param). It fills in *p for thread tid
// of process pid, where 0 and 0 mean the calling thread. It returns the
// scheduling policy, or -errno (TestSched). p.Curpriority is the priority
// the thread runs at. It differs from p.Priority while the thread has
// inherited another priority.
func SchedGet(pid, tid int32, p *SchedParam) (int32, syscall.Errno) {
	c := Call{Fn: libc_SchedGet_r_trampoline_addr}
	c.Args[0] = uintptr(pid)
	c.Args[1] = uintptr(tid)
	c.Ptrs[2] = unsafe.Pointer(p)
	v, e := val(int64(int32(c.Do())))
	return int32(v), e
}

// SchedSet is SchedSet_r(pid, tid, policy, param).
func SchedSet(pid, tid, policy int32, p *SchedParam) syscall.Errno {
	c := Call{Fn: libc_SchedSet_r_trampoline_addr}
	c.Args[0] = uintptr(pid)
	c.Args[1] = uintptr(tid)
	c.Args[2] = uintptr(policy)
	c.Ptrs[3] = unsafe.Pointer(p)
	return eok(int32(c.Do()))
}

// ThreadCtl is ThreadCtl_r(cmd, data) for the calling thread. On QNX 8.0
// ThreadCtl_r returns EOK or a positive error number, 22 for EINVAL
// (TestThreadCtlErrno).
func ThreadCtl(cmd int32, data unsafe.Pointer) syscall.Errno {
	c := Call{Fn: libc_ThreadCtl_r_trampoline_addr}
	c.Args[0] = uintptr(cmd)
	c.Ptrs[1] = data
	return eok(int32(c.Do()))
}

// SchedGetCpuNum is SchedGetCpuNum(), the number of the CPU that the
// calling thread runs on.
func SchedGetCpuNum() uint32 {
	c := Call{Fn: libc_SchedGetCpuNum_trampoline_addr}
	return uint32(c.Do())
}

// SchedGetPriorityMin is sched_get_priority_min(policy), which returns -1
// and sets errno on error.
func SchedGetPriorityMin(policy int32) (int32, syscall.Errno) {
	c := Call{Fn: libc_sched_get_priority_min_trampoline_addr}
	c.Args[0] = uintptr(policy)
	r := int32(c.Do())
	return r, minusOne(r, c.Errno)
}

// SchedGetPriorityMax is sched_get_priority_max(policy), which returns -1
// and sets errno on error.
func SchedGetPriorityMax(policy int32) (int32, syscall.Errno) {
	c := Call{Fn: libc_sched_get_priority_max_trampoline_addr}
	c.Args[0] = uintptr(policy)
	r := int32(c.Do())
	return r, minusOne(r, c.Errno)
}

// Sysconf is sysconf(name), which returns -1 and sets errno on error.
func Sysconf(name int32) (int64, syscall.Errno) {
	c := Call{Fn: libc_sysconf_trampoline_addr}
	c.Args[0] = uintptr(name)
	r := int64(c.Do())
	if r == -1 {
		return r, syscall.Errno(c.Errno)
	}
	return r, 0
}

// ConnectClientInfo is ConnectClientInfo_r(scoid, info, ngroups). info
// points to a ClientInfo with room for ngroups groups in its grouplist.
// The call returns EOK, or an error number of either sign.
func ConnectClientInfo(scoid int32, info unsafe.Pointer, ngroups int32) syscall.Errno {
	c := Call{Fn: libc_ConnectClientInfo_r_trampoline_addr}
	c.Args[0] = uintptr(scoid)
	c.Ptrs[1] = info
	c.Args[2] = uintptr(ngroups)
	return eok(int32(c.Do()))
}

// ConnectClientInfoAble is ConnectClientInfoAble(scoid, NULL, 0, able, n).
// It fills in the flags of the n abilities at able. An ability is held if
// its flags are 1 afterwards. It is not an _r form, so a result of -1 sets
// errno.
func ConnectClientInfoAble(scoid int32, able *ClientAble, n int32) syscall.Errno {
	c := Call{Fn: libc_ConnectClientInfoAble_trampoline_addr}
	c.Args[0] = uintptr(scoid)
	c.Ptrs[3] = unsafe.Pointer(able)
	c.Args[4] = uintptr(n)
	r := int32(c.Do())
	if r == -1 {
		return syscall.Errno(c.Errno)
	}
	return eok(r)
}

// ConnectDupFd is ConnectDupFd_r(op, dstpid, handle, srvpid, info). It
// returns EOK or +errno (TestDupVerify).
func ConnectDupFd(op int32, dstpid *int64, handle *uint64, srvpid *int32, info *MsgInfoHdr) syscall.Errno {
	c := Call{Fn: libc_ConnectDupFd_r_trampoline_addr}
	c.Args[0] = uintptr(op)
	c.Ptrs[1] = unsafe.Pointer(dstpid)
	c.Ptrs[2] = unsafe.Pointer(handle)
	c.Ptrs[3] = unsafe.Pointer(srvpid)
	c.Ptrs[4] = unsafe.Pointer(info)
	return eok(int32(c.Do()))
}

// ProcmgrAbilityLookup is procmgr_ability_lookup(name). It returns the ID
// of the ability, or -1 and the error.
func ProcmgrAbilityLookup(name *byte) (int32, syscall.Errno) {
	c := Call{Fn: libc_procmgr_ability_lookup_trampoline_addr, Mask: &BlockSignals}
	c.Ptrs[0] = unsafe.Pointer(name)
	r := int32(c.Do())
	if r < 0 {
		if c.Errno != 0 {
			return -1, syscall.Errno(c.Errno)
		}
		return -1, syscall.Errno(-r)
	}
	return r, 0
}

// minusOne returns errno if r is -1, else 0.
func minusOne(r int32, errno int32) syscall.Errno {
	if r == -1 {
		return syscall.Errno(errno)
	}
	return 0
}

// Memcpy copies n bytes from the C address src to dst.
func Memcpy(dst unsafe.Pointer, src uintptr, n uintptr) {
	c := Call{Fn: libc_memcpy_trampoline_addr}
	c.Ptrs[0] = dst
	c.Args[1] = src
	c.Args[2] = n
	c.Do()
}
