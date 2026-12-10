// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package resmgr_test

import (
	"context"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A process can serve a path and open it itself. Package os then
// registers the file with the runtime's network poller, which asks the
// server whether it supports I/O notification. The first read fails with
// EAGAIN, so the poller arms the descriptor. These are two ionotify
// messages to a server that is a goroutine of the same process (see
// notify_qnx_test.go for the server).
//
// The goroutine that sends them must not hold its P while it waits for
// the answer. With GOMAXPROCS=1 the server could then never run. At any
// GOMAXPROCS, a stop-the-world that began meanwhile would wait for the
// server while the server waited for a P. The tests run in a new process
// of the test binary under a time limit, so that a deadlock fails them
// instead of hanging.

// childEnv names the test that a new process of the test binary runs.
const childEnv = "RESMGR_TEST_CHILD"

// runChild runs the test named name in a new process of the test binary,
// with the environment variables env added. It fails if the process fails
// or does not end within limit. It returns the process's output.
func runChild(t *testing.T, name string, limit time.Duration, env ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+name+"$", "-test.v", "-test.count=1")
	cmd.Env = append(append(os.Environ(), childEnv+"="+name), env...)
	t0 := time.Now()
	out, err := cmd.CombinedOutput()
	el := time.Since(t0).Round(time.Millisecond)
	if ctx.Err() != nil {
		t.Fatalf("%s (%s) did not end within %v and was killed: deadlock\n%s", name, strings.Join(env, " "), limit, out)
	}
	if err != nil {
		t.Fatalf("%s (%s) failed after %v: %v\n%s", name, strings.Join(env, " "), el, err, out)
	}
	t.Logf("%s (%s) passed in %v", name, strings.Join(env, " "), el)
	return string(out)
}

// inChild reports whether this process is the new process that runs test
// name for runChild.
func inChild(name string) bool { return os.Getenv(childEnv) == name }

// readSelf opens path, reads it to the end and closes it.
func readSelf(t *testing.T, path string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(f)
	if err != nil || string(b) != "hello" {
		t.Errorf("read %q, %v; want \"hello\"", b, err)
	}
	if err := f.Close(); err != nil {
		t.Error(err)
	}
}

// TestSelfOpen opens and reads a character device 20 times with
// GOMAXPROCS=1. The same process serves the device.
func TestSelfOpen(t *testing.T) {
	if !inChild("TestSelfOpen") {
		out := runChild(t, "TestSelfOpen", 10*time.Second, "GOMAXPROCS=1")
		t.Logf("%s", out)
		return
	}
	if n := runtime.GOMAXPROCS(0); n != 1 {
		t.Fatalf("GOMAXPROCS %d, want 1", n)
	}
	s := serveNotify(t, readyArm, 0)
	for range 20 {
		readSelf(t, s.path)
	}
	t.Logf("20 opens and reads served by this process: %d notification probes, %d arms, %d reads", s.polls.Load(), s.arms.Load(), s.reads.Load())
	if s.polls.Load() != 20 || s.arms.Load() == 0 {
		t.Errorf("the poller did not ask the server: %d probes, %d arms", s.polls.Load(), s.arms.Load())
	}
}

// TestSelfOpenGC opens and reads a character device that the same process
// serves, for 2 s, while another goroutine calls runtime.GC in a loop.
func TestSelfOpenGC(t *testing.T) {
	if !inChild("TestSelfOpenGC") {
		out := runChild(t, "TestSelfOpenGC", 20*time.Second, "GOMAXPROCS=4")
		t.Logf("%s", out)
		return
	}
	s := serveNotify(t, readyArm, 0)
	var stop atomic.Bool
	gcs := make(chan int)
	go func() {
		n := 0
		for !stop.Load() {
			runtime.GC()
			n++
		}
		gcs <- n
	}()
	opens := 0
	for t0 := time.Now(); time.Since(t0) < 2*time.Second; opens++ {
		readSelf(t, s.path)
	}
	stop.Store(true)
	t.Logf("%d opens and reads served by this process (%d arms) during %d runtime.GC calls", opens, s.arms.Load(), <-gcs)
}
