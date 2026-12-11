// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package sched_test

import (
	"errors"
	"flag"
	"fmt"
	"math/bits"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/internal/nto"
	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/sched"
)

var (
	unprivUser = flag.String("unpriv", "1000:1000", "user and group that TestUnprivileged runs the tests as (on -u)")
	spin       = flag.Duration("spin", 300*time.Millisecond, "how long the locked goroutine of TestStopTheWorld runs")
)

// threadParam returns the scheduling of thread tid of this process.
func threadParam(tid int) (sched.Param, error) {
	var sp nto.SchedParam
	pol, e := nto.SchedGet(0, int32(tid), &sp)
	if e != 0 {
		return sched.Param{}, e
	}
	return sched.Param{Policy: sched.Policy(pol), Priority: int(sp.Priority), Current: int(sp.Curpriority)}, nil
}

// maxTID is the highest thread ID that threads asks about.
const maxTID = 1024

// threads returns the scheduling of every thread of the process, by
// thread ID. It asks SchedGet_r about thread IDs 1 to maxTID, which fails
// with ESRCH for an ID without a thread.
func threads(t *testing.T) map[int]sched.Param {
	m := make(map[int]sched.Param)
	for tid := 1; tid <= maxTID; tid++ {
		p, err := threadParam(tid)
		if errors.Is(err, syscall.ESRCH) {
			continue
		}
		if err != nil {
			t.Fatalf("SchedGet_r of thread %d: %v", tid, err)
		}
		m[tid] = p
	}
	return m
}

// pidinThreads lists the threads of this process with pidin, as thread
// ID and priority with the letter of the policy (f FIFO, r round robin, o
// other). It returns nil if pidin cannot be run.
func pidinThreads(t *testing.T) map[int]string {
	out, err := exec.Command("pidin", "-p", strconv.Itoa(os.Getpid()), "-F", "%b %p").Output()
	if err != nil {
		t.Logf("pidin: %v (no cross-check)", err)
		return nil
	}
	m := make(map[int]string)
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Fields(l)
		if len(f) != 2 {
			continue
		}
		if tid, err := strconv.Atoi(f[0]); err == nil {
			m[tid] = f[1]
		}
	}
	return m
}

func letter(p sched.Policy) string {
	switch p {
	case sched.FIFO:
		return "f"
	case sched.RoundRobin:
		return "r"
	case sched.Other:
		return "o"
	case sched.Sporadic:
		return "s"
	}
	return "?"
}

// locked runs f on the calling goroutine locked to its thread, with the
// scheduling the thread had at the start. Afterwards it puts back the
// policy, the priority and the runmask of the thread. If that fails, the
// goroutine stays locked, and the thread ends with the test.
func locked(t *testing.T, f func(start sched.Param)) {
	t.Helper()
	runtime.LockOSThread()
	start, err := sched.Get()
	if err != nil {
		runtime.UnlockOSThread()
		t.Fatal(err)
	}
	mask, err := sched.RunMask()
	if err != nil {
		runtime.UnlockOSThread()
		t.Fatal(err)
	}
	defer func() {
		if err := sched.Set(start.Policy, start.Priority); err != nil {
			t.Errorf("restoring %v %d: %v", start.Policy, start.Priority, err)
			return
		}
		if _, err := sched.SetRunMask(mask); err != nil {
			t.Errorf("restoring runmask %#x: %v", mask, err)
			return
		}
		runtime.UnlockOSThread()
	}()
	f(start)
}

// raised returns a priority 10 above p, or the highest this process may
// use for FIFO if that is lower.
func raised(t *testing.T, p sched.Param) int {
	_, hi, err := sched.PriorityRange(sched.FIFO)
	if err != nil {
		t.Fatal(err)
	}
	return min(p.Priority+10, hi)
}

// TestGetSet gives the calling thread each policy at a raised priority
// and reads it back.
func TestGetSet(t *testing.T) {
	locked(t, func(start sched.Param) {
		t.Logf("uid %d, thread %d at the start: %v %d, running at %d", os.Getuid(), nto.PthreadSelf(), start.Policy, start.Priority, start.Current)
		prio := raised(t, start)
		for _, pol := range []sched.Policy{sched.FIFO, sched.RoundRobin, sched.Other} {
			if err := sched.Set(pol, prio); err != nil {
				t.Fatalf("Set(%v, %d): %v", pol, prio, err)
			}
			got, err := sched.Get()
			if err != nil {
				t.Fatal(err)
			}
			want := sched.Param{Policy: pol, Priority: prio, Current: prio}
			if got != want {
				t.Errorf("after Set(%v, %d): Get() = %+v, want %+v", pol, prio, got, want)
			}
		}
		if err := sched.Set(start.Policy, start.Priority); err != nil {
			t.Fatal(err)
		}
		if got, _ := sched.Get(); got != start {
			t.Errorf("after setting the start values back: Get() = %+v, want %+v", got, start)
		}
	})
}

