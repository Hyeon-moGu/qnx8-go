// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package nto

import (
	"testing"
	"unsafe"
)

// The comparisons of TestLayoutTimer, made by the compiler: a difference
// other than 0 indexes [1]struct{} out of range or overflows uintptr, so
// go vet and go test fail to compile the package for a GOARCH where Go
// and C disagree. gen-neutrino.sh runs go vet for both.
var (
	layoutTs  Timespec
	layoutIts Itimerspec
	layoutIt  Itimer
	layoutTi  TimerInfo
	layoutCp  Clockperiod
	layoutSi  SyspageEntryInfo
	layoutQ   QtimeEntry
)

var _ = [...]struct{}{
	[1]struct{}{}[unsafe.Sizeof(int32(0))-TIMER_T_SIZE],
	[1]struct{}{}[unsafe.Sizeof(int32(0))-CLOCKID_T_SIZE],
	[1]struct{}{}[unsafe.Sizeof(layoutTs)-TIMESPEC_SIZE],
	[1]struct{}{}[unsafe.Offsetof(layoutTs.Nsec)-TIMESPEC_NSEC_OFF],
	[1]struct{}{}[unsafe.Sizeof(layoutIts)-ITIMERSPEC_SIZE],
	[1]struct{}{}[unsafe.Offsetof(layoutIts.Interval)-ITIMERSPEC_INTERVAL_OFF],
	[1]struct{}{}[unsafe.Sizeof(layoutIt)-ITIMER_SIZE],
	[1]struct{}{}[unsafe.Offsetof(layoutIt.Interval_nsec)-ITIMER_INTERVAL_OFF],
	[1]struct{}{}[unsafe.Sizeof(layoutTi)-TIMER_INFO_SIZE],
	[1]struct{}{}[unsafe.Offsetof(layoutTi.Otime)-TIMER_INFO_OTIME_OFF],
	[1]struct{}{}[unsafe.Offsetof(layoutTi.Flags)-TIMER_INFO_FLAGS_OFF],
	[1]struct{}{}[unsafe.Offsetof(layoutTi.Clockid)-TIMER_INFO_CLOCKID_OFF],
	[1]struct{}{}[unsafe.Offsetof(layoutTi.Overruns)-TIMER_INFO_OVERRUNS_OFF],
	[1]struct{}{}[unsafe.Offsetof(layoutTi.Event)-TIMER_INFO_EVENT_OFF],
	[1]struct{}{}[unsafe.Sizeof(layoutCp)-CLOCKPERIOD_SIZE],
	[1]struct{}{}[unsafe.Sizeof(layoutSi)-SYSPAGE_INFO_SIZE],
	[1]struct{}{}[unsafe.Offsetof(layoutSi.Size)-SYSPAGE_INFO_SIZE_OFF],
	[1]struct{}{}[unsafe.Sizeof(layoutQ)-QTIME_SIZE],
	[1]struct{}{}[unsafe.Offsetof(layoutQ.Cycles_per_sec)-QTIME_CPS_OFF],
	[1]struct{}{}[unsafe.Offsetof(layoutQ.Nsec_inc)-QTIME_NSEC_INC_OFF],
	[1]struct{}{}[unsafe.Offsetof(layoutQ.Flags)-QTIME_FLAGS_OFF],
	[1]struct{}{}[unsafe.Offsetof(layoutQ.Tick_period_cc)-QTIME_TICK_CC_OFF],
}

// TestLayoutTimer compares the Go layouts of the timer, clock and system
// page structures with the sizes and offsets that the C compiler gave for
// them when ztypes_qnx_$GOARCH.go was generated. qnx/tests/neutrino/sizes.c
// does not print these structures.
func TestLayoutTimer(t *testing.T) {
	var ts Timespec
	var its Itimerspec
	var it Itimer
	var ti TimerInfo
	var cp Clockperiod
	var si SyspageEntryInfo
	var q QtimeEntry
	for _, c := range []struct {
		name    string
		goValue uintptr
		cValue  uintptr
	}{
		{"sizeof(timer_t)", unsafe.Sizeof(int32(0)), TIMER_T_SIZE},
		{"sizeof(clockid_t)", unsafe.Sizeof(int32(0)), CLOCKID_T_SIZE},
		{"sizeof(struct timespec)", unsafe.Sizeof(ts), TIMESPEC_SIZE},
		{"offsetof(tv_nsec)", unsafe.Offsetof(ts.Nsec), TIMESPEC_NSEC_OFF},
		{"sizeof(struct itimerspec)", unsafe.Sizeof(its), ITIMERSPEC_SIZE},
		{"offsetof(it_interval)", unsafe.Offsetof(its.Interval), ITIMERSPEC_INTERVAL_OFF},
		{"sizeof(struct _itimer)", unsafe.Sizeof(it), ITIMER_SIZE},
		{"offsetof(interval_nsec)", unsafe.Offsetof(it.Interval_nsec), ITIMER_INTERVAL_OFF},
		{"sizeof(struct _timer_info)", unsafe.Sizeof(ti), TIMER_INFO_SIZE},
		{"offsetof(otime)", unsafe.Offsetof(ti.Otime), TIMER_INFO_OTIME_OFF},
		{"offsetof(flags)", unsafe.Offsetof(ti.Flags), TIMER_INFO_FLAGS_OFF},
		{"offsetof(clockid)", unsafe.Offsetof(ti.Clockid), TIMER_INFO_CLOCKID_OFF},
		{"offsetof(overruns)", unsafe.Offsetof(ti.Overruns), TIMER_INFO_OVERRUNS_OFF},
		{"offsetof(event)", unsafe.Offsetof(ti.Event), TIMER_INFO_EVENT_OFF},
		{"sizeof(struct _clockperiod)", unsafe.Sizeof(cp), CLOCKPERIOD_SIZE},
		{"sizeof(syspage_entry_info)", unsafe.Sizeof(si), SYSPAGE_INFO_SIZE},
		{"offsetof(entry_size)", unsafe.Offsetof(si.Size), SYSPAGE_INFO_SIZE_OFF},
		{"sizeof(struct qtime_entry)", unsafe.Sizeof(q), QTIME_SIZE},
		{"offsetof(cycles_per_sec)", unsafe.Offsetof(q.Cycles_per_sec), QTIME_CPS_OFF},
		{"offsetof(nsec_inc)", unsafe.Offsetof(q.Nsec_inc), QTIME_NSEC_INC_OFF},
		{"offsetof(flags)", unsafe.Offsetof(q.Flags), QTIME_FLAGS_OFF},
		{"offsetof(tick_period_cc)", unsafe.Offsetof(q.Tick_period_cc), QTIME_TICK_CC_OFF},
	} {
		if c.goValue != c.cValue {
			t.Errorf("%s: Go %d, C %d", c.name, c.goValue, c.cValue)
		}
	}
}
