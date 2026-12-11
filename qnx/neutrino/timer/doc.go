// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package timer gives Go programs on QNX OS 8.0 kernel timers that
// deliver pulses, and the cycle counter of the CPU.
//
// A Timer is a POSIX timer of the process (timer_create) on Monotonic or
// Realtime. Each time it expires, the kernel sends the pulse of a
// neutrino.Event to a channel, so a server receives its ticks with
// Channel.Receive like any other pulse:
//
//	ev := neutrino.PulseEvent(conn, 40, tickCode, 0)
//	tm, err := timer.New(timer.Monotonic, &ev)
//	...
//	err = tm.Set(time.Millisecond, time.Millisecond)
//
// The pulse comes at the priority of the event. A receiving thread on a
// channel without ChannelFixedPriority takes that priority. A pulse with
// neutrino.SenderPriority comes at the priority the process started with,
// not at that of the thread that created or armed the timer
// (TestPulsePriority, also run with "on -p 15" and "on -p 5f").
//
// # Resolution
//
// The kernel handles a timer at the clock tick after its expiry.
// TickPeriod reports the tick, 1 ms on the QNX 8.0 targets, as do
// clock_getres and the system page (TestClock). A periodic timer of 1 ms
// therefore wakes its receiver up to a tick late, and an interval shorter
// than the tick yields at most one pulse per tick (TestHighResolution).
//
// SetTolerance with a tolerance above 0 and below the tick makes a
// high-resolution timer. The kernel then handles it at its expiry, and
// an interval of a quarter tick yields more than one pulse per tick
// (TestHighResolution). A high-resolution timer needs the
// ability PROCMGR_AID_HIGH_RESOLUTION_TIMER, which root has. User 1000
// gets EPERM. A tolerance of a tick or more needs no ability and does not
// change the resolution.
//
// TestLateness measures how late the pulses of a periodic timer arrive
// after the expiry they stand for, for the tolerances of its -tolerances
// flag, received by a goroutine at a raised FIFO priority, and logs the
// minimum, median, 99th percentile and maximum. A high-resolution
// tolerance lowers the median and the 99th percentile, because the tick
// no longer adds to them. Status reports the tolerance and whether the
// timer is a high-resolution timer.
//
// When the kernel handles an expiry of a periodic timer after the next
// one is due, it sends one pulse, leaves out the expiries that have
// passed and continues one interval after the time it handled the late
// one. The overrun count stays 0 (TestPastStart). When the receiver is
// late but the kernel is not, a pulse waits on the channel for each
// expiry, and the overrun count stays 0 as well (TestBacklog).
//
// # Cycles
//
// Cycles reads the cycle counter of the CPU directly and makes no kernel
// call. It counts CyclesPerSecond per second, which the package reads
// from the time entry of the system page. TestCycles compares the two
// rates over 300 ms and logs what a call of Cycles and of Monotonic.Now
// costs. Cycles is about ten times cheaper.
package timer
