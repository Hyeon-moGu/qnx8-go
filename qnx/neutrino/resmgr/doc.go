// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package resmgr implements a QNX resource manager in Go: it registers a
// path name with the process manager and answers the I/O messages that the
// C library's open, read, write, fstat, lseek and close send to the
// server of that path, so that ordinary programs (cat, ls, the shell's
// redirections, Go's os package) can use it like a file.
//
// QNX's own resource-manager framework (resmgr_attach, dispatch_*,
// iofunc_*) calls back into C and cannot be used without cgo. This
// package speaks the protocol of sys/iomsg.h itself on top of package
// neutrino: pathmgr_link registers the path for a channel, and a receive
// loop answers _IO_CONNECT (open and stat), _IO_READ, _IO_WRITE,
// _IO_STAT, _IO_LSEEK, _IO_DUP and _IO_CLOSE, and the kernel's
// disconnect and unblock pulses.
//
// A program provides a Handler, which opens a File for every open of the
// path and reports the path's Info for stat:
//
//	srv, err := resmgr.Register("/dev/example", handler, nil)
//	if err != nil { ... }
//	go srv.Serve()
//	...
//	srv.Close() // removes /dev/example
//
// # Messages
//
// On QNX 8.0 the programs above send these messages (observed on the
// target with gostats -trace, as scripts/m7-check.sh runs it):
//
//   - cat FILE: _IO_CONNECT (subtype _IO_CONNECT_OPEN, read access),
//     _IO_READ until a reply of 0 bytes, _IO_CLOSE;
//   - echo x > FILE (a shell built-in): _IO_CONNECT open for writing with
//     O_CREAT|O_TRUNC, _IO_DEVCTL DCMD_CHR_ISATTY, _IO_DUP onto
//     descriptor 1, _IO_CLOSE of the original descriptor, _IO_WRITE,
//     _IO_CLOSE;
//   - ls -l FILE and stat(): one _IO_CONNECT of subtype
//     _IO_CONNECT_COMBINE_CLOSE carrying an _IO_STAT (format
//     _STAT_FORM_T64_2008) after the path, answered with a struct stat;
//   - cp FILE /dev/null: two such stat requests, then open, reads, close;
//   - a program started with FILE as a descriptor (cmd < FILE): the
//     child process sends _IO_DUP naming the parent's connection.
//
// Everything else is answered with ENOSYS, except _IO_DEVCTL, which gets
// ENOTTY (isatty asks with DCMD_CHR_ISATTY), and opens of anything below
// the path, which get ENOENT. For a connect message (chmod, unlink,
// rename, ...) the C library then asks the next server responsible for
// the path, so the caller sees that server's answer: chmod and rm of a
// path in /dev fail with ENOENT (TestOS).
//
// # Concurrency
//
// Serve receives on one goroutine and handles every request on a new
// goroutine. Handler methods may therefore be called concurrently.
// Requests on the same open file (one File, shared by all descriptors
// that dup created from it) are handled one at a time, so a File needs no
// locking of its own and the file offset advances atomically. File.Close
// is called once, after the last descriptor referring to the open is
// closed or its process ends, and after every request on it has
// returned. The context passed to Handler and File methods is cancelled
// when the client asks to be unblocked (a signal or a timeout while it
// waits, or the process being killed: the kernel keeps a killed client
// until the server replies, facts.c "kill-reply-blocked") and when the
// Server is closed; methods that may block must return when it is done,
// and the client then gets EINTR (TestUnblock).
//
// # Registration
//
// pathmgr_link needs root on QNX 8.0 (as uid 1000 it fails with EPERM).
// The path is registered with PATHMGR_FLAG_SELF, without which the
// registering process's own open or stat of the path does not reach it;
// a Handler must therefore not open its own path from inside a request.
// Close removes the path (close of the link ID; pathmgr_unlink fails with
// ENOSYS for it) and the path also disappears when the process ends.
package resmgr
