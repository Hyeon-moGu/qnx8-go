// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

#include "textflag.h"

// The trampolines of the libslog2.so.1 functions (slog2_qnx.go), passed
// to callHelper as Call.Fn like those of asm_qnx_arm64.s.

TEXT libslog2_slog2_register_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libslog2_slog2_register(SB)
GLOBL	·libslog2_slog2_register_trampoline_addr(SB), RODATA, $8
DATA	·libslog2_slog2_register_trampoline_addr(SB)/8, $libslog2_slog2_register_trampoline<>(SB)

TEXT libslog2_slog2c_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libslog2_slog2c(SB)
GLOBL	·libslog2_slog2c_trampoline_addr(SB), RODATA, $8
DATA	·libslog2_slog2c_trampoline_addr(SB)/8, $libslog2_slog2c_trampoline<>(SB)

TEXT libslog2_slog2_set_verbosity_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libslog2_slog2_set_verbosity(SB)
GLOBL	·libslog2_slog2_set_verbosity_trampoline_addr(SB), RODATA, $8
DATA	·libslog2_slog2_set_verbosity_trampoline_addr(SB)/8, $libslog2_slog2_set_verbosity_trampoline<>(SB)

TEXT libslog2_slog2_get_verbosity_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libslog2_slog2_get_verbosity(SB)
GLOBL	·libslog2_slog2_get_verbosity_trampoline_addr(SB), RODATA, $8
DATA	·libslog2_slog2_get_verbosity_trampoline_addr(SB)/8, $libslog2_slog2_get_verbosity_trampoline<>(SB)

TEXT libslog2_slog2_reset_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libslog2_slog2_reset(SB)
GLOBL	·libslog2_slog2_reset_trampoline_addr(SB), RODATA, $8
DATA	·libslog2_slog2_reset_trampoline_addr(SB)/8, $libslog2_slog2_reset_trampoline<>(SB)
