// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package resmgr_test

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino"
	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/internal/nto"
)

// The runtime's network poller sends ionotify, a message to the server of
// a descriptor, twice. It sends _NOTIFY_ACTION_POLL when package os
// registers the descriptor, to ask whether the server supports
// notification. It sends _NOTIFY_ACTION_POLLARM when a goroutine is about
// to wait for the descriptor. Package os registers a file only if it is
// not a regular file or a directory and fcntl(F_SETFL, O_NONBLOCK)
// succeeds on it. Package resmgr answers that fcntl (a _IO_DEVCTL
// message) for every file. It serves I/O notification for a Pollable file
// and answers ENOSYS for any other file (poll_qnx.go). It answers an arm
// without waiting and never refuses one with EAGAIN. The tests below need
// a late answer and a refusal, so they use a separate minimal server. It
// accepts fcntl and ionotify like the C library's resource manager
// framework does. It serves a character device whose first read on each
// open fails with EAGAIN.

// Values from the SDP 8.0 headers sys/iomsg.h, sys/iomgr.h and
// sys/dcmd_all.h. Package internal/nto generates the same constants and
// types from those headers.
const (
	ioNotify            = 0x105      // _IO_NOTIFY
	notifyActionPoll    = 2          // _NOTIFY_ACTION_POLL
	notifyActionPollArm = 3          // _NOTIFY_ACTION_POLLARM
	notifyCondInput     = 0x10000000 // _NOTIFY_COND_INPUT
	notifyActionOffset  = 4          // offsetof(struct _io_notify, action)
	notifyReplySize     = 88         // sizeof(struct _io_notify_reply), flags at offset 4
	dcmdAllGetFlags     = 0x40040101 // DCMD_ALL_GETFLAGS
	dcmdAllSetFlags     = 0x80040102 // DCMD_ALL_SETFLAGS
	devctlDcmdOffset    = 4          // offsetof(struct _io_devctl, dcmd)
	devctlReplySize     = 16         // sizeof(struct _io_devctl_reply)
)

// What the server does with an arm (_NOTIFY_ACTION_POLLARM).
const (
	readyArm  = iota // answers immediately that input is there, and reads then return "hello"
	holdArm          // answers after a delay that nothing is there, and reads fail with EAGAIN
	refuseArm        // refuses with EAGAIN, and reads fail with EAGAIN
)

type notifyServer struct {
	path  string
	mode  int
	hold  time.Duration
	armed chan time.Time // holdArm: gets the time when an arm arrives

	reads, polls, arms, devctls atomic.Int32

	ch   *neutrino.Channel
	link int32
	wg   sync.WaitGroup
	mu   sync.Mutex
	offs map[[2]int32]int // readyArm: read offset per connection, -1 before the first read
}

// serveNotify registers and serves a notifyServer until the test ends.
func serveNotify(t *testing.T, mode int, hold time.Duration) *notifyServer {
	t.Helper()
	s := &notifyServer{
		path:  fmt.Sprintf("/dev/qnx8go-notify-%d", os.Getpid()),
		mode:  mode,
		hold:  hold,
		armed: make(chan time.Time, 1),
		offs:  make(map[[2]int32]int),
	}
	p, err := nto.CString(s.path)
	if err != nil {
		t.Fatal(err)
	}
	s.ch, err = neutrino.NewChannel(neutrino.ServerFlags)
	if err != nil {
		t.Fatal(err)
	}
	link, e := nto.PathmgrLink(p, nto.ND_LOCAL_NODE, 0, int32(s.ch.ID()), 0, nto.FTYPE_ANY, nto.PATHMGR_FLAG_SELF)
	if e != 0 {
		s.ch.Close()
		t.Fatalf("pathmgr_link %s: %v", s.path, e)
	}
	s.link = link
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.serve()
	}()
	t.Cleanup(func() {
		nto.Close(s.link)
		s.ch.Close()
		<-done
		s.wg.Wait()
	})
	return s
}

func notifyReply(flags uint32) []byte {
	b := make([]byte, notifyReplySize)
	binary.LittleEndian.PutUint32(b[4:], flags)
	return b
}

