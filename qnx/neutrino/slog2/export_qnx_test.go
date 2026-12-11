// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package slog2

import (
	"log/slog"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/internal/nto"
)

// CVerbosity returns the verbosity that slog2 holds for the open buffer
// set s (slog2_get_verbosity).
func (s *BufferSet) CVerbosity() Severity {
	return Severity(nto.Slog2GetVerbosity(s.buffers[0].handle))
}

// Format returns the text that h writes for r.
func (h *Handler) Format(r slog.Record) string {
	return string(h.format(nil, r))
}
