// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package resmgr implements a QNX resource manager in Go: it registers
// path names with the process manager and answers the I/O messages that
// the C library's open, read, write, fstat, lseek, readdir, unlink,
// mkdir, rename and close send to the server of those paths, so that
// ordinary programs (cat, ls, find, cd, rm, the shell's redirections,
// Go's os package) can use them like files and directories.
//
// QNX's own resource-manager framework (resmgr_attach, dispatch_*,
// iofunc_*) calls back into C and cannot be used without cgo. This
// package speaks the protocol of sys/iomsg.h itself on top of package
// neutrino: pathmgr_link registers the paths for a channel, and receive
// loops answer _IO_CONNECT (open, stat, access, unlink, mknod, rename),
// _IO_READ (data, and directory entries), _IO_WRITE, _IO_STAT, _IO_LSEEK,
// _IO_DUP and _IO_CLOSE, and the kernel's disconnect and unblock pulses.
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
// A Handler that is also a DirHandler (Lookup, ReadDir) serves a
// directory tree: names below its path are resolved with Lookup, one
// component at a time, and listed with ReadDir; the optional Creator,
// Remover, DirMaker and Renamer let clients create, remove and rename
// entries. One Server serves any number of paths on one channel
// (NewServer, Link).
//
// # Messages
//
// On QNX 8.0 the target's programs send these messages (observed with
// the C framework's resource manager qnx/tests/neutrino/dirfacts.c, and
// with gostats -trace and memdir -trace; scripts/m7-check.sh runs them):
//
//   - cat FILE: _IO_CONNECT (subtype _IO_CONNECT_OPEN, read access),
//     _IO_READ until a reply of 0 bytes, _IO_CLOSE;
//   - echo x > FILE (a shell built-in): _IO_CONNECT open for writing with
//     O_CREAT|O_TRUNC, _IO_DEVCTL DCMD_CHR_ISATTY, _IO_DUP onto
//     descriptor 1, _IO_CLOSE of the original descriptor, _IO_WRITE,
//     _IO_CLOSE;
//   - stat() and ls -l FILE: one _IO_CONNECT of subtype
//     _IO_CONNECT_COMBINE_CLOSE carrying an _IO_STAT (format
//     _STAT_FORM_T64_2008) after the path, answered with a struct stat;
//     lstat() sends the same with mode S_IFLNK in the connect message;
//   - opendir() and ls DIR: a stat as above, then _IO_CONNECT open (read
//     access, eflag _IO_CONNECT_EFLAG_DIR|_IO_CONNECT_EFLAG_DOT), _IO_READ
//     with xtype _IO_XTYPE_READDIR until a reply of 0 bytes, _IO_CLOSE; ls
//     stats every entry, "." included; rewinddir sends _IO_LSEEK to 0;
//   - cd DIR (chdir) and access(): a stat, then an
//     _IO_CONNECT_COMBINE_CLOSE without a combined message, which only
//     asks whether the path can be opened;
//   - find DIR: the above for every directory, recursively, with a stat
//     of "DIR/." and "DIR/..";
//   - rm, rmdir: a stat and an access check, then _IO_CONNECT of subtype
//     _IO_CONNECT_UNLINK, with mode S_IFLNK for unlink and S_IFDIR for
//     rmdir; mkdir: _IO_CONNECT_MKNOD with mode S_IFDIR|perm; mv:
//     _IO_CONNECT_RENAME with the new name as the path and the old one,
//     NUL-terminated, after it (extra type _IO_CONNECT_EXTRA_RENAME);
//   - a program started with FILE as a descriptor (cmd < FILE): the
//     child process sends _IO_DUP naming the parent's connection.
//
// open(O_DIRECTORY) sends only a stat: the C library makes a directory
// descriptor that has no open on the server (PORTING_NOTES, directory
// descriptors). In a Go program, os.ReadDir lists a directory with
// _IO_XTYPE_READDIR reads as above (TestDir); a read(2) of a directory
// descriptor fails with ENOSYS before any message reaches the server
// (observed with syscall.Open and syscall.Read).
//
// A directory read returns struct dirent records, each 8-byte aligned,
// "." and ".." first, with d_offset the position of the next entry, as a
// qnx6 file system does; the records are byte for byte those of the C
// framework's server in dirfacts.c (m7-check compares them). Everything
// not listed is answered with ENOSYS, as the C framework does without a
// handler of its own, except _IO_DEVCTL, which gets ENOTTY (isatty asks
// with DCMD_CHR_ISATTY) unless it is fcntl's, opens of names below a file,
// which get ENOENT, and the cases the Handler interfaces document. For a
// connect message that gets ENOSYS (unlink, rename, ...) the C library
// then asks the next server responsible for the path, so the caller sees
// that server's answer: rm of a path in /dev fails with ENOENT (TestOS).
//
// # Waiting, poll and select
//
// A File that implements Pollable can make its readers and writers wait:
// its Read and Write return ErrWouldBlock, and Poll reports when they
// would not. The Server then blocks the reads and writes of descriptors
// opened without O_NONBLOCK, answers EAGAIN to the others, answers
// fcntl(F_GETFL) and fcntl(F_SETFL) (_IO_DEVCTL DCMD_ALL_GETFLAGS and
// DCMD_ALL_SETFLAGS), and serves I/O notification (_IO_NOTIFY), so that a
// C client's poll(), select() and ionotify() work on the path and package
// os registers it with the Go runtime's poller, which gives read deadlines
// and blocks goroutines without blocking threads. The messages are those
// that qnx/tests/neutrino/notifyfacts.c records against the C framework's
// iofunc_notify; see Pollable. A File that is not Pollable gets ENOSYS for
// _IO_NOTIFY, as /dev/null does, and package os then uses blocking I/O.
//
// # Attributes
//
// chmod, chown, utime and touch, through a path or a descriptor
// (_IO_CHMOD, _IO_CHOWN, _IO_UTIME, _IO_UTIME64, alone or combined with a
// connect message), are accepted, as by the C framework's defaults, so
// that the programs that make them in passing (touch, cp -p, mv between
// directories) work. A Handler that keeps them implements AttrSetter;
// otherwise they change nothing that stat reports.
//
// # Concurrency
//
// Serve receives on the goroutine that calls it, and may be called on
// several; every request is handled on a goroutine of its own. Handler
// methods may therefore be called concurrently. Requests on the same open
// file (one File, shared by all descriptors that dup created from it) are
// handled one at a time, so a File needs no locking of its own and the
// file offset advances atomically (a read or write of a Pollable file lets
// the others through while it waits, and fcntl's flags are answered at
// once); requests from one client thread are
// handled in the order it sends them, since it waits for each reply.
// Nothing else is ordered (TestServeConcurrent). File.Close is called
// once, after the last descriptor referring to the open is closed or its
// process ends, and after every request on it has returned. The context
// passed to Handler and File methods is cancelled when the client asks to
// be unblocked (a signal or a timeout while it waits, or the process being
// killed: the kernel keeps a killed client until the server replies,
// facts.c "kill-reply-blocked") and when the Server is closed; methods
// that may block must return when it is done, and the client then gets
// EINTR (TestUnblock).
//
// A client's state is dropped when its disconnect pulse arrives, before
// its server connection is detached (neutrino.Channel.SetManualDetach), so
// that a new client given the same scoid by another receiving goroutine
// cannot find it. An open whose reply cannot be sent (the client went
// while it waited) is undone.
//
// # Registration
//
// pathmgr_link needs root on QNX 8.0 (as uid 1000 it fails with EPERM).
// Every path is registered with PATHMGR_FLAG_SELF, without which the
// registering process's own open or stat of the path does not reach it;
// a Handler must therefore not open its own path from inside a request.
// A directory is registered with PATHMGR_FLAG_DIR too. The handle given to
// pathmgr_link arrives in every connect message for the path (facts.c,
// "pathmgr-handle"), which is how one channel serves several paths.
// Removing a path is a close of its link ID (pathmgr_unlink fails with
// ENOSYS for it); every path also disappears when the process ends.
package resmgr