func (s *notifyServer) serve() {
	buf := make([]byte, 2048)
	var m neutrino.Message
	for {
		n, err := s.ch.Receive(buf, &m)
		if err != nil {
			return // the channel was closed
		}
		if m.IsPulse() || n < 2 {
			continue
		}
		msg := buf[:n]
		conn := [2]int32{int32(m.Info.SCOID), int32(m.Info.COID)}
		switch binary.LittleEndian.Uint16(msg) {
		case nto.IO_CONNECT:
			s.mu.Lock()
			s.offs[conn] = -1
			s.mu.Unlock()
			m.Reply(0, nil) // every open succeeds
		case nto.IO_STAT:
			var st nto.Stat
			st.Ino = 1
			st.Mode = nto.S_IFCHR | 0600
			st.Nlink = 1
			m.Reply(0, unsafe.Slice((*byte)(unsafe.Pointer(&st)), unsafe.Sizeof(st)))
		case nto.IO_DEVCTL:
			s.devctls.Add(1)
			if n < devctlDcmdOffset+4 {
				m.Error(syscall.EINVAL)
				continue
			}
			r := make([]byte, devctlReplySize+4) // ret_val 0, and flags 0 for GETFLAGS
			switch binary.LittleEndian.Uint32(msg[devctlDcmdOffset:]) {
			case dcmdAllGetFlags:
				binary.LittleEndian.PutUint32(r[8:], 4) // nbytes
				m.Reply(0, r)
			case dcmdAllSetFlags:
				m.Reply(0, r[:devctlReplySize])
			default:
				m.Error(syscall.ENOTTY)
			}
		case nto.IO_READ:
			s.reads.Add(1)
			if s.mode != readyArm {
				m.Error(syscall.EAGAIN)
				continue
			}
			s.mu.Lock()
			off := s.offs[conn]
			if off < 0 {
				s.offs[conn] = 0
			}
			const data = "hello"
			var p []byte
			if off >= 0 && off < len(data) {
				p = []byte(data[off:])
				s.offs[conn] = len(data)
			}
			s.mu.Unlock()
			if off < 0 {
				m.Error(syscall.EAGAIN) // the first read of each open
				continue
			}
			m.Reply(len(p), p)
		case ioNotify:
			if n < notifyActionOffset+4 {
				m.Error(syscall.EINVAL)
				continue
			}
			switch binary.LittleEndian.Uint32(msg[notifyActionOffset:]) {
			case notifyActionPoll:
				s.polls.Add(1)
				m.Reply(0, notifyReply(0))
			case notifyActionPollArm:
				s.arms.Add(1)
				switch s.mode {
				case readyArm:
					m.Reply(0, notifyReply(notifyCondInput))
				case refuseArm:
					m.Error(syscall.EAGAIN)
				case holdArm:
					select {
					case s.armed <- time.Now():
					default:
					}
					rcvid := m.RcvID
					s.wg.Add(1)
					go func() {
						defer s.wg.Done()
						time.Sleep(s.hold)
						rcvid.Reply(0, notifyReply(0)) // armed, nothing there
					}()
				}
			default:
				m.Error(syscall.ENOSYS)
			}
		case nto.IO_CLOSE:
			s.mu.Lock()
			delete(s.offs, conn)
			s.mu.Unlock()
			m.Reply(0, nil)
		default:
			m.Error(syscall.ENOSYS) // dup, lseek and the rest
		}
	}
}

// TestArmHeldGC makes a goroutine wait in an arm that the server answers
// after 500 ms, and calls runtime.GC meanwhile. The stop-the-world must
// not wait for the server.
func TestArmHeldGC(t *testing.T) {
	if !inChild("TestArmHeldGC") {
		out := runChild(t, "TestArmHeldGC", 10*time.Second, "GOMAXPROCS=4")
		t.Logf("%s", out)
		return
	}
	s := serveNotify(t, holdArm, 500*time.Millisecond)
	f, err := os.OpenFile(s.path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	readErr := make(chan error, 1)
	go func() {
		_, err := f.Read(make([]byte, 8))
		readErr <- err
	}()
	var armedAt time.Time
	select {
	case armedAt = <-s.armed:
	case <-time.After(5 * time.Second):
		t.Fatalf("no arm reached the server (reads %d, polls %d, devctls %d)", s.reads.Load(), s.polls.Load(), s.devctls.Load())
	}
	t0 := time.Now()
	runtime.GC()
	gc := time.Since(t0)
	t.Logf("runtime.GC took %v, started %v after the server received the arm, which it answers after 500 ms",
		gc.Round(time.Microsecond), t0.Sub(armedAt).Round(time.Microsecond))
	if gc > 250*time.Millisecond {
		t.Errorf("runtime.GC took %v while a goroutine waited for the server's answer to its arm", gc)
	}
	// The arm is answered after 500 ms and the reader then waits for a
	// pulse that never comes. Closing the file ends its wait.
	time.Sleep(time.Until(armedAt.Add(600 * time.Millisecond)))
	f.Close()
	select {
	case err := <-readErr:
		if !errors.Is(err, os.ErrClosed) {
			t.Errorf("Read after Close: %v, want os.ErrClosed", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Read did not return after Close")
	}
}

// TestArmRefused reads from a descriptor whose server accepts the poller's
// _NOTIFY_ACTION_POLL but refuses every arm with EAGAIN, with a read
// deadline of 1 s. Read must return an error immediately, not spin until
// the deadline.
func TestArmRefused(t *testing.T) {
	s := serveNotify(t, refuseArm, 0)
	f, err := os.OpenFile(s.path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatalf("SetReadDeadline: %v (the file was not registered with the poller; polls %d, devctls %d)", err, s.polls.Load(), s.devctls.Load())
	}
	var r0, r1 syscall.Rusage
	syscall.Getrusage(syscall.RUSAGE_SELF, &r0)
	t0 := time.Now()
	n, err := f.Read(make([]byte, 8))
	el := time.Since(t0)
	syscall.Getrusage(syscall.RUSAGE_SELF, &r1)
	cpu := time.Duration(r1.Utime.Nano() + r1.Stime.Nano() - r0.Utime.Nano() - r0.Stime.Nano())
	t.Logf("Read returned %d, %v after %v; the server answered %d reads with EAGAIN and refused %d arms; CPU time of the process meanwhile %v",
		n, err, el.Round(time.Microsecond), s.reads.Load(), s.arms.Load(), cpu.Round(time.Microsecond))
	switch {
	case err == nil:
		t.Error("Read returned no error")
	case errors.Is(err, os.ErrDeadlineExceeded):
		t.Errorf("Read waited for the deadline (%d arms refused): the arm is retried in a loop", s.arms.Load())
	case s.arms.Load() > 2:
		t.Errorf("%d arms refused in one Read", s.arms.Load())
	}
}
