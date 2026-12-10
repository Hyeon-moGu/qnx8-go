// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package resmgr_test

import (
	"context"
	"errors"
	"flag"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino"
	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/internal/nto"
	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/resmgr"
)

var unblockRace = flag.Duration("unblockrace", 3*time.Second, "duration of the second part of TestUnblockRace")

// waitHandler serves a file whose reads wait until the request is
// cancelled. A read that is still waiting after limit gives up with EIO
// and is counted in late. Such a read lost its client's unblock request.
type waitHandler struct {
	limit time.Duration
	late  atomic.Int64
}

func (h *waitHandler) Stat(ctx context.Context) (resmgr.Info, error) {
	return resmgr.Info{Mode: 0644}, nil
}

func (h *waitHandler) Open(ctx context.Context, req *resmgr.OpenRequest) (resmgr.File, error) {
	return waitFile{h}, nil
}

type waitFile struct{ h *waitHandler }

func (f waitFile) Read(ctx context.Context, p []byte, off int64) (int, error) {
	t := time.NewTimer(f.h.limit)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-t.C:
		f.h.late.Add(1)
		return 0, syscall.EIO
	}
}

func (f waitFile) Write(ctx context.Context, p []byte, off int64) (int, error) { return len(p), nil }
func (f waitFile) Close() error                                                { return nil }

func bytesOf[T any](v *T) []byte {
	return unsafe.Slice((*byte)(unsafe.Pointer(v)), unsafe.Sizeof(*v))
}

// rawOpen connects to the channel of srv and opens its first path with an
// _IO_CONNECT message, as open(2) sends it. The messages of the returned
// connection reach the File of that open.
func rawOpen(t testing.TB, srv *resmgr.Server, ioflag uint32) *neutrino.Connection {
	t.Helper()
	co, err := neutrino.Connect(neutrino.LocalNode, 0, srv.ChannelID())
	if err != nil {
		t.Fatal(err)
	}
	var c nto.IoConnect
	c.Type = nto.IO_CONNECT
	c.Subtype = nto.IO_CONNECT_OPEN
	c.Ioflag = ioflag
	c.Path_len = 1 // the empty path and its NUL
	if _, err := co.Send(bytesOf(&c), nil); err != nil {
		co.Close()
		t.Fatalf("_IO_CONNECT open: %v", err)
	}
	return co
}

// readMsg is an _IO_READ of one byte.
func readMsg() []byte {
	var r nto.IoRead
	r.Type = nto.IO_READ
	r.Len = uint16(unsafe.Sizeof(r))
	r.Nbytes = 1
	return bytesOf(&r)
}

// TestUnblockRace checks that a client's unblock request is not lost when
// several goroutines serve. The kernel sends the unblock pulse as soon as
// the client's timeout expires while it waits for the reply. Another
// Serve goroutine can receive the pulse before the goroutine that
// received the request has registered it. The request must then be
// cancelled when it registers.
//
// The clients are goroutines of this process. Each has its own connection
// and open, and reads with Connection.SendTimeout. The read of the File
// waits for the cancellation, so a read whose unblock is lost stays
// blocked. It ends after two seconds with EIO and fails the test.
//
// The first part holds each read request for 50 ms between its receive
// and its dispatch, while the client's timeout is 10 ms. The pulse is
// then always received first. The second part runs without the hold. Its
// timeouts are between 0 and 200 microseconds, which is around the time a
// request takes to be received and registered.
func TestUnblockRace(t *testing.T) {
	h := &waitHandler{limit: 2 * time.Second}
	srv, _ := serveFile(t, "rmunblock", h, 4, nil)

	classify := func(err error) (timedOut, unblocked bool) {
		switch {
		case errors.Is(err, syscall.ETIMEDOUT):
			return true, false // the timeout expired before the server received the request
		case errors.Is(err, syscall.EINTR):
			return false, true // received, then cancelled by the unblock pulse
		}
		return false, false
	}

	// Part 1: the request is held before its dispatch.
	resmgr.SetReceiveHook(func(msg []byte) {
		if len(msg) >= 2 && *(*uint16)(unsafe.Pointer(&msg[0])) == nto.IO_READ {
			time.Sleep(50 * time.Millisecond)
		}
	})
	co := rawOpen(t, srv, nto.IO_FLAG_RD)
	msg := readMsg()
	for i := range 5 {
		t0 := time.Now()
		_, err := co.SendTimeout(msg, nil, 10*time.Millisecond)
		el := time.Since(t0)
		if _, unblocked := classify(err); !unblocked || el > time.Second {
			t.Errorf("held request %d: the read returned %v after %v, want EINTR within about 50 ms", i, err, el.Round(time.Millisecond))
		}
	}
	resmgr.SetReceiveHook(nil)
	co.Close()
	t.Logf("5 requests held for 50 ms before their dispatch, with a client timeout of 10 ms: %d unblock requests lost", h.late.Load())
	held := h.late.Load()
	if held != 0 {
		t.Errorf("%d held reads waited for the limit of %v", held, h.limit)
	}

	// Part 2: no hold, many rounds.
	const clients = 4
	var rounds, timedOut, unblocked, other atomic.Int64
	var slowest, slow atomic.Int64 // the longest read, and the reads of more than 100 ms
	deadline := time.Now().Add(*unblockRace)
	var wg sync.WaitGroup
	for range clients {
		co := rawOpen(t, srv, nto.IO_FLAG_RD)
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer co.Close()
			msg := readMsg()
			for time.Now().Before(deadline) && h.late.Load() == held {
				d := time.Duration(rand.IntN(200)) * time.Microsecond
				t0 := time.Now()
				_, err := co.SendTimeout(msg, nil, d)
				el := int64(time.Since(t0))
				for {
					old := slowest.Load()
					if el <= old || slowest.CompareAndSwap(old, el) {
						break
					}
				}
				if el > int64(100*time.Millisecond) {
					slow.Add(1)
				}
				rounds.Add(1)
				switch to, un := classify(err); {
				case to:
					timedOut.Add(1)
				case un:
					unblocked.Add(1)
				default:
					other.Add(1)
				}
			}
		}()
	}
	wg.Wait()
	t.Logf("%d clients for %v with 4 Serve goroutines: %d reads, %d timed out before they were received, %d cancelled by their unblock pulse, %d others, %d unblock requests lost, slowest read %v, %d reads over 100 ms",
		clients, *unblockRace, rounds.Load(), timedOut.Load(), unblocked.Load(), other.Load(), h.late.Load()-held, time.Duration(slowest.Load()).Round(time.Microsecond), slow.Load())
	if lost := h.late.Load() - held; lost != 0 || other.Load() != 0 {
		t.Errorf("%d reads waited for the limit of %v because their unblock pulse was dropped, %d reads ended with an error other than ETIMEDOUT and EINTR", lost, h.limit, other.Load())
	}
	if unblocked.Load() == 0 {
		t.Errorf("no read was cancelled by an unblock pulse, so the test did not exercise it")
	}
}
