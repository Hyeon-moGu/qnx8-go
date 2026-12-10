// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package resmgr_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/internal/nto"
	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/resmgr"
)

// rmServe starts rmfacts serve, a server with the C framework's defaults,
// at /dev/qnx8go-NAME-PID and returns that path. The server ends with the
// test.
func rmServe(t *testing.T, name string) string {
	t.Helper()
	path := fmt.Sprintf("/dev/qnx8go-%s-%d", name, os.Getpid())
	cmd := exec.Command(*rmFacts, "serve", path)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Signal(syscall.SIGTERM)
		cmd.Wait()
	})
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			return path
		}
		if time.Now().After(deadline) {
			t.Fatalf("rmfacts serve did not register %s", path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestCalls runs rmfacts calls against a Go server whose File is not a
// Devctler, and against a C framework server with its defaults. Both must
// give the same answers to devctl, isatty, fsync, fdatasync, fpathconf and
// pathconf.
func TestCalls(t *testing.T) {
	needRMFacts(t)
	_, path := serveFile(t, "rmcalls", &liveFile{data: []byte("hello\n")}, 1, nil)
	got := rmfacts(t, "calls", path)
	t.Logf("Go server:\n%s", got)
	cOut := rmfacts(t, "calls", rmServe(t, "rmcalls-c"))
	if d := diffLines(got, cOut); d != "" {
		t.Errorf("rmfacts calls: the Go server differs from the C framework server:\n%s", d)
	}
}

// Commands of rmfacts calls (qnx/tests/neutrino/rmfacts.c).
const (
	dcmdToFrom = 0xc0100551 // __DIOTF(_DCMD_MISC, 0x51, char[16])
	dcmdTo     = 0x80100552 // __DIOT(_DCMD_MISC, 0x52, char[16])
	dcmdFrom   = 0x40100553 // __DIOF(_DCMD_MISC, 0x53, char[16])
	dcmdNone   = 0x00000554 // __DION(_DCMD_MISC, 0x54)
	dcmdBig    = 0xd0000555 // __DIOTF(_DCMD_MISC, 0x55, char[4096])
)

// devctlFile answers the commands of rmfacts calls. It returns EINVAL if
// the data does not arrive as the client sent it.
type devctlFile struct{ *liveFile }

func (h devctlFile) Open(ctx context.Context, req *resmgr.OpenRequest) (resmgr.File, error) {
	return devctlOpen{liveOpen{h.liveFile}}, nil
}

type devctlOpen struct{ liveOpen }

func (devctlOpen) Devctl(ctx context.Context, cmd uint32, data []byte) (int, error) {
	switch cmd {
	case dcmdToFrom:
		if len(data) != 16 || string(bytes.TrimRight(data, "\x00")) != "ping" {
			return 0, syscall.EINVAL
		}
		copy(data, "PING")
		return 1, nil
	case dcmdTo:
		if len(data) != 16 {
			return 0, syscall.EINVAL
		}
		return bytes.IndexByte(data, 0), nil
	case dcmdFrom:
		if len(data) != 16 || bytes.Count(data, []byte{0}) != 16 {
			return 0, syscall.EINVAL
		}
		copy(data, "pong")
		return 3, nil
	case dcmdNone:
		if len(data) != 0 {
			return 0, syscall.EINVAL
		}
		return 7, nil
	case dcmdBig:
		for i := range data {
			if data[i] != byte(i%251) {
				return 0, syscall.EINVAL
			}
			data[i] = ^data[i]
		}
		return len(data), nil
	}
	return 0, syscall.ENOTTY
}

// TestDevctl runs rmfacts calls against a Go server whose File is a
// Devctler. The data of each command reaches it, also when it is larger
// than the receive buffer, and its answers reach the client. isatty and
// the commands of fcntl get what they get without a Devctler.
func TestDevctl(t *testing.T) {
	needRMFacts(t)
	_, path := serveFile(t, "rmdevctl", devctlFile{&liveFile{data: []byte("hello\n")}}, 1, nil)
	got := rmfacts(t, "calls", path)
	t.Logf("Go server with a Devctler:\n%s", got)
	for _, want := range []string{
		"devctl DCMD_ALL_GETFLAGS: ok, access mode 2",
		`devctl to and from (0xc0100551): ok, dev_info 1, data "PING"`,
		`devctl to (0x80100552): ok, dev_info 4, data "ping"`,
		`devctl from (0x40100553): ok, dev_info 3, data "pong"`,
		`devctl none (0x554): ok, dev_info 7, data ""`,
		"devctl big (0xd0000555): ok, dev_info 4096, 4096 of 4096 bytes come back complemented",
		"isatty: 0, ENOTTY",
	} {
		if !strings.Contains(got, want+"\n") {
			t.Errorf("rmfacts calls: no line %q", want)
		}
	}
}

func init() {
	if path := os.Getenv("NTO2_PRIO_CLIENT"); path != "" {
		os.Exit(prioClient(path))
	}
}

// clientPrios are the priorities at which prioClient reads.
var clientPrios = []int{6, 15, 30}

// prioClient is the client process of TestInheritPriority. It reads path
// from one thread at each of clientPrios, and prints each priority and
// what it read.
func prioClient(path string) int {
	runtime.LockOSThread()
	for _, prio := range clientPrios {
		var p nto.SchedParam
		if _, e := nto.SchedGet(0, 0, &p); e != 0 {
			fmt.Println("SchedGet:", e)
			return 1
		}
		p.Priority = int32(prio)
		if e := nto.SchedSet(0, 0, nto.SCHED_NOCHANGE, &p); e != 0 {
			fmt.Printf("SchedSet(%d): %v\n", prio, e)
			return 1
		}
		b, err := os.ReadFile(path)
		if err != nil {
			fmt.Println(err)
			return 1
		}
		fmt.Printf("%d %s\n", prio, strings.TrimSpace(string(b)))
	}
	return 0
}

// prioFile answers a read with the priority that the thread serving the
// read runs at.
type prioFile struct{}

func (prioFile) Stat(ctx context.Context) (resmgr.Info, error) { return resmgr.Info{Mode: 0444}, nil }

func (prioFile) Open(ctx context.Context, req *resmgr.OpenRequest) (resmgr.File, error) {
	return prioOpen{}, nil
}

type prioOpen struct{}

func (prioOpen) Read(ctx context.Context, p []byte, off int64) (int, error) {
	if off > 0 {
		return 0, io.EOF
	}
	_, cur := threadPrio()
	return copy(p, fmt.Sprintf("%d\n", cur)), nil
}

func (prioOpen) Write(ctx context.Context, p []byte, off int64) (int, error) {
	return 0, syscall.EBADF
}

func (prioOpen) Close() error { return nil }

// threadPrio returns the priority of the calling thread and the one it
// runs at.
func threadPrio() (prio, cur int) {
	var p nto.SchedParam
	if _, e := nto.SchedGet(0, 0, &p); e != 0 {
		return -1, -1
	}
	return int(p.Priority), int(p.Curpriority)
}

// TestInheritPriority reads a file whose server reports the priority it
// serves the read at. The reads come from a client process, from a thread
// at each of clientPrios. By default the Server serves them all at the
// priority of its threads. With Options.InheritPriority it serves each at
// the client's priority, as a C framework server does, and its Serve
// goroutine's thread has its own priority back when Serve returns. With
// -rmfacts, rmfacts prio compares the Go server with rmfacts serve.
func TestInheritPriority(t *testing.T) {
	for _, c := range []struct {
		name    string
		inherit bool
	}{{"default", false}, {"InheritPriority", true}} {
		t.Run(c.name, func(t *testing.T) {
			path := fmt.Sprintf("/dev/qnx8go-rmprio-%d", os.Getpid())
			srv, err := resmgr.Register(path, prioFile{}, &resmgr.Options{InheritPriority: c.inherit})
			if err != nil {
				t.Fatal(err)
			}
			type result struct {
				before, after int
				err           error
			}
			served := make(chan result, 1)
			go func() {
				// The thread is not given back: it ends with the goroutine.
				runtime.LockOSThread()
				_, before := threadPrio()
				err := srv.Serve()
				_, after := threadPrio()
				served <- result{before, after, err}
			}()
			defer func() {
				if err := srv.Close(); err != nil {
					t.Errorf("Close: %v", err)
				}
				r := <-served
				if r.err != nil {
					t.Errorf("Serve: %v", r.err)
				}
				if r.after != r.before {
					t.Errorf("the thread of Serve ran at %d before and at %d after", r.before, r.after)
				}
			}()
			_, base := threadPrio()

			cmd := exec.Command(os.Args[0], "-test.run=^$")
			cmd.Env = append(os.Environ(), "NTO2_PRIO_CLIENT="+path)
			out, err := cmd.CombinedOutput()
			if err != nil && strings.HasPrefix(string(out), "SchedSet(") {
				t.Skipf("the client may not change its priority (not root?): %s", out)
			}
			if err != nil {
				t.Fatalf("client: %v\n%s", err, out)
			}
			lines := strings.Split(strings.TrimSpace(string(out)), "\n")
			if len(lines) != len(clientPrios) {
				t.Fatalf("client printed:\n%s", out)
			}
			for i, l := range lines {
				f := strings.Fields(l)
				got, _ := strconv.Atoi(f[len(f)-1])
				want := base
				if c.inherit {
					want = clientPrios[i]
				}
				t.Logf("client at priority %d: the server read at priority %d", clientPrios[i], got)
				if got != want {
					t.Errorf("client at priority %d: the server read at priority %d, want %d", clientPrios[i], got, want)
				}
			}

			if !c.inherit || *rmFacts == "" || os.Geteuid() != 0 {
				return
			}
			goOut := rmfacts(t, "prio", path)
			cOut := rmfacts(t, "prio", rmServe(t, "rmprio-c"))
			t.Logf("rmfacts prio, Go server:\n%s", goOut)
			if goOut != cOut {
				t.Errorf("rmfacts prio: the C framework server gives\n%s", cOut)
			}
		})
	}
}
