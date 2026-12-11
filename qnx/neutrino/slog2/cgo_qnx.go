// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx && cgo

package slog2

// A program built with cgo is linked by the C linker, which then needs
// libslog2 on its command line for the slog2 functions that the package
// calls through internal/nto. Without cgo the Go linker takes the library
// from their //go:cgo_import_dynamic lines.

// #cgo LDFLAGS: -lslog2
import "C"
