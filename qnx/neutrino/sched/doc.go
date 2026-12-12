// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package sched reads and sets the scheduling of the calling thread on
// QNX OS 8.0: its policy, its priority and its runmask, the set of CPUs
// it may run on.
//
// The functions act on the thread that calls them. A goroutine moves
// between threads unless runtime.LockOSThread locks it to one. Run locks
// the calling goroutine, gives its thread a policy and a priority, calls a
// function and puts the thread back:
//
//	err := sched.Run(sched.FIFO, 30, func() {
//		for {
//			// receive, work and reply at FIFO priority 30
//		}
//	})
//
// Get, Set, SetRunMask and RunMask are for a goroutine that has locked
// itself. They are SchedGet_r, SchedSet_r and
// ThreadCtl(_NTO_TCTL_RUNMASK_GET_AND_SET_INHERIT) for the calling
// thread. Errors wrap a syscall.Errno in an *os.SyscallError that names
// the call, so errors.Is(err, syscall.EPERM) tests for one.
//
// # What runs at the priority
//
// Only the locked thread has the priority. The runtime on qnx creates
// each of its threads with the policy and the priority that the main
// thread had when the process started, not with those of the thread that
// asks for it. So the threads that run the other goroutines, those of the
// garbage collector and those the runtime creates later keep the priority
// the process started with, also while a locked thread runs at another.
// Goroutines that the function of Run starts run on those threads.
// TestRuntimeThreads shows it for a locked goroutine. While the goroutine
// runs locked at FIFO 10 above the start priority, 64 goroutines block in
// nanosleep and the garbage collector runs. The runtime creates new
// threads meanwhile, and SchedGet_r and pidin show every thread but the
// locked one at the start values, RR 10 for a program started from a
// shell over ssh. For a locked thread the runtime has another thread
// create the new ones, so this test alone does not tell the rule from
// inheritance. The program qnx/tests/threadprio of this repository does:
// its threads are raised by a client they serve while they ask for new
// threads.
//
// The garbage collector stops the world twice in each cycle, and the
// world stops only when every goroutine has stopped, the locked one among
// them. TestStopTheWorld runs garbage collections while a goroutine locked
// at a raised FIFO priority loops for 300 ms. The collections complete,
// so each stopped the loop.
//
// # Priorities and privileges
//
// On QNX 8.0 a process of root may use priorities 1 to 253 with FIFO,
// RoundRobin and Other. A process of another user may use 1 to 63.
// PriorityRange reports these ranges. Above them, Set fails with EINVAL
// for root and with EPERM for another user. Priority 0 fails with EINVAL
// for both (TestSetLimits). TestUnprivileged runs the tests again as user
// 1000 with "on -u 1000:1000". Get, PriorityRange, Run at 1 to 63,
// RunMask and SetRunMask need no privilege.
//
// # Runmask
//
// On QNX 8.0 a runmask must match a cluster, a group of CPUs that the
// system predefines or the startup program defines (ThreadCtl in the C
// Library Reference). On the 4-CPU QEMU targets SetRunMask accepts each
// single CPU and all four CPUs. Each of the ten masks of two or three
// CPUs fails with EINVAL and leaves the runmask as it was. TestRunMask
// tries every set of CPUs and logs the answer. It requires only that
// single CPUs and all CPUs are accepted, because a system with other
// clusters accepts more. SetRunMask leaves
// the inherit mask alone, and it restricts only the calling thread. While
// the locked thread of TestRuntimeThreads runs on one CPU, the goroutines
// on the other threads read the runmask of all CPUs.
package sched
