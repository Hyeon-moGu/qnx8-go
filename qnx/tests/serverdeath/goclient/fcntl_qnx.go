// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package main

import (
	"syscall"
	_ "unsafe" // go:linkname
)

// rawSyscall is the runtime's entry point for package syscall's C calls
// made without entersyscall (runtime/sys_qnx.go): it calls fn with a1 to
// a3 and returns errno in err if fn returned -1.
//
//go:linkname rawSyscall syscall.rawSyscall
func rawSyscall(fn, a1, a2, a3 uintptr) (r1, r2, err uintptr)

//go:cgo_import_dynamic libc_fcntl fcntl "libc.so.6"

var libc_fcntl_trampoline_addr uintptr // fcntl_qnx_$GOARCH.s

// fdOpen reports whether fd is an open descriptor of this process. It
// asks with fcntl(F_GETFD), which the kernel answers without a message to
// the descriptor's server: a descriptor whose server has died counts as
// open until it is closed (cclient.c, "the descriptor afterwards").
// Package syscall has no fcntl for qnx, hence the C call.
func fdOpen(fd int) bool {
	_, _, e := rawSyscall(libc_fcntl_trampoline_addr, uintptr(fd), syscall.F_GETFD, 0)
	return e == 0
}

// openFDs returns the open descriptors among 0 to 4095.
func openFDs() []int {
	var fds []int
	for fd := 0; fd < 4096; fd++ {
		if fdOpen(fd) {
			fds = append(fds, fd)
		}
	}
	return fds
}
