// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package timer

import (
	"syscall"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/internal/nto"
)

// Info returns what TimerInfo_r reports about t, with the tolerance in
// Otime.Interval_nsec (_NTO_TI_REPORT_TOLERANCE).
func (t *Timer) Info() (nto.TimerInfo, error) {
	var info nto.TimerInfo
	t.mu.RLock()
	defer t.mu.RUnlock()
	if t.closed {
		return info, ErrClosed
	}
	if _, e := nto.TimerInfoOf(0, t.id, nto.NTO_TI_REPORT_TOLERANCE, &info); e != 0 {
		return info, errnoErr("TimerInfo", e)
	}
	return info, nil
}

// Qtime returns the time entry of the system page.
func Qtime() nto.QtimeEntry { return qtime() }

// Getres returns the resolution of clock c (clock_getres).
func Getres(c Clock) (nto.Timespec, syscall.Errno) {
	var ts nto.Timespec
	e := nto.ClockGetres(int32(c), &ts)
	return ts, e
}