// TestPriorityRange reads the range of priorities of each policy.
func TestPriorityRange(t *testing.T) {
	for _, pol := range []sched.Policy{sched.FIFO, sched.RoundRobin, sched.Other, sched.Sporadic} {
		lo, hi, err := sched.PriorityRange(pol)
		if err != nil {
			t.Fatalf("PriorityRange(%v): %v", pol, err)
		}
		t.Logf("uid %d: PriorityRange(%v) = %d, %d", os.Getuid(), pol, lo, hi)
		if lo < 1 || hi < lo {
			t.Errorf("PriorityRange(%v) = %d, %d", pol, lo, hi)
		}
	}
	if _, _, err := sched.PriorityRange(sched.Policy(99)); !errors.Is(err, syscall.EINVAL) {
		t.Errorf("PriorityRange(99): %v, want EINVAL", err)
	}
}

// TestSetLimits sets the lowest and the highest priority of
// PriorityRange, and one below and one above them. Above the range, a
// process of root fails with EINVAL and one of another user with EPERM.
// SCHED_SPORADIC without its parameters fails with EINVAL.
func TestSetLimits(t *testing.T) {
	above := syscall.EINVAL
	if os.Getuid() != 0 {
		above = syscall.EPERM
	}
	locked(t, func(start sched.Param) {
		for _, pol := range []sched.Policy{sched.FIFO, sched.RoundRobin, sched.Other} {
			lo, hi, err := sched.PriorityRange(pol)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range []struct {
				prio int
				want error
			}{{lo, nil}, {hi, nil}, {lo - 1, syscall.EINVAL}, {hi + 1, above}} {
				err := sched.Set(pol, c.prio)
				res := "ok"
				if err != nil {
					res = err.Error()
				}
				t.Logf("uid %d: Set(%v, %d): %s", os.Getuid(), pol, c.prio, res)
				if c.want == nil && err != nil || c.want != nil && !errors.Is(err, c.want) {
					t.Errorf("Set(%v, %d): %v, want %v", pol, c.prio, err, c.want)
				}
				if err := sched.Set(start.Policy, start.Priority); err != nil {
					t.Fatal(err)
				}
			}
		}
		err := sched.Set(sched.Sporadic, start.Priority)
		t.Logf("uid %d: Set(SPORADIC, %d) of a thread with policy %v: %v", os.Getuid(), start.Priority, start.Policy, err)
		if start.Policy != sched.Sporadic && !errors.Is(err, syscall.EINVAL) {
			t.Errorf("Set(SPORADIC, %d): %v, want EINVAL", start.Priority, err)
		}
		for _, prio := range []int{-1, 0x10000} {
			if err := sched.Set(start.Policy, prio); !errors.Is(err, syscall.EINVAL) {
				t.Errorf("Set(%v, %d): %v, want EINVAL", start.Policy, prio, err)
			}
		}
	})
}

