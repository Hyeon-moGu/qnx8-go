// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package nto

import (
	"testing"
	"unsafe"
)

// TestLayoutSlog2 compares the Go layouts of the slog2 configuration and
// of the runmask block of ThreadCtl with the sizes and offsets that the C
// compiler gave for them when ztypes_qnx_$GOARCH.go was generated.
// qnx/tests/neutrino/sizes.c does not print these structures.
func TestLayoutSlog2(t *testing.T) {
	var set Slog2BufferSetConfig
	var buf Slog2BufferConfig
	for _, c := range []struct {
		name    string
		goValue uintptr
		cValue  uintptr
	}{
		{"sizeof(slog2_buffer_set_config_t)", unsafe.Sizeof(set), SLOG2_SET_SIZE},
		{"offsetof(num_buffers)", unsafe.Offsetof(set.Num_buffers), SLOG2_SET_NUM_OFF},
		{"offsetof(buffer_set_name)", unsafe.Offsetof(set.Buffer_set_name), SLOG2_SET_NAME_OFF},
		{"offsetof(verbosity_level)", unsafe.Offsetof(set.Verbosity_level), SLOG2_SET_VERBOSITY_OFF},
		{"offsetof(buffer_config)", unsafe.Offsetof(set.Buffer_config), SLOG2_SET_CONFIG_OFF},
		{"offsetof(max_retries)", unsafe.Offsetof(set.Max_retries), SLOG2_SET_RETRIES_OFF},
		{"len(buffer_config)", uintptr(len(set.Buffer_config)), SLOG2_MAX_BUFFERS},
		{"sizeof(slog2_buffer_config_t)", unsafe.Sizeof(buf), SLOG2_BUF_SIZE},
		{"offsetof(buffer_name)", unsafe.Offsetof(buf.Buffer_name), SLOG2_BUF_NAME_OFF},
		{"offsetof(num_pages)", unsafe.Offsetof(buf.Num_pages), SLOG2_BUF_PAGES_OFF},
		{"sizeof(slog2_buffer_t)", unsafe.Sizeof(uintptr(0)), SLOG2_HANDLE_SIZE},
		// Package sched passes struct _thread_runmask as uint32 words: the
		// size member, then the runmask and the inherit mask.
		{"sizeof(struct _thread_runmask)", unsafe.Sizeof(uint32(0)), THREAD_RUNMASK_SIZE},
		{"sizeof(unsigned)", unsafe.Sizeof(uint32(0)), RUNMASK_WORD_SIZE},
	} {
		if c.goValue != c.cValue {
			t.Errorf("%s: Go %d, C %d", c.name, c.goValue, c.cValue)
		}
	}
}
