// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package resmgr implements a QNX resource manager in Go. It registers
// path names with the process manager and answers the I/O messages that
// the C library sends to the server of those paths. These messages come
// from open, read, write, fstat, lseek, readdir, unlink, mkdir, rename and
// close. Ordinary programs can then use the paths like files and
// directories. Such programs include cat, ls, find, cd and rm, the
// redirections of the shell, and the os package of Go.
//
// The resource-manager framework of QNX, made of resmgr_attach, dispatch_*
// and iofunc_*, is a C library. This package does not use it, so that a
// server builds with CGO_ENABLED=0 and needs no C compiler. It speaks the
// protocol of sys/iomsg.h itself, on top of package neutrino. pathmgr_link
// registers the paths for a channel, and receive loops answer these
// messages:
//
//   - _IO_CONNECT, for open, stat, access, unlink, mknod and rename
//   - _IO_READ, for data and for directory entries
//   - _IO_WRITE, _IO_STAT, _IO_LSEEK, _IO_DUP and _IO_CLOSE
//   - _IO_DEVCTL, _IO_PATHCONF and the attribute changes
//   - the disconnect and unblock pulses of the kernel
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
// The Server keeps the offset of every open. A write on a descriptor with
// O_APPEND, as in echo x >> FILE, goes to the end of the file, which is
// the Size that Stat reports (TestAppend).
//
// A Handler that is also a DirHandler serves a directory tree. Its Lookup
// method resolves the names below its path, one component at a time, and
// its ReadDir method lists them. The optional Creator, Remover, DirMaker
// and Renamer interfaces let clients create, remove and rename entries.
// One Server serves any number of paths on one channel (NewServer, Link).
//
// # Messages
//
// On QNX 8.0, the programs of the target send the messages below. The
// resource manager qnx/tests/neutrino/dirfacts.c, built on the C
// framework, shows them, and so do gostats -trace and memdir -trace. The
// script scripts/neutrino-check.sh runs all three.
//
//   - cat FILE sends _IO_CONNECT of subtype _IO_CONNECT_OPEN with read
//     access. It then sends _IO_READ until a reply of 0 bytes, and
//     _IO_CLOSE.
//   - The shell built-in echo x > FILE sends an _IO_CONNECT open for
//     writing with O_CREAT|O_TRUNC, and _IO_DEVCTL DCMD_CHR_ISATTY. It
//     then sends _IO_DUP onto descriptor 1 and _IO_CLOSE of the original
//     descriptor. Last come _IO_WRITE and _IO_CLOSE.
//   - stat() and ls -l FILE send one _IO_CONNECT of subtype
//     _IO_CONNECT_COMBINE_CLOSE. It carries an _IO_STAT of format
//     _STAT_FORM_T64_2008 after the path, and the answer is a struct stat.
//     lstat() sends the same with mode S_IFLNK in the connect message.
//   - opendir() and ls DIR send a stat as above, then an _IO_CONNECT open
//     with read access and with eflag
//     _IO_CONNECT_EFLAG_DIR|_IO_CONNECT_EFLAG_DOT. They then send
//     _IO_READ with xtype _IO_XTYPE_READDIR until a reply of 0 bytes, and
//     _IO_CLOSE. ls stats every entry, "." included. rewinddir sends
//     _IO_LSEEK to 0.
//   - cd DIR (chdir) and access() send a stat, then an
//     _IO_CONNECT_COMBINE_CLOSE without a combined message. That message
//     only asks whether the path can be opened.
//   - find DIR sends the above for every directory, recursively, with a
//     stat of "DIR/." and "DIR/..".
//   - rm and rmdir send a stat and an access check, then _IO_CONNECT of
//     subtype _IO_CONNECT_UNLINK. The mode is S_IFLNK for unlink and
//     S_IFDIR for rmdir.
//   - mkdir sends _IO_CONNECT_MKNOD with mode S_IFDIR|perm.
//   - mv sends _IO_CONNECT_RENAME with extra type _IO_CONNECT_EXTRA_RENAME.
//     The new name is the path, and the old name follows it,
//     NUL-terminated.
//   - When a program starts with FILE as a descriptor, as in cmd < FILE,
//     the child process sends _IO_DUP naming the connection of the parent.
//
// open(O_DIRECTORY) sends only a stat. The C library makes a directory
// descriptor that has no open on the server (dirfacts.c). In a Go
// program, os.ReadDir lists a directory with _IO_XTYPE_READDIR reads as
// above (TestDir). A read(2) of a directory
// descriptor, such as syscall.Read on a descriptor from syscall.Open,
// fails with ENOSYS before any message reaches the server.
//
// A directory read returns struct dirent records, as a qnx6 file system
// does. Each record is 8-byte aligned, "." and ".." come first, and
// d_offset is the position of the next entry. The records are byte for
// byte those of the C framework's server in dirfacts.c, and
// neutrino-check.sh compares them.
//
// Every message not listed above is answered with ENOSYS, as the C
// framework does for a message that has no handler. The exceptions are:
//
//   - _IO_DEVCTL gets ENOTTY, except the requests that fcntl sends and
//     those that a Devctler answers. isatty asks with DCMD_CHR_ISATTY and
//     so gets ENOTTY.
//   - _IO_PATHCONF, which fpathconf and pathconf send, gets the answers
//     of the C framework's iofunc_pathconf (TestCalls).
//   - An open of a name below a file gets ENOENT.
//   - The Handler interfaces document further cases.
//
// For a connect message that gets ENOSYS, such as unlink or rename, the C
// library then asks the next server responsible for the path. The caller
// sees the answer of that server, so rm of a path in /dev fails with
// ENOENT (TestOS).
//
// # Waiting, poll and select
//
// A File that implements Pollable can make its readers and writers wait.
// Its Read and Write return ErrWouldBlock, and Poll reports when they
// would not. The Server then does the following:
//
//   - It blocks the reads and writes of descriptors opened without
//     O_NONBLOCK, and answers EAGAIN to the others.
//   - It answers fcntl(F_GETFL) and fcntl(F_SETFL), which arrive as
//     _IO_DEVCTL DCMD_ALL_GETFLAGS and DCMD_ALL_SETFLAGS.
//   - It serves I/O notification (_IO_NOTIFY).
//
// With these, poll(), select() and ionotify() of a C client work on the
// path. Package os registers a descriptor of the path with the poller of
// the Go runtime, which gives read deadlines and blocks goroutines
// without blocking threads. The messages are those that
// qnx/tests/neutrino/notifyfacts.c records against iofunc_notify of the C
// framework (see Pollable). A File that is not Pollable gets ENOSYS for
// _IO_NOTIFY, as /dev/null does. Package os then uses blocking I/O.
//
// # Attributes
//
// The Server accepts chmod, chown, utime and touch, through a path or a
// descriptor, as the defaults of the C framework do. They arrive as
// _IO_CHMOD, _IO_CHOWN, _IO_UTIME and _IO_UTIME64 messages, alone or
// combined with a connect message. Programs that make these calls in
// passing then work, such as touch, cp -p and mv between directories. A
// Handler that keeps the changes implements AttrSetter. Otherwise they
// change nothing that stat reports. The client needs the permission
// described below.
//
// # Permissions
//
// The Server checks the user and group IDs of the client against the
// Info of the path, where the defaults of the C framework check them.
// ConnectClientInfo reports the IDs and the supplementary groups. The
// rules are those of iofunc_check_access, and TestAccess compares the
// answers with those of a C server:
//
//   - An open needs read, write or exec permission, as it asks for them.
//     An open that asks for none, as stat makes, needs no permission.
//     access(2) checks with the real IDs, eaccess(2) with the effective
//     ones.
//   - The owner bits of the mode apply to the owner of the file. The group
//     bits apply to a client whose group or supplementary group is that of
//     the file. The other bits apply to everyone else.
//   - Root passes every check, except exec of a file without an x bit.
//     The abilities iofunc/read, iofunc/exec, iofunc/chown and iofunc/dup
//     (procmgr_ability) grant what they name.
//   - A new name (open with O_CREAT, mkdir), unlink, rmdir and rename
//     need write permission on the directory (TestDirAccess). The
//     directories of the path need no search permission, as with the C
//     framework.
//   - chmod and utime with given times need the owner or root, and others
//     get EPERM. utime to the present time, as touch makes, also passes
//     with write permission.
//   - chown needs the ability iofunc/chown, which root holds. The owner
//     may set the group to one of their own groups without it. The C
//     framework lets a client that is not the owner do that too. The
//     Server does not.
//   - A process may take over an open with _IO_DUP if it opened it, if it
//     is a child that inherits the descriptor through fork or
//     posix_spawn, if it got the descriptor through dupfd, or if it holds
//     the ability iofunc/dup (TestDupVerify). Others get EACCES.
//
// A Handler that leaves Info.UID and Info.GID at 0 serves paths that root
// owns. Options.NoAccessCheck turns the checks off, except that of
// _IO_DUP. The Handlers then decide alone, with OpenRequest.Cred or
// neutrino.ServerConnectionID.ClientInfo.
//
// # Concurrency
//
// Serve receives on the goroutine that calls it. It may be called on
// several goroutines. Each request is handled on a separate goroutine, so
// Handler methods may be called concurrently. Options.InheritPriority
// changes this (see Priorities).
//
// Requests on the same open file are handled one at a time. The open file
// is one File, shared by all descriptors that dup created from it. A File
// therefore needs no locking, and the file offset advances atomically.
// There are two exceptions. A read or write of a Pollable file lets the
// other requests through while it waits, and the flags of fcntl are
// answered immediately. Requests from one client thread are handled in
// the order the thread sends them, because it waits for each reply.
// Nothing else is ordered (TestServeConcurrent).
//
// File.Close is called once. It runs after the last descriptor that
// refers to the open is closed or its process ends, and after every
// request on the open has returned.
//
// The context passed to Handler and File methods is cancelled when the
// Server is closed. It is also cancelled when the client asks to be
// unblocked, because of a signal or a timeout while it waits, or because
// its process is killed. The kernel keeps a killed client until the
// server replies (facts.c, "kill-reply-blocked"). Methods that may block
// must return when the context is done, and the client then gets EINTR
// (TestUnblock). With several Serve goroutines, one of them may receive
// the unblock pulse before another has registered the request it belongs
// to. The Server keeps such a pulse and cancels the request when it
// registers (TestUnblockRace).
//
// The state of a client is dropped when its disconnect pulse arrives,
// before its server connection is detached (see "Clients that go away" in
// package neutrino). A new client with the same scoid cannot find the old
// state. An open whose reply cannot be sent is undone. This happens
// when the client went away while it waited.
//
// # Priorities
//
// By default the channel of a Server has neutrino.ChannelFixedPriority, so
// a thread that receives a request keeps its own priority. The channel
// that dispatch_create makes for a C resource manager lacks that flag.
// Its thread handles each request at the priority of the client thread
// that sent it (TestInheritPriority). Options.InheritPriority gives a Go
// Server the same. Each Serve goroutine then locks itself to its thread
// and handles every request it receives before it receives the next one.
// This has two consequences:
//
//   - A request that waits, such as a read of a Pollable File, holds up
//     its Serve goroutine. Unblock pulses need another Serve goroutine to
//     arrive. Run one Serve goroutine more than the number of requests
//     that may wait at the same time.
//   - The priority belongs to the thread. Goroutines that a request starts
//     or waits for do not get it, and the locks and channels of Go do not
//     pass it on.
//
// # Registration
//
// pathmgr_link needs root on QNX 8.0. As uid 1000, it fails with EPERM.
// Every path is registered with PATHMGR_FLAG_SELF. Without that flag, an
// open or stat of the path by the registering process does not reach the
// process (facts.c, "pathmgr"). With the flag such an open is a request
// like any other. A Handler that opens a path it serves from inside a
// request waits until another Serve goroutine answers it. A directory is
// registered with
// PATHMGR_FLAG_DIR too. The handle given to pathmgr_link arrives in every
// connect message for the path (facts.c, "pathmgr-handle"). This is how
// one channel serves several paths. A path is removed by a close of its
// link ID, because pathmgr_unlink fails with ENOSYS for it. Every path
// also disappears when the process ends.
package resmgr
