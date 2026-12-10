// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package resmgr_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/internal/nto"
	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/resmgr"
)

// On QNX close(2) is an _IO_CLOSE message to the descriptor's server. A
// signal can arrive while the caller waits for the server to receive the
// message. The C library's close then returns EINTR and keeps the
// descriptor. The server has not seen the message
// (qnx/tests/facts/closeintr.c, steps 2, 3 and 5). Go installs its
// signal handlers without SA_RESTART, which QNX does not have. It also
// preempts goroutines with SIGURG. So os.File.Close must finish such a
// close itself. The tests below hold the server and send SIGURG to the
// closing thread.

// closeHandler counts opens and File.Close calls. If closeWait is not nil,
// File.Close waits until it is closed.
type closeHandler struct {
	opens, closes atomic.Int32
	closeWait     chan struct{}
	closing       chan struct{} // gets a value when a waiting Close starts
}

func (h *closeHandler) Open(ctx context.Context, req *resmgr.OpenRequest) (resmgr.File, error) {
	h.opens.Add(1)
	return &closeFile{h}, nil
}

func (h *closeHandler) Stat(ctx context.Context) (resmgr.Info, error) {
	return resmgr.Info{Mode: 0600}, nil
}

type closeFile struct{ h *closeHandler }

func (f *closeFile) Read(ctx context.Context, p []byte, off int64) (int, error) { return 0, nil }

func (f *closeFile) Write(ctx context.Context, p []byte, off int64) (int, error) {
	return len(p), nil
}

func (f *closeFile) Close() error {
	if f.h.closeWait != nil {
		select {
		case f.h.closing <- struct{}{}:
		default:
		}
		<-f.h.closeWait
	}
	f.h.closes.Add(1)
	return nil
}

// serveClose registers h at a new path, with trace as the Server's trace
// function, and serves it until the test ends.
func serveClose(t *testing.T, h resmgr.Handler, trace func(string)) string {
	t.Helper()
	path := fmt.Sprintf("/dev/qnx8go-closetest-%d", os.Getpid())
	srv, err := resmgr.Register(path, h, &resmgr.Options{Trace: trace})
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error)
	go func() { served <- srv.Serve() }()
	t.Cleanup(func() {
		if err := srv.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
		if err := <-served; err != nil {
			t.Errorf("Serve: %v", err)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s still exists after Close: %v", path, err)
		}
	})
	return path
}

// closeUnderSignals calls f.Close on a goroutine locked to its thread and
// sends SIGURG, the runtime's preemption signal, to that thread every
// 10 ms. After hold it calls release, which lets the server answer, and
// waits for Close. early reports that Close returned before release.
func closeUnderSignals(t *testing.T, f *os.File, hold time.Duration, release func()) (err error, early bool, sent int) {
	t.Helper()
	tidc := make(chan int32)
	errc := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		tidc <- nto.PthreadSelf()
		errc <- f.Close()
	}()
	tid := <-tidc
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(hold)
	for {
		select {
		case err := <-errc:
			release()
			return err, true, sent
		case <-tick.C:
			if e := nto.PthreadKill(tid, syscall.SIGURG); e != 0 {
				release()
				t.Fatalf("pthread_kill: %v", e)
			}
			sent++
		case <-deadline:
			release()
			select {
			case err := <-errc:
				return err, false, sent
			case <-time.After(5 * time.Second):
				t.Fatal("Close still blocked 5 s after the server was released")
			}
		}
	}
}

// checkClosed checks that descriptor fd of path is free. fstat must fail
// with EBADF, and the next open of the path must get the same number.
func checkClosed(t *testing.T, path string, fd int) {
	t.Helper()
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != syscall.EBADF {
		t.Errorf("fstat of the closed descriptor %d: %v, want EBADF", fd, err)
	}
	g, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := int(g.Fd()); got != fd {
		t.Errorf("the next open got descriptor %d, want %d (the closed one)", got, fd)
	}
	if err := g.Close(); err != nil {
		t.Error(err)
	}
}