// TestRun calls Run and checks the scheduling of the thread inside f and
// after Run, also when Set fails and when f panics.
func TestRun(t *testing.T) {
	runtime.LockOSThread() // so that the checks after Run read the same thread
	defer runtime.UnlockOSThread()
	start, err := sched.Get()
	if err != nil {
		t.Fatal(err)
	}
	prio := raised(t, start)
	tid := nto.PthreadSelf()
	var inside sched.Param
	var insideTID int32
	if err := sched.Run(sched.FIFO, prio, func() {
		insideTID = nto.PthreadSelf()
		inside, err = sched.Get()
	}); err != nil {
		t.Fatal(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("uid %d: thread %d at %v %d; inside Run(FIFO, %d): thread %d at %v %d", os.Getuid(), tid, start.Policy, start.Priority, prio, insideTID, inside.Policy, inside.Priority)
	if want := (sched.Param{Policy: sched.FIFO, Priority: prio, Current: prio}); inside != want || insideTID != tid {
		t.Errorf("inside Run: thread %d at %+v, want thread %d at %+v", insideTID, inside, tid, want)
	}
	if got, _ := sched.Get(); got != start {
		t.Errorf("after Run: %+v, want %+v", got, start)
	}

	_, hi, err := sched.PriorityRange(sched.FIFO)
	if err != nil {
		t.Fatal(err)
	}
	above := syscall.EINVAL
	if os.Getuid() != 0 {
		above = syscall.EPERM
	}
	for _, c := range []struct {
		prio int
		want error
	}{{0, syscall.EINVAL}, {hi + 1, above}} {
		called := false
		err = sched.Run(sched.FIFO, c.prio, func() { called = true })
		t.Logf("uid %d: Run(FIFO, %d): %v, f called: %v", os.Getuid(), c.prio, err, called)
		if !errors.Is(err, c.want) || called {
			t.Errorf("Run(FIFO, %d): %v, f called %v; want %v and f not called", c.prio, err, called, c.want)
		}
		if got, _ := sched.Get(); got != start {
			t.Errorf("after the failed Run: %+v, want %+v", got, start)
		}
	}

	func() {
		defer func() {
			if r := recover(); r != "boom" {
				t.Errorf("recover() = %v, want boom", r)
			}
		}()
		sched.Run(sched.FIFO, prio, func() { panic("boom") })
	}()
	if got, _ := sched.Get(); got != start {
		t.Errorf("after the panic in f: %+v, want %+v", got, start)
	}
}

// masks reads the runmask and the inherit mask of the calling thread.
func masks(t *testing.T) (run, inherit uint64) {
	n, e := nto.Sysconf(nto.SC_NPROCESSORS_CONF)
	if e != 0 {
		t.Fatal(e)
	}
	words := int((n + 31) / 32)
	m := make([]uint32, 1+2*words)
	m[0] = uint32(words)
	if e := nto.ThreadCtl(nto.NTO_TCTL_RUNMASK_GET_AND_SET_INHERIT, unsafe.Pointer(&m[0])); e != 0 {
		t.Fatal(e)
	}
	for i := 0; i < words && i < 2; i++ {
		run |= uint64(m[1+i]) << (32 * i)
		inherit |= uint64(m[1+words+i]) << (32 * i)
	}
	return run, inherit
}

// TestRunMask sets the runmask of the calling thread to each single CPU
// it may run on, to each pair of them, and back to all of them. A single
// CPU and all CPUs must be accepted, and a mask that is not accepted must
// fail with EINVAL and leave the runmask alone. The inherit mask must not
// change.
func TestRunMask(t *testing.T) {
	locked(t, func(sched.Param) {
		orig, err := sched.RunMask()
		if err != nil {
			t.Fatal(err)
		}
		run0, inherit0 := masks(t)
		t.Logf("uid %d: runmask %#x, inherit mask %#x, %d CPUs, on CPU %d", os.Getuid(), orig, inherit0, bits.OnesCount64(orig), sched.CPU())
		if run0 != orig {
			t.Errorf("RunMask() = %#x, ThreadCtl reads %#x", orig, run0)
		}
		var cpus []int
		for c := 0; c < 64; c++ {
			if orig&(1<<c) != 0 {
				cpus = append(cpus, c)
			}
		}
		check := func(mask uint64, mustAccept bool) {
			t.Helper()
			before, _ := sched.RunMask()
			old, err := sched.SetRunMask(mask)
			now, _ := sched.RunMask()
			_, inherit := masks(t)
			if inherit != inherit0 {
				t.Errorf("SetRunMask(%#x): the inherit mask changed from %#x to %#x", mask, inherit0, inherit)
			}
			if err != nil {
				t.Logf("SetRunMask(%#x): %v; runmask %#x", mask, err, now)
				if mustAccept || !errors.Is(err, syscall.EINVAL) || now != before {
					t.Errorf("SetRunMask(%#x): %v, runmask %#x before and %#x after", mask, err, before, now)
				}
				return
			}
			cpu := sched.CPU()
			t.Logf("SetRunMask(%#x): ok, old %#x; runmask %#x, on CPU %d", mask, old, now, cpu)
			if old != before || now != mask&orig || now&(1<<cpu) == 0 {
				t.Errorf("SetRunMask(%#x): old %#x (want %#x), runmask %#x (want %#x), on CPU %d", mask, old, before, now, mask&orig, cpu)
			}
		}
		for _, c := range cpus {
			check(1<<c, true)
		}
		// Every other set of CPUs. QNX may refuse it.
		if len(cpus) <= 6 {
			for set := uint64(1); set < 1<<len(cpus); set++ {
				var mask uint64
				for i, c := range cpus {
					if set&(1<<i) != 0 {
						mask |= 1 << c
					}
				}
				if bits.OnesCount64(mask) > 1 && mask != orig {
					check(mask, false)
				}
			}
		}
		check(orig, true)
		if last := cpus[len(cpus)-1]; last < 63 {
			check(orig|1<<63, true) // a bit for a CPU the system does not have
		}
		if _, err := sched.SetRunMask(0); !errors.Is(err, syscall.EINVAL) {
			t.Errorf("SetRunMask(0): %v, want EINVAL", err)
		}
		if n, _ := nto.Sysconf(nto.SC_NPROCESSORS_CONF); n < 64 {
			if _, err := sched.SetRunMask(1 << n); !errors.Is(err, syscall.EINVAL) {
				t.Errorf("SetRunMask(%#x), no CPU of the system: %v, want EINVAL", uint64(1)<<n, err)
			}
		}
	})
}

// TestRuntimeThreads runs a goroutine locked to its thread at a FIFO
// priority 10 above the priority of the main thread, with a runmask of
// one CPU. While it runs, the garbage collector runs and 64 goroutines
// block in nanosleep at the same time, so the runtime creates threads.
// Each of those goroutines reads the scheduling and the runmask of the
// thread it runs on. Then the scheduling of every thread of the process
// is read with SchedGet_r and pidin. Only the locked thread may run at the
// raised priority and on one CPU. Every other thread, the ones created
// meanwhile among them, must have the policy and priority of the main
// thread, and every goroutine also the runmask of all CPUs. After Run the
// locked thread is back at its start values.
func TestRuntimeThreads(t *testing.T) {
	start, err := threadParam(1)
	if err != nil {
		t.Fatal(err)
	}
	prio := raised(t, start)
	before := threads(t)
	maxBefore := slices.Max(slicesKeys(before))
	const blockers = 64
	got := make([]sched.Param, blockers)
	gotMask := make([]uint64, blockers)
	errs := make([]error, blockers)
	var lockedTID int
	var inside map[int]sched.Param
	var listed map[int]string
	var full, one, lockedMask uint64
	err = sched.Run(sched.FIFO, prio, func() {
		lockedTID = int(nto.PthreadSelf())
		var err error
		if full, err = sched.RunMask(); err != nil {
			t.Fatal(err)
		}
		one = 1 << (bits.Len64(full) - 1)
		if _, err := sched.SetRunMask(one); err != nil {
			t.Fatal(err)
		}
		defer func() {
			lockedMask, _ = sched.RunMask()
			if _, err := sched.SetRunMask(full); err != nil {
				t.Errorf("restoring the runmask %#x: %v", full, err)
			}
		}()
		runtime.GC()
		var wg sync.WaitGroup
		for i := range blockers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				got[i], errs[i] = sched.Get()
				if errs[i] == nil {
					gotMask[i], errs[i] = sched.RunMask()
				}
				syscall.Nanosleep(&syscall.Timespec{Nsec: 50e6}, nil)
			}()
		}
		wg.Wait()
		runtime.GC()
		inside = threads(t)
		listed = pidinThreads(t)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("locked thread %d: runmask %#x during Run, the others %#x", lockedTID, lockedMask, full)
	if lockedMask != one {
		t.Errorf("locked thread: runmask %#x, want %#x", lockedMask, one)
	}
	after, err := threadParam(lockedTID)
	if err != nil {
		t.Fatal(err)
	}

	tids := slicesKeys(inside)
	slices.Sort(tids)
	created, others := 0, 0
	for _, tid := range tids {
		p := inside[tid]
		switch {
		case tid == lockedTID:
			if p.Policy != sched.FIFO || p.Priority != prio {
				t.Errorf("locked thread %d: %v %d, want FIFO %d", tid, p.Policy, p.Priority, prio)
			}
		case p.Policy != start.Policy || p.Priority != start.Priority:
			t.Errorf("thread %d: %v %d, running at %d, want %v %d as the main thread at the start", tid, p.Policy, p.Priority, p.Current, start.Policy, start.Priority)
		default:
			others++
		}
		if tid > maxBefore {
			created++
		}
		if listed != nil {
			want := strconv.Itoa(p.Current) + letter(p.Policy)
			if listed[tid] != want {
				t.Errorf("thread %d: pidin shows %q, SchedGet_r %q", tid, listed[tid], want)
			}
		}
	}
	if listed != nil {
		if len(listed) != len(inside) {
			t.Errorf("pidin lists %d threads, SchedGet_r finds %d", len(listed), len(inside))
		}
		t.Logf("pidin shows the threads at the priorities that SchedGet_r reads, locked thread %d at %s", lockedTID, listed[lockedTID])
	}
	wrong := 0
	for i := range got {
		if errs[i] != nil || got[i].Policy != start.Policy || got[i].Priority != start.Priority || gotMask[i] != full {
			wrong++
			t.Errorf("goroutine %d: %+v runmask %#x %v, want %v %d runmask %#x", i, got[i], gotMask[i], errs[i], start.Policy, start.Priority, full)
		}
	}
	t.Logf("uid %d: main thread at %v %d at the start; locked thread %d at FIFO %d; %d threads (IDs %d to %d), %d of them created during Run; %d threads at %v %d besides the locked one; %d goroutines on other threads, %d of them not at %v %d with runmask %#x",
		os.Getuid(), start.Policy, start.Priority, lockedTID, prio, len(inside), tids[0], tids[len(tids)-1], created, others, start.Policy, start.Priority, blockers, wrong, start.Policy, start.Priority, full)
	if created == 0 {
		t.Errorf("the runtime created no thread while the locked goroutine ran (highest thread ID before: %d)", maxBefore)
	}
	if after.Policy != start.Policy || after.Priority != start.Priority {
		t.Errorf("thread %d after Run: %v %d, want %v %d", lockedTID, after.Policy, after.Priority, start.Policy, start.Priority)
	}
}

func slicesKeys[V any](m map[int]V) []int {
	k := make([]int, 0, len(m))
	for key := range m {
		k = append(k, key)
	}
	return k
}

// TestStopTheWorld runs a loop for -spin on a goroutine locked to its
// thread at a raised FIFO priority, once alone and once while another
// goroutine runs garbage collections one after another. Each collection
// stops the world twice, and the world stops only when every goroutine
// has stopped, the locked one included. So every collection that
// completes while the loop runs has stopped the locked goroutine. The
// test also reports the longest time between two turns of the loop.
func TestStopTheWorld(t *testing.T) {
	start, err := threadParam(1)
	if err != nil {
		t.Fatal(err)
	}
	prio := raised(t, start)
	run := func(gc bool) (loops int, longest time.Duration, gcs int32) {
		var n atomic.Int32
		var stop atomic.Bool
		done := make(chan struct{})
		if gc {
			go func() {
				defer close(done)
				for !stop.Load() {
					runtime.GC()
					n.Add(1)
				}
			}()
		} else {
			close(done)
		}
		err := sched.Run(sched.FIFO, prio, func() {
			n0 := n.Load()
			last := time.Now()
			end := last.Add(*spin)
			for {
				now := time.Now()
				if d := now.Sub(last); d > longest {
					longest = d
				}
				last = now
				loops++
				if now.After(end) {
					break
				}
			}
			gcs = n.Load() - n0
		})
		stop.Store(true)
		<-done
		if err != nil {
			t.Fatal(err)
		}
		return loops, longest, gcs
	}
	loops, longest, _ := run(false)
	t.Logf("locked goroutine at FIFO %d alone for %v: %d turns, longest time between two turns %v", prio, *spin, loops, longest)
	loops, longest, gcs := run(true)
	t.Logf("locked goroutine at FIFO %d for %v while garbage collections run: %d turns, longest time between two turns %v, %d collections completed", prio, *spin, loops, longest, gcs)
	// With one CPU the threads of the collector, at the lower priority,
	// do not run while the locked goroutine spins.
	if gcs == 0 && runtime.NumCPU() > 1 {
		t.Errorf("no garbage collection completed while the locked goroutine ran for %v", *spin)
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
	args := []string{"-u", *unprivUser, self, "-test.v", "-test.run", "^Test(GetSet|PriorityRange|SetLimits|Run|RunMask|RuntimeThreads|StopTheWorld)$", "-spin", spin.String()}
	out, err := exec.Command(on, args...).CombinedOutput()
	t.Logf("$ on %s\n%s", strings.Join(args, " "), out)
	if err != nil {
		t.Fatalf("as user %s: %v", *unprivUser, err)
	}
	if !strings.Contains(string(out), fmt.Sprintf("uid %s:", strings.Split(*unprivUser, ":")[0])) {
		t.Errorf("the output does not show uid %s", *unprivUser)
	}
}
