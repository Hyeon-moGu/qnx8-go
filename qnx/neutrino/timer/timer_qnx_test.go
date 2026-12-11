// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package timer_test

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino"
	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/internal/nto"
	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/sched"
	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/timer"
)

var (
	unprivUser = flag.String("unpriv", "1000:1000", "user and group that TestUnprivileged runs the tests as (on -u)")
	period     = flag.Duration("period", time.Millisecond, "interval of the timer of TestLateness")
	duration   = flag.Duration("duration", time.Second, "how long TestLateness runs each timer")
	tolerances = flag.String("tolerances", "none,10us", "the settings of TestLateness: none or a tolerance for SetTolerance, separated by commas")
)

// pulseCode is the code of the pulses of the timers of the tests.
const pulseCode = neutrino.PulseCodeMin + 3

// server is a channel of the test process and a connection to it, on
// which the timers of a test deliver their pulses.
type server struct {
	ch   *neutrino.Channel
	conn *neutrino.Connection
	buf  []byte
}

func newServer(t *testing.T, flags neutrino.ChannelFlags) *server {
	t.Helper()
	ch, err := neutrino.NewChannel(flags)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := neutrino.Connect(neutrino.LocalNode, 0, ch.ID())
	if err != nil {
		ch.Close()
		t.Fatal(err)
	}
	s := &server{ch: ch, conn: conn, buf: make([]byte, 64)}
	t.Cleanup(func() {
		s.conn.Close()
		s.ch.Close()
	})
	return s
}

// newTimer makes a timer on clock c that sends a pulse with code
// pulseCode, the value and the priority to s.
func (s *server) newTimer(t *testing.T, c timer.Clock, priority int, value int64) *timer.Timer {
	t.Helper()
	ev := neutrino.PulseEvent(s.conn, priority, pulseCode, value)
	tm, err := timer.New(c, &ev)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tm.Close() })
	return tm
}

// receive waits up to d for a pulse of a timer.
func (s *server) receive(d time.Duration) (neutrino.Pulse, error) {
	var m neutrino.Message
	for {
		if _, err := s.ch.ReceiveTimeout(s.buf, &m, d); err != nil {
			return neutrino.Pulse{}, err
		}
		if m.IsPulse() && m.Pulse.Code == pulseCode {
			return m.Pulse, nil
		}
		if !m.IsPulse() {
			m.Error(syscall.ENOSYS)
		}
	}
}

// drain receives the pulses that are queued and returns how many.
func (s *server) drain() int {
	n := 0
	for {
		if _, err := s.receive(0); err != nil {
			return n
		}
		n++
	}
}

