// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package nto

import (
	"syscall"
	"unsafe"
)

// The functions of packages timer and memlock. They are in libc.so.6. The
// POSIX functions timer_create, timer_settime, timer_gettime,
// timer_getoverrun, timer_delete, clock_gettime and clock_getres return
// -1 and set errno on failure. The kernel calls TimerInfo_r,
// ClockPeriod_r, mlockall_r and munlockall_r return an error number.

//go:cgo_import_dynamic libc_timer_create timer_create "libc.so.6"
//go:cgo_import_dynamic libc_timer_delete timer_delete "libc.so.6"
//go:cgo_import_dynamic libc_timer_settime timer_settime "libc.so.6"
//go:cgo_import_dynamic libc_timer_gettime timer_gettime "libc.so.6"
//go:cgo_import_dynamic libc_timer_getoverrun timer_getoverrun "libc.so.6"
//go:cgo_import_dynamic libc_TimerInfo_r TimerInfo_r "libc.so.6"
//go:cgo_import_dynamic libc_ClockPeriod_r ClockPeriod_r "libc.so.6"
//go:cgo_import_dynamic libc_clock_gettime clock_gettime "libc.so.6"
//go:cgo_import_dynamic libc_clock_getres clock_getres "libc.so.6"
//go:cgo_import_dynamic libc_mlockall_r mlockall_r "libc.so.6"
//go:cgo_import_dynamic libc_munlockall_r munlockall_r "libc.so.6"
//go:cgo_import_dynamic libc_dlsym dlsym "libc.so.6"

// Trampoline addresses, set by timer_qnx_$GOARCH.s.
var (
	libc_timer_create_trampoline_addr     uintptr
	libc_timer_delete_trampoline_addr     uintptr
	libc_timer_settime_trampoline_addr    uintptr
	libc_timer_gettime_trampoline_addr    uintptr
	libc_timer_getoverrun_trampoline_addr uintptr
	libc_TimerInfo_r_trampoline_addr      uintptr
	libc_ClockPeriod_r_trampoline_addr    uintptr
	libc_clock_gettime_trampoline_addr    uintptr
	libc_clock_getres_trampoline_addr     uintptr
	libc_mlockall_r_trampoline_addr       uintptr
	libc_munlockall_r_trampoline_addr     uintptr
	libc_dlsym_trampoline_addr            uintptr
)

// ClockCycles returns the free-running cycle counter of the CPU, as the
// inline function ClockCycles of sys/neutrino.h does. On x86_64 it is
// RDTSC (x86_64/neutrino.h), on aarch64 ISB followed by a read of
// CNTVCT_EL0 (aarch64/neutrino.h). It is implemented in
// timer_qnx_$GOARCH.s and makes no call into the C library.
func ClockCycles() uint64

// TimerCreate is timer_create(clock, ev, &id). It returns the timer ID.
func TimerCreate(clock int32, ev *Sigevent) (int32, syscall.Errno) {
	var id int32
	c := Call{Fn: libc_timer_create_trampoline_addr}
	c.Args[0] = uintptr(clock)
	c.Ptrs[1] = unsafe.Pointer(ev)
	c.Ptrs[2] = unsafe.Pointer(&id)
	if e := minusOne(int32(c.Do()), c.Errno); e != 0 {
		return -1, e
	}
	return id, 0
}

// TimerDelete is timer_delete(id).
func TimerDelete(id int32) syscall.Errno {
	c := Call{Fn: libc_timer_delete_trampoline_addr}
	c.Args[0] = uintptr(id)
	return minusOne(int32(c.Do()), c.Errno)
}

// TimerSettime is timer_settime(id, flags, value, ovalue). ovalue may be
// nil.
func TimerSettime(id int32, flags uint32, value, ovalue *Itimerspec) syscall.Errno {
	c := Call{Fn: libc_timer_settime_trampoline_addr}
	c.Args[0] = uintptr(id)
	c.Args[1] = uintptr(flags)
	c.Ptrs[2] = unsafe.Pointer(value)
	c.Ptrs[3] = unsafe.Pointer(ovalue)
	return minusOne(int32(c.Do()), c.Errno)
}

// TimerGettime is timer_gettime(id, value).
func TimerGettime(id int32, value *Itimerspec) syscall.Errno {
	c := Call{Fn: libc_timer_gettime_trampoline_addr}
	c.Args[0] = uintptr(id)
	c.Ptrs[1] = unsafe.Pointer(value)
	return minusOne(int32(c.Do()), c.Errno)
}

