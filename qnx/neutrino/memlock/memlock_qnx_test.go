// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package memlock_test

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/memlock"
)

var (
	unprivUser = flag.String("unpriv", "1000:1000", "user and group that TestUnprivileged runs the tests as (on -u)")
	childLock  = flag.String("child", "", "run TestDataLimitChild: lock or nolock")
)

// usage is the memory of the process as /proc/self/vmstat reports it, in
// bytes. The file counts in pages of 4 KB.
type usage struct{ rss, anon uint64 }

func (u usage) String() string {
	return fmt.Sprintf("rss %d MB, anon_rsv %d MB", u.rss>>20, u.anon>>20)
}

// vmstat returns the memory of the process. A process of another user
// than root may not read /proc/self/vmstat. vmstat then returns 0.
func vmstat(t *testing.T) usage {
	t.Helper()
	f, err := os.Open("/proc/self/vmstat")
	if err != nil {
		if os.Getuid() != 0 && errors.Is(err, syscall.EPERM) {
			return usage{}
		}
		t.Fatal(err)
	}
	defer f.Close()
	var u usage
	s := bufio.NewScanner(f)
	for s.Scan() {
		k, v, ok := strings.Cut(s.Text(), "=")
		if !ok {
			continue
		}
		v, _, _ = strings.Cut(v, " ")
		n, err := strconv.ParseUint(v, 0, 64)
		if err != nil {
			continue
		}
		switch k {
		case "as_stats.rss":
			u.rss = n * 4096
		case "as_stats.anon_rsv":
			u.anon = n * 4096
		}
	}
	if u.rss == 0 {
		t.Fatal("no as_stats.rss in /proc/self/vmstat")
	}
	return u
}

// threads returns the number of threads of the process, as pidin lists
// them, or -1.
func threads() int {
	out, err := exec.Command("pidin", "-p", strconv.Itoa(os.Getpid()), "-F", "%b").Output()
	if err != nil {
		return -1
	}
	return len(strings.Fields(string(out))) - 1
}

// work grows the heap by mb megabytes and touches every page, starts
// goroutines that block in nanosleep, which makes the runtime start
// threads, and collects garbage.
func work(mb int) {
	var keep [][]byte
	for range mb / 4 {
		b := make([]byte, 4<<20)
		for i := 0; i < len(b); i += 4096 {
			b[i] = 1
		}
		keep = append(keep, b)
	}
	var wg sync.WaitGroup
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			syscall.Nanosleep(&syscall.Timespec{Nsec: 50e6}, nil)
		}()
	}
	wg.Wait()
	keep = nil
	runtime.GC()
}

// TestLockAll locks the memory with each combination of flags, checks
// that the memory in use does not change, lets the program allocate,
// start threads and collect garbage, and unlocks the memory. As another
// user than root, LockAll fails with EPERM.
func TestLockAll(t *testing.T) {
	for _, f := range []memlock.Flags{memlock.Current, memlock.Future, memlock.Current | memlock.Future} {
		before := vmstat(t)
		start := time.Now()
		err := memlock.LockAll(f)
		took := time.Since(start)
		after := vmstat(t)
		t.Logf("uid %d: LockAll(%v): %v in %v; before: %v; after: %v", os.Getuid(), f, err, took, before, after)
		if os.Getuid() != 0 {
			if !errors.Is(err, syscall.EPERM) {
				t.Errorf("uid %d: LockAll(%v): %v, want EPERM", os.Getuid(), f, err)
			}
		} else if err != nil {
			t.Fatalf("LockAll(%v): %v", f, err)
		}
		if after.rss > before.rss+8<<20 || after.anon > before.anon+8<<20 {
			t.Errorf("LockAll(%v): memory in use grew from %v to %v", f, before, after)
		}
		var ms runtime.MemStats
		start = time.Now()
		work(200)
		took = time.Since(start)
		runtime.ReadMemStats(&ms)
		t.Logf("200 MB of heap, 50 goroutines in nanosleep and a GC in %v; %v; %d GCs so far, %d threads", took, vmstat(t), ms.NumGC, threads())
		before = vmstat(t)
		start = time.Now()
		err = memlock.UnlockAll()
		took = time.Since(start)
		after = vmstat(t)
		t.Logf("uid %d: UnlockAll: %v in %v; before: %v; after: %v", os.Getuid(), err, took, before, after)
		if err != nil {
			t.Errorf("UnlockAll: %v", err)
		}
		if after.rss+8<<20 < before.rss || after.anon+8<<20 < before.anon {
			t.Errorf("UnlockAll: memory in use fell from %v to %v", before, after)
		}
	}
}

