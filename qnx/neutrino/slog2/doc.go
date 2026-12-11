// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package slog2 writes to slog2, the system log of QNX OS 8.0, and
// provides a log/slog handler for it.
//
// A program registers a buffer set with Register. The set has a name and
// one to four buffers of a number of 4 KB pages each. A message goes to
// one buffer with a severity, from Shutdown to Debug2, and a 16-bit code
// that the program chooses. slog2 records the time of each message, and
// slog2info shows the messages:
//
//	set, err := slog2.Register("prioserver", slog2.Info, slog2.BufferConfig{Name: "main", Pages: 8})
//	...
//	slog.SetDefault(slog.New(slog2.NewHandler(set.Buffer(0), nil)))
//	slog.Info("served", "messages", 100, "clients", 4)
//
//	# slog2info -b prioserver
//	Dec 11 00:18:30.843            prioserver.25501721                 main      0  served messages=100 clients=4
//
// The second column is the name of the buffer set and the process ID.
// Then come the buffer, the code and the text. slog2info -s adds the
// severity as a number after the code. The messages are still read by
// slog2info after Close and right after the process ends. How long
// slogger2 keeps the buffer set of a process that has ended was not
// measured.
//
// Registering and writing need no privilege. A process of user 1000,
// started with "on -u 1000:1000", registers buffer sets, writes to them
// and reads them back with slog2info (TestUnprivileged).
//
// # The C library
//
// slog2 is a library, libslog2.so.1, which the QNX 8.0 targets have in
// /proc/boot. The package calls its functions slog2_register, slog2c,
// slog2_set_verbosity, slog2_get_verbosity and slog2_reset without cgo,
// as the rest of the module calls the C library. Package internal/nto
// names them with //go:cgo_import_dynamic, and the Go linker records
// libslog2.so.1 as a needed library (DT_NEEDED) of a program that uses
// this package. Other programs do not load it. A program built with cgo
// is linked by the C linker, to which the package passes -lslog2.
package slog2
