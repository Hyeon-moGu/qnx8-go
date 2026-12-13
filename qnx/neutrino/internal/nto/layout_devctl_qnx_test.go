// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package nto

import (
	"testing"
	"unsafe"
)

// The comparisons of TestDevctlConstants, made by the compiler as in
// layout_timer_qnx_test.go. Package neutrino builds devctl commands as
// size*DCMD_SIZE_UNIT + class*DCMD_CLASS_UNIT + cmd + direction, with an
// 8-bit class and an 8-bit command. The samples were made by the macros of
// devctl.h (types_qnx.go).
var _ = [...]struct{}{
	[1]struct{}{}[DEVDIR_NONE],
	[1]struct{}{}[DEVDIR_TOFROM-(DEVDIR_TO|DEVDIR_FROM)],
	[1]struct{}{}[DCMD_CLASS_UNIT-1<<8],
	[1]struct{}{}[DCMD_SIZE_UNIT-DCMD_CLASS_UNIT<<8],
	[1]struct{}{}[DCMD_SIZE_UNIT-(DEVDIR_CMD_MASK+1)],
	[1]struct{}{}[DCMD_SAMPLE_NONE-(DCMD_FSEVMGR*DCMD_CLASS_UNIT+0xff+DEVDIR_NONE)],
	[1]struct{}{}[DCMD_SAMPLE_FROM-(unsafe.Sizeof(int32(0))*DCMD_SIZE_UNIT+DCMD_ALL*DCMD_CLASS_UNIT+0x01+DEVDIR_FROM)],
	[1]struct{}{}[DCMD_SAMPLE_FROM-DCMD_ALL_GETFLAGS],
	[1]struct{}{}[DCMD_SAMPLE_TO-(16*DCMD_SIZE_UNIT+DCMD_MISC*DCMD_CLASS_UNIT+0x52+DEVDIR_TO)],
	[1]struct{}{}[DCMD_SAMPLE_TOFROM-(16383*DCMD_SIZE_UNIT+DCMD_PROC*DCMD_CLASS_UNIT+0xfe+DEVDIR_TOFROM)],
	[1]struct{}{}[DCMD_SAMPLE_TOFROM_CMD-DCMD_SAMPLE_TOFROM&DEVDIR_CMD_MASK],
	[1]struct{}{}[DCMD_SAMPLE_TOFROM_SIZE-(DCMD_SAMPLE_TOFROM&^DEVDIR_TOFROM)/DCMD_SIZE_UNIT],
	[1]struct{}{}[DCMD_SAMPLE_TOFROM_DIR-DCMD_SAMPLE_TOFROM&DEVDIR_TOFROM],
}

// TestDevctlConstants checks at run time what the compiler checks above,
// and names the value that differs.
func TestDevctlConstants(t *testing.T) {
	for _, c := range []struct {
		name      string
		got, want uint64
	}{
		{"DEVDIR_NONE", DEVDIR_NONE, 0},
		{"DEVDIR_TOFROM", DEVDIR_TOFROM, DEVDIR_TO | DEVDIR_FROM},
		{"DCMD_CLASS_UNIT", DCMD_CLASS_UNIT, 1 << 8},
		{"DCMD_SIZE_UNIT", DCMD_SIZE_UNIT, DCMD_CLASS_UNIT << 8},
		{"DCMD_SIZE_UNIT above DEVDIR_CMD_MASK", DCMD_SIZE_UNIT, DEVDIR_CMD_MASK + 1},
		{"__DION(_DCMD_FSEVMGR, 0xff)", DCMD_SAMPLE_NONE, DCMD_FSEVMGR*DCMD_CLASS_UNIT + 0xff + DEVDIR_NONE},
		{"__DIOF(_DCMD_ALL, 0x01, int)", DCMD_SAMPLE_FROM, uint64(unsafe.Sizeof(int32(0)))*DCMD_SIZE_UNIT + DCMD_ALL*DCMD_CLASS_UNIT + 0x01 + DEVDIR_FROM},
		{"DCMD_ALL_GETFLAGS", DCMD_ALL_GETFLAGS, DCMD_SAMPLE_FROM},
		{"__DIOT(_DCMD_MISC, 0x52, char[16])", DCMD_SAMPLE_TO, 16*DCMD_SIZE_UNIT + DCMD_MISC*DCMD_CLASS_UNIT + 0x52 + DEVDIR_TO},
		{"__DIOTF(_DCMD_PROC, 0xfe, char[16383])", DCMD_SAMPLE_TOFROM, 16383*DCMD_SIZE_UNIT + DCMD_PROC*DCMD_CLASS_UNIT + 0xfe + DEVDIR_TOFROM},
		{"get_device_command", DCMD_SAMPLE_TOFROM_CMD, DCMD_SAMPLE_TOFROM & DEVDIR_CMD_MASK},
		{"get_device_size", DCMD_SAMPLE_TOFROM_SIZE, (DCMD_SAMPLE_TOFROM &^ DEVDIR_TOFROM) / DCMD_SIZE_UNIT},
		{"get_device_direction", DCMD_SAMPLE_TOFROM_DIR, DCMD_SAMPLE_TOFROM & DEVDIR_TOFROM},
	} {
		if c.got != c.want {
			t.Errorf("%s: C %#x, Go %#x", c.name, c.got, c.want)
		}
	}
}
