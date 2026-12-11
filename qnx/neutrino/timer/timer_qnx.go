// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package timer

import (
	"errors"
	"os"
	"strconv"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino"
	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/internal/nto"
)

// Clock is a clock that a Timer counts on (clockid_t).
type Clock int32

const (
	// Monotonic is CLOCK_MONOTONIC, which counts from boot and is never
	// set.
	Monotonic Clock = nto.CLOCK_MONOTONIC
	// Realtime is CLOCK_REALTIME, the time of day.
	Realtime Clock = nto.CLOCK_REALTIME
)

func (c Clock) String() string {
	switch c {
	case Monotonic:
		return "MONOTONIC"
	case Realtime:
		return "REALTIME"
	}
	return "Clock(" + strconv.Itoa(int(c)) + ")"
}

// Now returns the time of clock c (clock_gettime), for Monotonic the time
// since boot and for Realtime the time since the Unix epoch. It is the
// time base of SetAt. It returns 0 for a clock that clock_gettime does
// not know.
func (c Clock) Now() time.Duration {
	var ts nto.Timespec
	if nto.ClockGettime(int32(c), &ts) != 0 {
		return 0
	}
	return time.Duration(ts.Sec)*time.Second + time.Duration(ts.Nsec)
}

func errnoErr(op string, e syscall.Errno) error {
	return os.NewSyscallError(op, e)
}

// ErrClosed is returned by the methods of a Timer after Close.
var ErrClosed = errors.New("timer: timer closed")

// A Timer is a kernel timer of the process that delivers an event, a
// pulse, each time it expires. Its methods are safe for concurrent use.
type Timer struct {
	// mu is held for reading by every call that uses the timer ID, and
	// for writing by Close, after which the ID may belong to another
	// timer.
	mu     sync.RWMutex
	closed bool
	id     int32
	clock  Clock
}

// New creates a timer on clock c that delivers ev when it expires
// (timer_create). ev is a pulse event made with neutrino.PulseEvent for
// a connection to a channel of this process. The timer is not armed. Set
// or SetAt arms it.
//
// The event does not need to be registered with Event.Register. A
// registered one works as well (TestEvents). The pulse arrives with the
// code, the value and the priority of the event, and Pulse.SCOID is the
// server connection of the channel that the connection reaches.
func New(c Clock, ev *neutrino.Event) (*Timer, error) {
	var raw nto.Sigevent
	b, err := ev.AppendBinary(make([]byte, 0, unsafe.Sizeof(raw)))
	if err != nil {
		return nil, err
	}
	copy(unsafe.Slice((*byte)(unsafe.Pointer(&raw)), unsafe.Sizeof(raw)), b)
	id, e := nto.TimerCreate(int32(c), &raw)
	if e != 0 {
		return nil, errnoErr("timer_create", e)
	}
	return &Timer{id: id, clock: c}, nil
}

// ID returns the timer ID (timer_t), as pidin shows it.
func (t *Timer) ID() int { return int(t.id) }

// Clock returns the clock of the timer.
func (t *Timer) Clock() Clock { return t.clock }

func timespec(d time.Duration) nto.Timespec {
	return nto.Timespec{Sec: int64(d / time.Second), Nsec: int64(d % time.Second)}
}

func duration(ts nto.Timespec) time.Duration {
	return time.Duration(ts.Sec)*time.Second + time.Duration(ts.Nsec)
}

// settime calls timer_settime with the timer held.
func (t *Timer) settime(flags uint32, value, old *nto.Itimerspec) error {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if t.closed {
		return ErrClosed
	}
	if e := nto.TimerSettime(t.id, flags, value, old); e != 0 {
		return errnoErr("timer_settime", e)
	}
	return nil
}

// Set arms the timer to expire first after the duration first and then
// every interval (timer_settime). An interval of 0 makes it expire once.
// Set replaces an earlier setting. first must be positive and interval
// not negative, else Set fails with EINVAL. Stop disarms the timer.
func (t *Timer) Set(first, interval time.Duration) error {
	if first <= 0 || interval < 0 {
		return errnoErr("timer_settime", syscall.EINVAL)
	}
	v := nto.Itimerspec{Value: timespec(first), Interval: timespec(interval)}
	return t.settime(0, &v, nil)
}

// SetAt arms the timer to expire first at the time at of its clock and
// then every interval (timer_settime with TIMER_ABSTIME). The time is in
// the terms of Clock.Now: for Monotonic the time since boot, for Realtime
// the time since the Unix epoch. A time that has passed makes the timer
// expire at once. at must be positive and interval not negative, else
// SetAt fails with EINVAL.
//
// A periodic timer set this way expires at at + k*interval. A program
// that knows those times can measure how late each pulse arrives.
func (t *Timer) SetAt(at, interval time.Duration) error {
	if at <= 0 || interval < 0 {
		return errnoErr("timer_settime", syscall.EINVAL)
	}
	v := nto.Itimerspec{Value: timespec(at), Interval: timespec(interval)}
	return t.settime(nto.TIMER_ABSTIME, &v, nil)
}

// Stop disarms the timer. A pulse that it delivered before is not taken
// back. A stopped timer can be armed again.
func (t *Timer) Stop() error {
	var v nto.Itimerspec
	return t.settime(0, &v, nil)
}