// TimerGetoverrun is timer_getoverrun(id).
func TimerGetoverrun(id int32) (int32, syscall.Errno) {
	c := Call{Fn: libc_timer_getoverrun_trampoline_addr}
	c.Args[0] = uintptr(id)
	r := int32(c.Do())
	return r, minusOne(r, c.Errno)
}

// TimerInfoOf is TimerInfo_r(pid, id, flags, info). It returns the ID of
// the timer that info describes, or -errno.
func TimerInfoOf(pid int32, id int32, flags uint32, info *TimerInfo) (int32, syscall.Errno) {
	c := Call{Fn: libc_TimerInfo_r_trampoline_addr}
	c.Args[0] = uintptr(pid)
	c.Args[1] = uintptr(id)
	c.Args[2] = uintptr(flags)
	c.Ptrs[3] = unsafe.Pointer(info)
	v, e := val(int64(int32(c.Do())))
	return int32(v), e
}

// ClockPeriodOf is ClockPeriod_r(clock, NULL, old, 0). It reads the clock
// period without changing it.
func ClockPeriodOf(clock int32, old *Clockperiod) syscall.Errno {
	c := Call{Fn: libc_ClockPeriod_r_trampoline_addr}
	c.Args[0] = uintptr(clock)
	c.Ptrs[2] = unsafe.Pointer(old)
	return eok(int32(c.Do()))
}

// ClockGettime is clock_gettime(clock, ts).
func ClockGettime(clock int32, ts *Timespec) syscall.Errno {
	c := Call{Fn: libc_clock_gettime_trampoline_addr}
	c.Args[0] = uintptr(clock)
	c.Ptrs[1] = unsafe.Pointer(ts)
	return minusOne(int32(c.Do()), c.Errno)
}

// ClockGetres is clock_getres(clock, ts).
func ClockGetres(clock int32, ts *Timespec) syscall.Errno {
	c := Call{Fn: libc_clock_getres_trampoline_addr}
	c.Args[0] = uintptr(clock)
	c.Ptrs[1] = unsafe.Pointer(ts)
	return minusOne(int32(c.Do()), c.Errno)
}

// Mlockall is mlockall_r(flags).
func Mlockall(flags int32) syscall.Errno {
	c := Call{Fn: libc_mlockall_r_trampoline_addr}
	c.Args[0] = uintptr(flags)
	return eok(int32(c.Do()))
}

// Munlockall is munlockall_r().
func Munlockall() syscall.Errno {
	c := Call{Fn: libc_munlockall_r_trampoline_addr}
	return eok(int32(c.Do()))
}

// Dlsym is dlsym(handle, name). It returns the address of the symbol, or
// 0.
func Dlsym(handle uintptr, name *byte) uintptr {
	c := Call{Fn: libc_dlsym_trampoline_addr}
	c.Args[0] = handle
	c.Ptrs[1] = unsafe.Pointer(name)
	return c.Do()
}

var syspagePtrName = []byte("_syspage_ptr\x00")

// SyspageQtime copies the time entry of the system page into q. libc
// keeps the address of the system page in _syspage_ptr (sys/syspage.h),
// which Dlsym finds. The entry lies at the offset that the member qtime
// of struct syspage_entry gives, as for the macro SYSPAGE_ENTRY(qtime). If
// the system page holds a shorter entry than struct qtime_entry, the rest
// of q is left zero. It fails with ENOSYS if libc has no _syspage_ptr, or
// it is NULL.
func SyspageQtime(q *QtimeEntry) syscall.Errno {
	rtldDefault := int64(RTLD_DEFAULT) // ((void *) -2)
	addr := Dlsym(uintptr(rtldDefault), &syspagePtrName[0])
	if addr == 0 {
		return syscall.ENOSYS
	}
	var page uintptr
	Memcpy(unsafe.Pointer(&page), addr, unsafe.Sizeof(page))
	if page == 0 {
		return syscall.ENOSYS
	}
	var info SyspageEntryInfo
	Memcpy(unsafe.Pointer(&info), page+SYSPAGE_QTIME_OFF, unsafe.Sizeof(info))
	*q = QtimeEntry{}
	Memcpy(unsafe.Pointer(q), page+uintptr(info.Off), min(unsafe.Sizeof(*q), uintptr(info.Size)))
	return 0
}
