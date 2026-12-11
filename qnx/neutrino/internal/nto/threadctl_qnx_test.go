// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package nto

import (
	"runtime"
	"testing"
	"unsafe"
)

// TestThreadCtlErrno reads what ThreadCtl_r returns for a runmask of CPUs
// 0 and 1, which the QNX 8.0 targets refuse (package sched, TestRunMask).
// It is the error number with a positive sign, 22 for EINVAL.
func TestThreadCtlErrno(t *testing.T) {
	n, e := Sysconf(SC_NPROCESSORS_CONF)
	if e != 0 || n < 2 || n > 32 {
		t.Skipf("sysconf(_SC_NPROCESSORS_CONF) = %d, %v: needs 2 to 32 CPUs", n, e)
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// struct _thread_runmask with one word per mask: the size, the
	// runmask and the inherit mask, which 0 leaves alone.
	m := [3]uint32{1, 0x3, 0}
	c := Call{Fn: libc_ThreadCtl_r_trampoline_addr}
	c.Args[0] = NTO_TCTL_RUNMASK_GET_AND_SET_INHERIT
	c.Ptrs[1] = unsafe.Pointer(&m)
	r := int32(c.Do())
	t.Logf("ThreadCtl_r(_NTO_TCTL_RUNMASK_GET_AND_SET_INHERIT) with runmask 0x3 returns %d", r)
	if r == 0 {
		// Accepted: put back the runmask, which m now holds.
		if e := ThreadCtl(NTO_TCTL_RUNMASK_GET_AND_SET_INHERIT, unsafe.Pointer(&m)); e != 0 {
			t.Fatalf("restoring the runmask %#x: %v", m[1], e)
		}
		t.Skip("this system accepts runmask 0x3")
	}
	if r != 22 {
		t.Errorf("ThreadCtl_r returns %d, want 22 (EINVAL)", r)
	}
}