// SetTolerance sets the tolerance of the timer (timer_settime with
// TIMER_TOLERANCE): how late the kernel may let it expire. Status reports
// the tolerance. A tolerance of 0 removes it.
//
// A tolerance greater than 0 and smaller than the tick period makes the
// timer a high-resolution timer (_NTO_TI_HIGH_RESOLUTION). The kernel then
// expires the timer at its time instead of at the next clock tick
// (TestHighResolution). This needs the ability
// PROCMGR_AID_HIGH_RESOLUTION_TIMER, which a process of root has. Another
// user gets EPERM (TestTolerance). A tolerance of a tick period or more
// needs no ability.
//
// On an armed timer, a tolerance that would make the timer a
// high-resolution timer, or one that would end that, fails with EBUSY. A
// timer that is not armed, or was stopped, takes any tolerance
// (TestTolerance).
func (t *Timer) SetTolerance(d time.Duration) error {
	if d < 0 {
		return errnoErr("timer_settime", syscall.EINVAL)
	}
	v := nto.Itimerspec{Value: timespec(d)}
	return t.settime(nto.TIMER_TOLERANCE, &v, nil)
}

// Status is what the kernel reports about a timer (TimerInfo).
type Status struct {
	// Armed reports whether the timer is armed (_NTO_TI_ACTIVE).
	Armed bool
	// Next is the time of the next expiry, in the terms of Clock.Now,
	// also for a timer armed with Set. It is on Monotonic, except for a
	// timer that SetAt armed on Realtime, whose Next is on Realtime
	// (TestStatus). It is 0 for a timer that is not armed.
	Next time.Duration
	// Interval is the interval of the timer, 0 for one that expires once.
	Interval time.Duration
	// Tolerance is the tolerance of the timer, 0 if none was set.
	Tolerance time.Duration
	// HighResolution reports whether the tolerance makes the timer a
	// high-resolution timer (_NTO_TI_HIGH_RESOLUTION).
	HighResolution bool
}

// Status returns what the kernel reports about the timer
// (TimerInfo_r with _NTO_TI_REPORT_TOLERANCE).
func (t *Timer) Status() (Status, error) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if t.closed {
		return Status{}, ErrClosed
	}
	var info nto.TimerInfo
	if _, e := nto.TimerInfoOf(0, t.id, nto.NTO_TI_REPORT_TOLERANCE, &info); e != 0 {
		return Status{}, errnoErr("TimerInfo", e)
	}
	s := Status{
		Armed:          info.Flags&nto.NTO_TI_ACTIVE != 0,
		HighResolution: info.Flags&nto.NTO_TI_HIGH_RESOLUTION != 0,
		Tolerance:      time.Duration(info.Otime.Interval_nsec),
	}
	if s.Armed {
		s.Next = time.Duration(info.Itime.Nsec)
		s.Interval = time.Duration(info.Itime.Interval_nsec)
	}
	return s, nil
}

// Remaining returns the time until the timer next expires and its
// interval (timer_gettime). Both are 0 for a timer that is not armed.
// For a timer that is not a high-resolution timer, the time is a whole
// number of tick periods, up to a tick more or less than the exact time.
// Status.Next is exact (TestStatus).
func (t *Timer) Remaining() (next, interval time.Duration, err error) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if t.closed {
		return 0, 0, ErrClosed
	}
	var v nto.Itimerspec
	if e := nto.TimerGettime(t.id, &v); e != 0 {
		return 0, 0, errnoErr("timer_gettime", e)
	}
	return duration(v.Value), duration(v.Interval), nil
}

// Overruns returns the overrun count of the timer (timer_getoverrun).
func (t *Timer) Overruns() (int, error) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if t.closed {
		return 0, ErrClosed
	}
	n, e := nto.TimerGetoverrun(t.id)
	if e != 0 {
		return 0, errnoErr("timer_getoverrun", e)
	}
	return int(n), nil
}

// Close deletes the timer (timer_delete). Pulses that it delivered
// before stay queued on their channel. Later calls on the timer return
// ErrClosed.
func (t *Timer) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return ErrClosed
	}
	t.closed = true
	if e := nto.TimerDelete(t.id); e != 0 {
		return errnoErr("timer_delete", e)
	}
	return nil
}

// TickPeriod returns the period of the clock tick, as ClockPeriod_r
// reports it for CLOCK_REALTIME.
func TickPeriod() (time.Duration, error) {
	var p nto.Clockperiod
	if e := nto.ClockPeriodOf(nto.CLOCK_REALTIME, &p); e != 0 {
		return 0, errnoErr("ClockPeriod", e)
	}
	return time.Duration(p.Nsec), nil
}

// Cycles returns the free-running cycle counter of the CPU, as
// ClockCycles does in C: the time-stamp counter on x86_64 and the virtual
// counter CNTVCT_EL0 on aarch64. It counts CyclesPerSecond cycles per
// second and makes no kernel call.
func Cycles() uint64 { return nto.ClockCycles() }

var qtime = sync.OnceValue(func() nto.QtimeEntry {
	var q nto.QtimeEntry
	nto.SyspageQtime(&q)
	return q
})

// CyclesPerSecond returns the rate of Cycles, cycles_per_sec of the time
// entry of the system page (SYSPAGE_ENTRY(qtime) in sys/syspage.h). It
// returns 0 if the system page cannot be read.
func CyclesPerSecond() uint64 { return qtime().Cycles_per_sec }
