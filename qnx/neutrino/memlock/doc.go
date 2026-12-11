// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package memlock calls mlockall and munlockall for a Go program on QNX
// OS 8.0.
//
// A real-time program locks its memory so that no page fault delays it:
//
//	if err := memlock.LockAll(memlock.Current | memlock.Future); err != nil {
//		log.Fatal(err)
//	}
//
// On QNX 8.0 the call changes nothing that a Go program can measure. The
// kernel commits anonymous memory when it is mapped, and the memory of a
// process is resident before and after the call. LockAll with Current,
// Future or both succeeds for root in a few microseconds. The memory in
// use (rss and anon_rsv of /proc/self/vmstat) is the same after it. The
// program then still grows its heap by 200 MB, starts goroutines that
// block in system calls (and so threads), and collects garbage. UnlockAll
// succeeds and changes the memory in use neither (TestLockAll). Under a
// data limit (ulimit -d) a locked program runs out of memory near the
// limit, as one that is not locked does (TestDataLimit).
//
// LockAll needs privilege. A process of user 1000, started with
// "on -u 1000:1000", gets EPERM. UnlockAll succeeds for it
// (TestUnprivileged).
//
// No measurement of a Go program differed with the call, and no
// combination of flags did harm. A program that ports code from a system
// where mlockall matters can call LockAll unchanged.
package memlock