// TestInvalid passes LockAll no flag and an unknown flag.
func TestInvalid(t *testing.T) {
	for _, f := range []memlock.Flags{0, 4} {
		err := memlock.LockAll(f)
		t.Logf("uid %d: LockAll(%v): %v", os.Getuid(), f, err)
		if !errors.Is(err, syscall.EINVAL) && !(os.Getuid() != 0 && errors.Is(err, syscall.EPERM)) {
			t.Errorf("LockAll(%v): %v, want EINVAL", f, err)
		}
	}
	if s := (memlock.Current | memlock.Future | 8).String(); s != "MCL_CURRENT|MCL_FUTURE|0x8" {
		t.Errorf("String: %q", s)
	}
}

// TestDataLimitChild is the program of TestDataLimit. It allocates blocks
// of 16 MB until the runtime runs out of memory.
func TestDataLimitChild(t *testing.T) {
	if *childLock == "" {
		t.Skip("runs only from TestDataLimit")
	}
	if *childLock == "lock" {
		if err := memlock.LockAll(memlock.Current | memlock.Future); err != nil {
			fmt.Println(err)
			os.Exit(2)
		}
	}
	var keep [][]byte
	for {
		b := make([]byte, 16<<20)
		for i := 0; i < len(b); i += 4096 {
			b[i] = 1
		}
		keep = append(keep, b)
	}
}

var inUse = regexp.MustCompile(`out of memory: cannot allocate \d+-byte block \((\d+) in use\)`)

// TestDataLimit runs a program under a data limit of 600000 KB (ulimit
// -d) that allocates until the runtime runs out of memory, once with its
// memory locked and once without. Both run out near the limit: the
// runtime's count of the memory in use is then between half the limit
// and a quarter above it. The count is the runtime's own, not the one
// the limit is applied to, and where in that range it ends depends on
// when the garbage collector last ran, with and without the lock.
func TestDataLimit(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("LockAll needs root")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var used [2]uint64
	for i, mode := range []string{"nolock", "lock"} {
		cmd := exec.Command("sh", "-c", `ulimit -d 600000 && exec "$0" -test.run '^TestDataLimitChild$' -child "$1"`, self, mode)
		out, err := cmd.CombinedOutput()
		m := inUse.FindSubmatch(out)
		if m == nil {
			t.Fatalf("%s: %v, no out of memory error:\n%.2000s", mode, err, out)
		}
		used[i], _ = strconv.ParseUint(string(m[1]), 10, 64)
		t.Logf("ulimit -d 600000, %s: %s (%v)", mode, m[0], err)
	}
	const limit = 600000 << 10
	for _, u := range used {
		if u < limit/2 || u > limit+limit/4 {
			t.Errorf("in use at the limit: %d without the lock, %d with it", used[0], used[1])
			break
		}
	}
}

// TestUnprivileged runs TestLockAll and TestInvalid again as a user other
// than root, when the test runs as root and the target has the "on"
// utility.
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
	args := []string{"-u", *unprivUser, self, "-test.v", "-test.run", "^Test(LockAll|Invalid)$"}
	out, err := exec.Command(on, args...).CombinedOutput()
	t.Logf("$ on %s\n%s", strings.Join(args, " "), out)
	if err != nil {
		t.Fatalf("as user %s: %v", *unprivUser, err)
	}
	if !strings.Contains(string(out), fmt.Sprintf("uid %s:", strings.Split(*unprivUser, ":")[0])) {
		t.Errorf("the output does not show uid %s", *unprivUser)
	}
}
