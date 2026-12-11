// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

// Periodic is a periodic server loop. It locks its memory with memlock,
// creates a kernel timer that sends a pulse to its own channel every
// -period, and receives the pulses in sched.Run, on a goroutine locked to
// its thread at policy FIFO and the priority of -prio. The pulses have
// that priority too. With -tolerance below the tick period the timer is a
// high-resolution timer, which needs root. For each tick it measures the
// lateness of the pulse: the time from the latest expiry of the timer
// before the pulse arrived. It follows the schedule of the timer with
// Timer.Status. A pulse that waited on the channel behind others is
// measured from a later expiry than its own, so the figures of a loop
// that falls behind are too low. It logs to the slog2 buffer set
// periodic and prints the lateness statistics of -n ticks:
//
//	slog2info -b periodic
//
// Usage:
//
//	periodic [-period D] [-n N] [-prio N] [-tolerance D] [-lock=false]
package main

import (
	"flag"
	"fmt"
	"log"
	"log/slog"
	"os"
	"slices"
	"time"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino"
	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/memlock"
	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/sched"
	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/slog2"
	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/timer"
)

const tickCode = neutrino.PulseCodeMin

func main() {
	period := flag.Duration("period", time.Millisecond, "interval of the timer")
	n := flag.Int("n", 2000, "ticks to receive")
	prio := flag.Int("prio", 40, "FIFO priority of the receiving thread and of the pulses")
	tolerance := flag.Duration("tolerance", 0, "tolerance of the timer, 0 for none")
	lock := flag.Bool("lock", true, "lock the memory of the process")
	flag.Parse()
	log.SetFlags(0)
	log.SetPrefix("periodic: ")

	set, err := slog2.Register("periodic", slog2.Info, slog2.BufferConfig{Name: "main", Pages: 8})
	if err != nil {
		log.Fatal(err)
	}
	slog.SetDefault(slog.New(slog2.NewHandler(set.Buffer(0), nil)))

	locked := "no"
	if *lock {
		// Root may lock. Another user gets EPERM and runs unlocked.
		if err := memlock.LockAll(memlock.Current | memlock.Future); err != nil {
			slog.Warn("memory not locked", "err", err)
			locked = err.Error()
		} else {
			locked = "yes"
		}
	}

	ch, err := neutrino.NewChannel(neutrino.ServerFlags)
	if err != nil {
		log.Fatal(err)
	}
	conn, err := neutrino.Connect(neutrino.LocalNode, 0, ch.ID())
	if err != nil {
		log.Fatal(err)
	}
	ev := neutrino.PulseEvent(conn, *prio, tickCode, 0)
	tm, err := timer.New(timer.Monotonic, &ev)
	if err != nil {
		log.Fatal(err)
	}
	if *tolerance > 0 {
		if err := tm.SetTolerance(*tolerance); err != nil {
			log.Fatal(err)
		}
	}
	st, err := tm.Status()
	if err != nil {
		log.Fatal(err)
	}
	tick, _ := timer.TickPeriod()
	slog.Info("started", "pid", os.Getpid(), "period", *period, "tick", tick, "tolerance", st.Tolerance, "high_resolution", st.HighResolution, "locked", locked)

	late := make([]time.Duration, 0, *n)
	buf := make([]byte, 64)
	var m neutrino.Message
	err = sched.Run(sched.FIFO, *prio, func() {
		next := timer.Monotonic.Now() + 10*time.Millisecond
		if err := tm.SetAt(next, *period); err != nil {
			log.Fatal(err)
		}
		for len(late) < *n {
			if _, err := ch.Receive(buf, &m); err != nil {
				log.Fatal(err)
			}
			now := timer.Monotonic.Now()
			if !m.IsPulse() || m.Pulse.Code != tickCode {
				continue
			}
			// next is the expiry that Status reported after the pulse
			// before. The latest expiry before this pulse is next or one
			// a whole number of periods before it.
			due := next
			for due > now {
				due -= *period
			}
			late = append(late, now-due)
			// The work of the tick would go here.
			st, err := tm.Status()
			if err != nil {
				log.Fatal(err)
			}
			next = st.Next
		}
	})
	if err != nil {
		log.Fatal(err)
	}
	tm.Close()

	slices.Sort(late)
	q := func(f float64) time.Duration { return late[int(f*float64(len(late)-1))] }
	slog.Info("done", "ticks", len(late), "late_min", late[0], "late_median", q(0.5), "late_p99", q(0.99), "late_max", late[len(late)-1])
	conn.Close()
	ch.Close()
	set.Close()
	fmt.Printf("periodic: pid %d, %d ticks of %v at FIFO %d, tick period %v, tolerance %v (high resolution %v), memory locked: %s; lateness min %v median %v p99 %v max %v; log in slog2 buffer set periodic\n",
		os.Getpid(), len(late), *period, *prio, tick, st.Tolerance, st.HighResolution, locked, late[0], q(0.5), q(0.99), late[len(late)-1])
}