// TestCloseInterrupted closes an os.File while SIGURG is sent to the
// closing thread every 10 ms. It has two subtests:
//
//   - send-blocked: A write on another descriptor holds the server's
//     receive loop in its trace function, so the close message waits to
//     be received. Each signal ends that wait with EINTR, and the
//     descriptor stays open. Close must still return nil and release the
//     descriptor. The server must close the file exactly once.
//   - reply-blocked: The server has received the close, and File.Close
//     waits. The Server's channel has _NTO_CHF_UNBLOCK, so the signals
//     cannot end the wait. The kernel sends the server an unblock pulse
//     instead. The client gets the reply when File.Close returns.
func TestCloseInterrupted(t *testing.T) {
	t.Run("send-blocked", func(t *testing.T) {
		h := &closeHandler{}
		var stall atomic.Bool
		stalled := make(chan struct{}, 1)
		release := make(chan struct{})
		var once sync.Once
		releaseFn := func() { once.Do(func() { close(release) }) }
		path := serveClose(t, h, func(s string) {
			if strings.HasPrefix(s, "write") && stall.CompareAndSwap(true, false) {
				stalled <- struct{}{}
				<-release
			}
		})
		t.Cleanup(releaseFn) // runs before the Server's cleanup

		f, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		w, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		fd := int(f.Fd())
		stall.Store(true)
		werr := make(chan error, 1)
		go func() {
			_, err := w.Write([]byte("x"))
			werr <- err
		}()
		select {
		case <-stalled:
		case <-time.After(5 * time.Second):
			t.Fatal("the server did not receive the write")
		}

		t0 := time.Now()
		err, early, sent := closeUnderSignals(t, f, 300*time.Millisecond, releaseFn)
		if err != nil {
			t.Fatalf("Close while the server could not receive the close message, %d SIGURG sent to the closing thread: %v (server closed %d of %d files)",
				sent, err, h.closes.Load(), h.opens.Load())
		}
		if early {
			t.Fatalf("Close returned nil before the server could receive the close message")
		}
		t.Logf("Close returned nil after %v; %d SIGURG were sent to the closing thread while the server could not receive the message",
			time.Since(t0).Round(time.Millisecond), sent)
		if err := <-werr; err != nil {
			t.Errorf("write: %v", err)
		}
		if n := h.closes.Load(); n != 1 {
			t.Errorf("the server closed %d files after Close, want 1", n)
		}
		checkClosed(t, path, fd)
		if err := w.Close(); err != nil {
			t.Error(err)
		}
		if o, c := h.opens.Load(), h.closes.Load(); o != 3 || c != 3 {
			t.Errorf("%d opens, %d closes, want 3 and 3", o, c)
		}
	})

	t.Run("reply-blocked", func(t *testing.T) {
		h := &closeHandler{closeWait: make(chan struct{}), closing: make(chan struct{}, 1)}
		var once sync.Once
		releaseFn := func() { once.Do(func() { close(h.closeWait) }) }
		path := serveClose(t, h, nil)
		t.Cleanup(releaseFn)

		f, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		fd := int(f.Fd())
		t0 := time.Now()
		err, early, sent := closeUnderSignals(t, f, 300*time.Millisecond, func() {
			select {
			case <-h.closing:
			default:
				t.Errorf("File.Close had not started when the server was released")
			}
			releaseFn()
		})
		if err != nil || early {
			t.Fatalf("Close while the server held the reply, %d SIGURG sent: %v (returned before the server answered: %v)", sent, err, early)
		}
		t.Logf("Close returned nil after %v; %d SIGURG were sent to the closing thread while the server held the reply",
			time.Since(t0).Round(time.Millisecond), sent)
		if n := h.closes.Load(); n != 1 {
			t.Errorf("the server closed %d files after Close, want 1", n)
		}
		checkClosed(t, path, fd)
		if o, c := h.opens.Load(), h.closes.Load(); o != 2 || c != 2 {
			t.Errorf("%d opens, %d closes, want 2 and 2", o, c)
		}
	})
}
