// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package nto

import (
	"syscall"
	"unsafe"
)

// The slog2 functions are in libslog2.so.1, not in the C library. The Go
// linker records a library as needed (DT_NEEDED) for the symbols bound to
// it with //go:cgo_import_dynamic that a program uses, so only programs
// that log to slog2 load libslog2.so.1. The QNX 8.0 targets have it in
// /proc/boot. A program built with cgo is linked by the C linker instead,
// which needs -lslog2. Package slog2 adds it (cgo_qnx.go).

//go:cgo_import_dynamic libslog2_slog2_register slog2_register "libslog2.so.1"
//go:cgo_import_dynamic libslog2_slog2c slog2c "libslog2.so.1"
//go:cgo_import_dynamic libslog2_slog2_set_verbosity slog2_set_verbosity "libslog2.so.1"
//go:cgo_import_dynamic libslog2_slog2_get_verbosity slog2_get_verbosity "libslog2.so.1"
//go:cgo_import_dynamic libslog2_slog2_reset slog2_reset "libslog2.so.1"

// Trampoline addresses, set by slog2_qnx_$GOARCH.s.
var (
	libslog2_slog2_register_trampoline_addr      uintptr
	libslog2_slog2c_trampoline_addr              uintptr
	libslog2_slog2_set_verbosity_trampoline_addr uintptr
	libslog2_slog2_get_verbosity_trampoline_addr uintptr
	libslog2_slog2_reset_trampoline_addr         uintptr
)

// The slog2 functions return 0, or -1 and set errno. failed decodes such
// a result. A -1 without errno is reported as EIO.
func failed(r int32, errno int32) syscall.Errno {
	if r != -1 {
		return 0
	}
	if errno == 0 {
		return syscall.EIO
	}
	return syscall.Errno(errno)
}

// Slog2Register is slog2_register(config, handles, flags), made with
// signals blocked like name_attach. handles has room for
// config.Num_buffers handles.
func Slog2Register(config *Slog2BufferSetConfig, handles *uintptr, flags uint32) syscall.Errno {
	c := Call{Fn: libslog2_slog2_register_trampoline_addr, Mask: &BlockSignals}
	c.Ptrs[0] = unsafe.Pointer(config)
	c.Ptrs[1] = unsafe.Pointer(handles)
	c.Args[2] = uintptr(flags)
	return failed(int32(c.Do()), c.Errno)
}

// Slog2c is slog2c(buffer, code, severity, data). data is a
// NUL-terminated string.
func Slog2c(buffer uintptr, code uint16, severity uint8, data *byte) syscall.Errno {
	c := Call{Fn: libslog2_slog2c_trampoline_addr}
	c.Args[0] = buffer
	c.Args[1] = uintptr(code)
	c.Args[2] = uintptr(severity)
	c.Ptrs[3] = unsafe.Pointer(data)
	return failed(int32(c.Do()), c.Errno)
}

// Slog2SetVerbosity is slog2_set_verbosity(buffer, verbosity).
func Slog2SetVerbosity(buffer uintptr, verbosity uint8) syscall.Errno {
	c := Call{Fn: libslog2_slog2_set_verbosity_trampoline_addr}
	c.Args[0] = buffer
	c.Args[1] = uintptr(verbosity)
	return failed(int32(c.Do()), c.Errno)
}

// Slog2GetVerbosity is slog2_get_verbosity(buffer). It returns
// SLOG2_INVALID_VERBOSITY on error.
func Slog2GetVerbosity(buffer uintptr) uint8 {
	c := Call{Fn: libslog2_slog2_get_verbosity_trampoline_addr}
	c.Args[0] = buffer
	return uint8(c.Do())
}

// Slog2Reset is slog2_reset(), made with signals blocked. It releases
// every buffer set of the process, and the handles become invalid.
func Slog2Reset() syscall.Errno {
	c := Call{Fn: libslog2_slog2_reset_trampoline_addr, Mask: &BlockSignals}
	return failed(int32(c.Do()), c.Errno)
}