func tick(t *testing.T) time.Duration {
	t.Helper()
	p, err := timer.TickPeriod()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// raised returns a FIFO priority 10 above that of the main thread, or the
// highest this process may use if that is lower.
func raised(t *testing.T) int {
	t.Helper()
	var sp nto.SchedParam
	if _, e := nto.SchedGet(0, 1, &sp); e != 0 {
		t.Fatal(e)
	}
	_, hi, err := sched.PriorityRange(sched.FIFO)
	if err != nil {
		t.Fatal(err)
	}
	return min(int(sp.Priority)+10, hi)
}

// TestClock reads the tick period in three ways and the time of both
// clocks.
func TestClock(t *testing.T) {
	p := tick(t)
	q := timer.Qtime()
	res, e := timer.Getres(timer.Monotonic)
	if e != 0 {
		t.Fatal(e)
	}
	t.Logf("TickPeriod %v, nsec_inc of the system page %v, clock_getres(CLOCK_MONOTONIC) %v; system page: cycles_per_sec %d, tick_period_cc %d, flags %#x", p, time.Duration(q.Nsec_inc), time.Duration(res.Nsec), q.Cycles_per_sec, q.Tick_period_cc, q.Flags)
	if p <= 0 || time.Duration(q.Nsec_inc) != p || time.Duration(res.Sec)*time.Second+time.Duration(res.Nsec) != p {
		t.Errorf("TickPeriod %v, nsec_inc %d and clock_getres %+v disagree", p, q.Nsec_inc, res)
	}
	m1 := timer.Monotonic.Now()
	w1 := time.Duration(time.Now().UnixNano())
	r := timer.Realtime.Now()
	w2 := time.Duration(time.Now().UnixNano())
	m2 := timer.Monotonic.Now()
	t.Logf("Monotonic.Now %v, Realtime.Now %v between time.Now %v and %v", m1, r, w1, w2)
	if m1 <= 0 || m2 < m1 || r < w1-time.Millisecond || r > w2+time.Millisecond {
		t.Errorf("Monotonic.Now %v then %v; Realtime.Now %v, time.Now %v and %v", m1, m2, r, w1, w2)
	}
	if c := timer.Clock(77); c.Now() != 0 || c.String() != "Clock(77)" {
		t.Errorf("Clock(77): Now %v, String %q", c.Now(), c.String())
	}
}

// TestCycles compares the rate of Cycles with CyclesPerSecond and
// measures what a call of Cycles and of Clock.Now costs.
func TestCycles(t *testing.T) {
	cps := timer.CyclesPerSecond()
	if cps == 0 {
		t.Fatal("CyclesPerSecond: 0")
	}
	c0, m0 := timer.Cycles(), timer.Monotonic.Now()
	time.Sleep(300 * time.Millisecond)
	c1, m1 := timer.Cycles(), timer.Monotonic.Now()
	rate := float64(c1-c0) / (m1 - m0).Seconds()
	dev := rate/float64(cps) - 1
	const n = 1000000
	s := timer.Monotonic.Now()
	var x uint64
	for range n {
		x |= timer.Cycles()
	}
	perCycles := (timer.Monotonic.Now() - s) / n
	const m = 100000
	s = timer.Monotonic.Now()
	for range m {
		timer.Monotonic.Now()
	}
	perNow := (timer.Monotonic.Now() - s) / m
	t.Logf("CyclesPerSecond %d, Cycles counted %.0f per second of CLOCK_MONOTONIC (%+.4f%%); one call of Cycles %v, of Monotonic.Now %v", cps, rate, 100*dev, perCycles, perNow)
	if dev > 0.01 || dev < -0.01 || x == 0 {
		t.Errorf("Cycles counts %.0f per second, CyclesPerSecond is %d", rate, cps)
	}
}

// TestEvents arms timers with an event that is not registered and with
// one registered with Event.Register, on both clocks. Each pulse must
// arrive with the code and the value of its event.
func TestEvents(t *testing.T) {
	s := newServer(t, neutrino.ServerFlags)
	for _, c := range []struct {
		clock    timer.Clock
		register bool
	}{{timer.Monotonic, false}, {timer.Monotonic, true}, {timer.Realtime, false}, {timer.Realtime, true}} {
		value := int64(1000 + len(c.clock.String()))
		ev := neutrino.PulseEvent(s.conn, 10, pulseCode, value)
		if c.register {
			if err := ev.Register(s.conn); err != nil {
				t.Fatal(err)
			}
		}
		tm, err := timer.New(c.clock, &ev)
		if err != nil {
			t.Fatalf("New(%v, registered %v): %v", c.clock, c.register, err)
		}
		at := c.clock.Now() + 5*time.Millisecond
		if err := tm.SetAt(at, 0); err != nil {
			t.Fatal(err)
		}
		p, err := s.receive(time.Second)
		late := c.clock.Now() - at
		t.Logf("clock %v, event registered %v: timer %d, pulse %+v %v, %v after the expiry", c.clock, c.register, tm.ID(), p, err, late)
		if err != nil || p.Value != value || late < 0 {
			t.Errorf("clock %v, registered %v: pulse %+v, %v, %v after the expiry", c.clock, c.register, p, err, late)
		}
		if tm.Clock() != c.clock {
			t.Errorf("Clock() = %v, want %v", tm.Clock(), c.clock)
		}
		tm.Close()
		if c.register {
			ev.Unregister()
		}
	}
}

// TestErrors checks the arguments that the methods refuse and the calls
// on a closed timer.
func TestErrors(t *testing.T) {
	s := newServer(t, neutrino.ServerFlags)
	ev := neutrino.PulseEvent(s.conn, 10, pulseCode, 0)
	if _, err := timer.New(timer.Clock(77), &ev); !errors.Is(err, syscall.EINVAL) {
		t.Errorf("New(Clock(77)): %v, want EINVAL", err)
	}
	tm := s.newTimer(t, timer.Monotonic, 10, 0)
	for _, c := range []struct {
		what string
		err  error
	}{
		{"Set(0, 1ms)", tm.Set(0, time.Millisecond)},
		{"Set(1ms, -1)", tm.Set(time.Millisecond, -1)},
		{"SetAt(0, 0)", tm.SetAt(0, 0)},
		{"SetAt(1ms, -1)", tm.SetAt(time.Millisecond, -1)},
	} {
		if !errors.Is(c.err, syscall.EINVAL) {
			t.Errorf("%s: %v, want EINVAL", c.what, c.err)
		}
	}
	if err := tm.SetTolerance(-1); !errors.Is(err, syscall.EINVAL) {
		t.Errorf("SetTolerance(-1): %v, want EINVAL", err)
	}
	if err := tm.Close(); err != nil {
		t.Fatal(err)
	}
	_, _, errRemaining := tm.Remaining()
	_, errOverruns := tm.Overruns()
	_, errStatus := tm.Status()
	for _, err := range []error{tm.Set(time.Millisecond, 0), tm.SetAt(time.Millisecond, 0), tm.Stop(), tm.SetTolerance(time.Millisecond), errRemaining, errOverruns, errStatus, tm.Close()} {
		if err != timer.ErrClosed {
			t.Errorf("after Close: %v, want ErrClosed", err)
		}
	}
}

// TestStatus reads Status and Remaining of a timer that is not armed,
// armed with Set and with SetAt, and stopped. After Set, Status.Next is on
// Monotonic for both clocks.
func TestStatus(t *testing.T) {
	s := newServer(t, neutrino.ServerFlags)
	for _, c := range []timer.Clock{timer.Monotonic, timer.Realtime} {
		tm := s.newTimer(t, c, 10, 0)
		st, err := tm.Status()
		if err != nil || st.Armed || st.Next != 0 {
			t.Errorf("%v, not armed: %+v %v", c, st, err)
		}
		now := timer.Monotonic.Now()
		if err := tm.Set(time.Hour, time.Minute); err != nil {
			t.Fatal(err)
		}
		st, err = tm.Status()
		rem, iv, _ := tm.Remaining()
		took := timer.Monotonic.Now() - now
		t.Logf("%v, Set(1h, 1m) at Monotonic %v: Status %+v, Next %v after the call; Remaining %v %v", c, now, st, st.Next-now, rem, iv)
		if err != nil || !st.Armed || st.Next < now+time.Hour || st.Next > now+took+time.Hour || st.Interval != time.Minute ||
			rem < time.Hour-took-tick(t) || rem > time.Hour+tick(t) || iv != time.Minute {
			t.Errorf("%v, after Set(1h, 1m) at Monotonic %v: %+v %v, Remaining %v %v", c, now, st, err, rem, iv)
		}
		at := c.Now() + time.Hour + 123456789
		if err := tm.SetAt(at, 2*time.Minute); err != nil {
			t.Fatal(err)
		}
		st, err = tm.Status()
		t.Logf("%v, SetAt(%v, 2m): Status %+v", c, at, st)
		if err != nil || !st.Armed || st.Next != at || st.Interval != 2*time.Minute {
			t.Errorf("%v, after SetAt(%v, 2m): %+v %v", c, at, st, err)
		}
		if err := tm.Stop(); err != nil {
			t.Fatal(err)
		}
		st, err = tm.Status()
		rem, iv, _ = tm.Remaining()
		if err != nil || st.Armed || rem != 0 || iv != 0 {
			t.Errorf("%v, stopped: %+v %v, Remaining %v %v", c, st, err, rem, iv)
		}
	}
	// Remaining of a running periodic timer, without a tolerance and, if
	// the process may set one, as a high-resolution timer. Remaining is
	// read 3 ms after each pulse, between two reads of Status.Next. A
	// sample in which the timer expired between the reads is left out.
	p := tick(t)
	for _, tol := range []time.Duration{0, p / 100} {
		tm := s.newTimer(t, timer.Monotonic, 10, 0)
		if tol > 0 {
			if err := tm.SetTolerance(tol); err != nil {
				t.Logf("uid %d: SetTolerance(%v): %v", os.Getuid(), tol, err)
				continue
			}
		}
		if err := tm.Set(10*time.Millisecond, 10*time.Millisecond); err != nil {
			t.Fatal(err)
		}
		var lines []string
		for range 3 {
			if _, err := s.receive(time.Second); err != nil {
				t.Fatal(err)
			}
			time.Sleep(3 * time.Millisecond)
			before := timer.Monotonic.Now()
			st1, _ := tm.Status()
			rem, _, _ := tm.Remaining()
			st2, _ := tm.Status()
			after := timer.Monotonic.Now()
			if st1.Next != st2.Next {
				lines = append(lines, "expired between the reads")
				continue
			}
			// At the time of the call, the timer had between hi and lo
			// left.
			hi, lo := st1.Next-before, st1.Next-after
			lines = append(lines, fmt.Sprintf("Remaining %v, Status.Next %v to %v after the call", rem, lo, hi))
			if tol == 0 && (rem%p != 0 || rem < lo-p || rem > hi+p) {
				t.Errorf("tolerance 0: Remaining %v is not %v to %v rounded to a tick period", rem, lo, hi)
			}
			if tol > 0 && (rem < lo || rem > hi) {
				t.Errorf("tolerance %v: Remaining %v, Status.Next %v to %v after the call", tol, rem, lo, hi)
			}
		}
		t.Logf("periodic 10ms timer, tolerance %v: %s", tol, strings.Join(lines, "; "))
		tm.Close()
		s.drain()
	}
}

// TestTolerance sets tolerances below, at and above the tick period on
// timers that are not armed, and reads them back with Status. Only a
// tolerance above 0 and below the tick period makes a high-resolution
// timer, and only a process of root may set it. Others get EPERM. Then
// it changes the tolerance of armed and stopped timers.
func TestTolerance(t *testing.T) {
	s := newServer(t, neutrino.ServerFlags)
	p := tick(t)
	root := os.Getuid() == 0
	for _, d := range []time.Duration{0, 1, 10 * time.Microsecond, p - 1, p, 2 * p} {
		tm := s.newTimer(t, timer.Monotonic, 10, 0)
		err := tm.SetTolerance(d)
		st, _ := tm.Status()
		t.Logf("uid %d: SetTolerance(%v): %v; Status: tolerance %v, high resolution %v", os.Getuid(), d, err, st.Tolerance, st.HighResolution)
		hr := d > 0 && d < p
		if hr && !root {
			if !errors.Is(err, syscall.EPERM) || st.Tolerance != 0 {
				t.Errorf("uid %d: SetTolerance(%v): %v, tolerance %v; want EPERM", os.Getuid(), d, err, st.Tolerance)
			}
			continue
		}
		if err != nil || st.Tolerance != d || st.HighResolution != hr {
			t.Errorf("SetTolerance(%v): %v; tolerance %v, high resolution %v", d, err, st.Tolerance, st.HighResolution)
		}
		tm.Close()
	}
	// from is the tolerance set before the timer is armed (-1 for none),
	// to the one set after. busy is whether that fails with EBUSY.
	for _, c := range []struct {
		from, to time.Duration
		stop     bool
		busy     bool
	}{
		{-1, 2 * p, false, false},
		{-1, 0, false, false},
		{2 * p, 3 * p, false, false},
		{-1, p / 100, false, true},
		{2 * p, p / 100, false, true},
		{p / 200, p / 100, false, false},
		{p / 200, 2 * p, false, true},
		{p / 200, 0, false, true},
		{-1, p / 100, true, false},
		{p / 200, 2 * p, true, false},
	} {
		hr := (c.from > 0 && c.from < p) || (c.to > 0 && c.to < p)
		if hr && !root {
			continue
		}
		tm := s.newTimer(t, timer.Monotonic, 10, 0)
		if c.from >= 0 {
			if err := tm.SetTolerance(c.from); err != nil {
				t.Fatal(err)
			}
		}
		if err := tm.Set(time.Hour, 0); err != nil {
			t.Fatal(err)
		}
		state := "armed"
		if c.stop {
			tm.Stop()
			state = "armed and stopped"
		}
		err := tm.SetTolerance(c.to)
		st, _ := tm.Status()
		t.Logf("tolerance %v, %s: SetTolerance(%v): %v; Status: tolerance %v, high resolution %v", c.from, state, c.to, err, st.Tolerance, st.HighResolution)
		if c.busy != errors.Is(err, syscall.EBUSY) || (err == nil && st.Tolerance != c.to) || (err != nil && st.Tolerance != max(c.from, 0)) {
			t.Errorf("tolerance %v, %s: SetTolerance(%v): %v, tolerance %v; want EBUSY %v", c.from, state, c.to, err, st.Tolerance, c.busy)
		}
		tm.Close()
	}
}

// count arms tm with interval, lets it run for about d while nothing
// receives, stops it, and returns how many pulses wait on the channel and
// for how long the timer ran.
func (s *server) count(t *testing.T, tm *timer.Timer, interval, d time.Duration) (int, time.Duration) {
	t.Helper()
	start := timer.Monotonic.Now()
	if err := tm.Set(interval, interval); err != nil {
		t.Fatal(err)
	}
	time.Sleep(d)
	if err := tm.Stop(); err != nil {
		t.Fatal(err)
	}
	ran := timer.Monotonic.Now() - start
	return s.drain(), ran
}

// TestHighResolution arms a periodic timer with an interval of a quarter
// of the tick period for 200 ms, once without a tolerance and once with a
// tolerance of a hundredth of the tick period, and counts the pulses the
// kernel sends. Nothing receives them meanwhile, so the count does not
// depend on how fast the receiver runs. Without the tolerance the kernel
// sends at most one pulse per tick. With it, it sends more.
func TestHighResolution(t *testing.T) {
	s := newServer(t, neutrino.ServerFlags)
	p := tick(t)
	interval := p / 4
	const d = 200 * time.Millisecond
	tm := s.newTimer(t, timer.Monotonic, 10, 0)
	n, ran := s.count(t, tm, interval, d)
	perTick := float64(n) / float64(ran/p)
	t.Logf("interval %v, no tolerance: %d pulses in %v, %.2f per tick", interval, n, ran, perTick)
	if n == 0 || perTick > 1.05 {
		t.Errorf("no tolerance: %d pulses in %v, want at most one per tick of %v", n, ran, p)
	}
	tm = s.newTimer(t, timer.Monotonic, 10, 0)
	if err := tm.SetTolerance(p / 100); err != nil {
		if os.Getuid() != 0 && errors.Is(err, syscall.EPERM) {
			t.Logf("uid %d: SetTolerance(%v): %v", os.Getuid(), p/100, err)
			return
		}
		t.Fatal(err)
	}
	hn, hran := s.count(t, tm, interval, d)
	hperTick := float64(hn) / float64(hran/p)
	t.Logf("interval %v, tolerance %v: %d pulses in %v, %.2f per tick", interval, p/100, hn, hran, hperTick)
	if hperTick < 1.5 || hperTick < 1.5*perTick {
		t.Errorf("tolerance %v: %.2f pulses per tick, without it %.2f", p/100, hperTick, perTick)
	}
}

// latenessStats describes the pulses of a periodic timer.
type latenessStats struct {
	pulses             int
	min, med, p99, max time.Duration // lateness of the matched pulses
	unmatched          int           // pulses that arrived before the expiry they were matched with
	moved              int           // times the kernel moved the schedule of the timer
	skipped            int           // expiries that the kernel left out
	longest            time.Duration // the longest time between two pulses
}

// lateness runs a periodic timer with the given interval for d, on a
// goroutine locked at a raised FIFO priority, and measures how late each
// pulse arrives after the expiry it stands for.
//
// The kernel keeps the schedule of a periodic timer while it handles each
// expiry before the next one is due. When it handles an expiry later than
// that, it delivers one pulse for it, leaves out the expiries that have
// passed and sets the next expiry one interval after the time it handled
// it (TestPastStart). Status.Next is the expiry the kernel handles next.
// lateness reads it after each pulse. When it has moved on by whole
// intervals, the kernel handled the expiries in between, one pulse each.
// When it has moved by anything else, the kernel moved the schedule. It
// handled the old Next, maybe some expiries of the old schedule after it,
// the last of them late, and left out the rest of the old schedule up to
// the new Next. The pulses stand for the handled expiries in order. A
// pulse that finds no handled expiry it can stand for stands for the next
// expiry of the old schedule. If that has not come yet, the pulse before
// stood for it, and this one for the expiry that pulse was matched with.
func (s *server) lateness(t *testing.T, tm *timer.Timer, interval, d time.Duration) latenessStats {
	t.Helper()
	n := int(d / interval)
	type pulse struct{ at, due time.Duration }
	pulses := make([]pulse, 0, n)
	var st latenessStats
	err := sched.Run(sched.FIFO, raised(t), func() {
		start := timer.Monotonic.Now() + 20*time.Millisecond
		if err := tm.SetAt(start, interval); err != nil {
			t.Error(err)
			return
		}
		var handled []time.Duration
		// old is the next expiry of the schedule the kernel last moved
		// away from, 0 before it moved one.
		next, prev, old := start, start-interval, time.Duration(0)
		for len(pulses) < n {
			if _, err := s.receive(time.Second); err != nil {
				t.Error(err)
				return
			}
			now := timer.Monotonic.Now()
			status, err := tm.Status()
			if err != nil {
				t.Error(err)
				return
			}
			if gap := status.Next - next; gap != 0 {
				if gap%interval == 0 {
					for e := next; e < status.Next; e += interval {
						handled = append(handled, e)
					}
				} else {
					handled = append(handled, next)
					st.moved++
					st.skipped += int((gap+interval-1)/interval) - 1
					old = next + interval
				}
				next = status.Next
			}
			due := prev + interval
			last := len(pulses) - 1
			switch {
			case len(handled) > 0 && handled[0] <= now:
				due, handled = handled[0], handled[1:]
			case old != 0 && old <= now && prev < old:
				due = old
				old += interval
				st.skipped--
			case old != 0 && last >= 0 && old <= pulses[last].at && prev <= now:
				pulses[last].due, due = old, prev
				old += interval
				st.skipped--
			}
			pulses = append(pulses, pulse{now, due})
			prev = due
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	tm.Stop()
	s.drain()
	var late []time.Duration
	for i, p := range pulses {
		if i > 0 {
			st.longest = max(st.longest, p.at-pulses[i-1].at)
		}
		if p.at < p.due {
			st.unmatched++
			continue
		}
		late = append(late, p.at-p.due)
	}
	slices.Sort(late)
	st.pulses = len(pulses)
	if len(late) > 0 {
		st.min, st.med, st.p99, st.max = late[0], late[len(late)/2], late[len(late)*99/100], late[len(late)-1]
	}
	return st
}

// TestLateness measures how late the pulses of a periodic timer arrive,
// for each setting of -tolerances. The receiving goroutine runs locked at
// a FIFO priority 10 above the main thread, and the pulses have that
// priority. Settings that this process may not use are skipped.
func TestLateness(t *testing.T) {
	s := newServer(t, neutrino.ServerFlags)
	for _, set := range strings.Split(*tolerances, ",") {
		tm := s.newTimer(t, timer.Monotonic, raised(t), 0)
		if set != "none" {
			d, err := time.ParseDuration(set)
			if err != nil {
				t.Fatal(err)
			}
			if err := tm.SetTolerance(d); err != nil {
				if errors.Is(err, syscall.EPERM) && os.Getuid() != 0 {
					t.Logf("uid %d: tolerance %v: %v", os.Getuid(), d, err)
					continue
				}
				t.Fatal(err)
			}
		}
		status, _ := tm.Status()
		st := s.lateness(t, tm, *period, *duration)
		t.Logf("uid %d, FIFO %d, tolerance %s (high resolution %v), interval %v for %v: %d pulses, lateness min %v median %v p99 %v max %v, %d pulses not matched; longest time between two pulses %v; the kernel moved the schedule %d times and left out %d expiries",
			os.Getuid(), raised(t), set, status.HighResolution, *period, *duration, st.pulses, st.min, st.med, st.p99, st.max, st.unmatched, st.longest, st.moved, st.skipped)
		if st.pulses != int(*duration / *period) || st.unmatched > st.pulses/2 {
			t.Errorf("tolerance %s: %d pulses, %d not matched with an expiry", set, st.pulses, st.unmatched)
		}
		tm.Close()
	}
}

// TestBacklog arms a timer with an interval of 1 ms and receives nothing
// for 50 ms. Each expiry queues a pulse, and none is counted as an
// overrun.
func TestBacklog(t *testing.T) {
	s := newServer(t, neutrino.ServerFlags)
	tm := s.newTimer(t, timer.Monotonic, 10, 7)
	start := timer.Monotonic.Now()
	if err := tm.Set(time.Millisecond, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if err := tm.Stop(); err != nil {
		t.Fatal(err)
	}
	elapsed := timer.Monotonic.Now() - start
	ov, err := tm.Overruns()
	n := s.drain()
	t.Logf("interval 1ms, stopped after %v: %d pulses queued, overruns %d %v", elapsed, n, ov, err)
	// On a loaded host the kernel itself may handle some expiries late
	// and leave out others (TestPastStart), so fewer than 50 pulses may
	// come.
	if err != nil || ov != 0 || n < 10 || time.Duration(n-1)*time.Millisecond > elapsed {
		t.Errorf("%d pulses in %v, overruns %d %v", n, elapsed, ov, err)
	}
}

// TestPastStart arms a periodic timer with SetAt at a time 50.5
// intervals ago. The kernel delivers one pulse at once and sets the next
// expiry one interval after the call, not on the schedule of the start
// time. The expiries in between are left out and not counted as
// overruns.
func TestPastStart(t *testing.T) {
	s := newServer(t, neutrino.ServerFlags)
	for _, hr := range []bool{false, true} {
		tm := s.newTimer(t, timer.Monotonic, 10, 0)
		if hr {
			if err := tm.SetTolerance(10 * time.Microsecond); err != nil {
				t.Logf("uid %d: SetTolerance(10µs): %v", os.Getuid(), err)
				continue
			}
		}
		const iv = time.Millisecond
		armed := timer.Monotonic.Now()
		start := armed - 50*iv - iv/2
		if err := tm.SetAt(start, iv); err != nil {
			t.Fatal(err)
		}
		st, _ := tm.Status()
		read := timer.Monotonic.Now()
		_, err := s.receive(time.Second)
		first := timer.Monotonic.Now() - armed
		time.Sleep(10 * time.Millisecond)
		tm.Stop()
		elapsed := timer.Monotonic.Now() - armed
		ov, _ := tm.Overruns()
		n := 1 + s.drain()
		t.Logf("high resolution %v: start %v before SetAt; next expiry %v after it, %v after the schedule of the start; first pulse %v after it (%v); %d pulses in %v; overruns %d",
			hr, armed-start, st.Next-armed, (st.Next-start)%iv, first, err, n, elapsed, ov)
		if err != nil || first > 50*time.Millisecond || st.Next <= armed || st.Next > read+iv+tick(t) || (st.Next-start)%iv == 0 || time.Duration(n-2)*iv > elapsed || ov != 0 {
			t.Errorf("high resolution %v: next expiry %v after SetAt, first pulse after %v (%v), %d pulses, overruns %d", hr, st.Next-armed, first, err, n, ov)
		}
	}
}

// TestPulsePriority receives the pulses of timers on a channel without
// ChannelFixedPriority, on a goroutine locked at FIFO 9, and reads the
// priority it runs at after each. A thread at FIFO 12 creates and arms
// the timers. The receiving thread takes the priority of the pulse. A
// pulse with SenderPriority comes at the priority of the main thread, the
// priority the process started with, not at that of the thread that
// armed the timer.
func TestPulsePriority(t *testing.T) {
	var main nto.SchedParam
	if _, e := nto.SchedGet(0, 1, &main); e != 0 {
		t.Fatal(e)
	}
	s := newServer(t, 0)
	for _, prio := range []int{7, 20, neutrino.SenderPriority} {
		var tm *timer.Timer
		if err := sched.Run(sched.FIFO, 12, func() {
			ev := neutrino.PulseEvent(s.conn, prio, pulseCode, 0)
			var err error
			if tm, err = timer.New(timer.Monotonic, &ev); err != nil {
				t.Error(err)
				return
			}
			if err := tm.Set(5*time.Millisecond, 0); err != nil {
				t.Error(err)
			}
		}); err != nil || tm == nil {
			t.Fatal(err)
		}
		defer tm.Close()
		var got sched.Param
		if err := sched.Run(sched.FIFO, 9, func() {
			if _, err := s.receive(time.Second); err != nil {
				t.Error(err)
			}
			got, _ = sched.Get()
		}); err != nil {
			t.Fatal(err)
		}
		want := prio
		if prio == neutrino.SenderPriority {
			want = int(main.Priority)
		}
		t.Logf("uid %d: pulse priority %d: the receiving thread runs at %d (main thread at %d)", os.Getuid(), prio, got.Current, main.Priority)
		if got.Current != want {
			t.Errorf("pulse priority %d: the receiving thread runs at %d, want %d", prio, got.Current, want)
		}
	}
}

// TestUnprivileged runs the other tests again as a user other than root,
// when the test runs as root and the target has the "on" utility.
func TestUnprivileged(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("runs only as root")
	}
	on, err := exec.LookPath("on")
	if err != nil {
		t.Skip("no on utility")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-u", *unprivUser, self, "-test.v", "-test.run", "^Test(Clock|Cycles|Events|Errors|Status|Tolerance|HighResolution|Lateness|Backlog|PastStart|PulsePriority)$",
		"-period", period.String(), "-duration", duration.String(), "-tolerances", *tolerances}
	out, err := exec.Command(on, args...).CombinedOutput()
	t.Logf("$ on %s\n%s", strings.Join(args, " "), out)
	if err != nil {
		t.Fatalf("as user %s: %v", *unprivUser, err)
	}
	if !strings.Contains(string(out), fmt.Sprintf("uid %s:", strings.Split(*unprivUser, ":")[0])) {
		t.Errorf("the output does not show uid %s", *unprivUser)
	}
}
