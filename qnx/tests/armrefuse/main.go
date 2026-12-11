// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

// Command armrefuse checks a Read on a descriptor whose server refuses to
// arm it while input is there.
//
// Before a goroutine waits for a descriptor, the runtime's poller arms it
// with ionotify(_NOTIFY_ACTION_POLLARM). A server may refuse the arm, for
// example with EAGAIN when it has no room for another notification. No
// pulse would end the wait, so the wait fails with ErrNotPollable instead.
// Read usually reads first and waits only after EAGAIN. It waits first
// when no P is idle and the last input arm of the descriptor armed
// (waitReadFirst in internal/poll). A refusal of that arm says nothing
// about the input, so Read must read then.
//
// A goroutine of the program serves a character device on a channel of
// its own. ConnectAttach without _NTO_SIDE_CHANNEL returns a file
// descriptor connected to that channel, and os.NewFile registers it with
// the poller. The server answers the first read with EAGAIN and every
// later read with "hello". It accepts the first arm and refuses every
// later one with EAGAIN. The two reads run with GOMAXPROCS=1, so that no
// P is idle while a goroutine reads.
//
//  1. A Read with a deadline of 1 s reads, gets EAGAIN, arms the
//     descriptor and waits until the deadline.
//  2. A second Read waits first. The server refuses its arm. Read must
//     then read and return "hello".
//
// The program exits with status 1 if the second Read does not return
// "hello". It is built with cgo, for ConnectAttach.
package main

/*
#include <sys/neutrino.h>
*/
import "C"

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino"
)

// Values from the SDP 8.0 headers sys/iomsg.h and sys/dcmd_all.h. The
// package internal/nto of qnx/neutrino generates the same values.
const (
	ioConnect = 0x100 // _IO_CONNECT
	ioRead    = 0x101 // _IO_READ
	ioNotify  = 0x105 // _IO_NOTIFY
	ioDevctl  = 0x106 // _IO_DEVCTL
	ioClose   = 0x116 // _IO_CLOSE

	readNbytesOffset    = 4          // offsetof(struct _io_read, nbytes)
	notifyActionPoll    = 2          // _NOTIFY_ACTION_POLL
	notifyActionPollArm = 3          // _NOTIFY_ACTION_POLLARM
	notifyActionOffset  = 4          // offsetof(struct _io_notify, action)
	notifyReplySize     = 88         // sizeof(struct _io_notify_reply), flags at offset 4
	dcmdAllGetFlags     = 0x40040101 // DCMD_ALL_GETFLAGS
	dcmdAllSetFlags     = 0x80040102 // DCMD_ALL_SETFLAGS
	devctlDcmdOffset    = 4          // offsetof(struct _io_devctl, dcmd)
	devctlSize          = 16         // sizeof(struct _io_devctl), the data follows
	devctlReplySize     = 16         // sizeof(struct _io_devctl_reply), nbytes at offset 8
)

type server struct {
	ch          *neutrino.Channel
	reads, arms atomic.Int32
	flags       atomic.Uint32 // the file status flags of fcntl(F_GETFL)
}

func (s *server) serve() {
	buf := make([]byte, 1024)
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
		switch binary.LittleEndian.Uint16(msg) {
		case ioConnect, ioClose:
			m.Reply(0, nil)
		case ioDevctl:
			s.devctl(&m, msg)
		case ioRead:
			if s.reads.Add(1) == 1 {
				m.Error(syscall.EAGAIN)
				continue
			}
			p := []byte("hello")
			if n >= readNbytesOffset+4 {
				if nb := binary.LittleEndian.Uint32(msg[readNbytesOffset:]); int(nb) < len(p) {
					p = p[:nb]
				}
			}
			m.Reply(len(p), p)
		case ioNotify:
			if n < notifyActionOffset+4 {
				m.Error(syscall.EINVAL)
				continue
			}
			switch binary.LittleEndian.Uint32(msg[notifyActionOffset:]) {
			case notifyActionPoll:
				m.Reply(0, make([]byte, notifyReplySize)) // no condition met
			case notifyActionPollArm:
				if s.arms.Add(1) == 1 {
					m.Reply(0, make([]byte, notifyReplySize)) // armed, no condition met
				} else {
					m.Error(syscall.EAGAIN)
				}
			default:
				m.Error(syscall.ENOSYS)
			}
		default:
			m.Error(syscall.ENOSYS)
		}
	}
}

// devctl answers fcntl(F_GETFL) and fcntl(F_SETFL), which the C library
// sends as DCMD_ALL_GETFLAGS and DCMD_ALL_SETFLAGS.
func (s *server) devctl(m *neutrino.Message, msg []byte) {
	if len(msg) < devctlSize {
		m.Error(syscall.EINVAL)
		return
	}
	r := make([]byte, devctlReplySize+4)
	switch binary.LittleEndian.Uint32(msg[devctlDcmdOffset:]) {
	case dcmdAllGetFlags:
		binary.LittleEndian.PutUint32(r[8:], 4) // nbytes
		binary.LittleEndian.PutUint32(r[devctlReplySize:], s.flags.Load())
		m.Reply(0, r)
	case dcmdAllSetFlags:
		if len(msg) < devctlSize+4 {
			m.Error(syscall.EINVAL)
			return
		}
		s.flags.Store(binary.LittleEndian.Uint32(msg[devctlSize:]))
		m.Reply(0, r[:devctlReplySize])
	default:
		m.Error(syscall.ENOTTY)
	}
}

func main() {
	os.Exit(run())
}

func run() int {
	ch, err := neutrino.NewChannel(neutrino.ServerFlags)
	if err != nil {
		fmt.Println(err)
		return 1
	}
	defer ch.Close()
	s := &server{ch: ch}
	s.flags.Store(syscall.O_RDWR)
	go s.serve()

	// Without _NTO_SIDE_CHANNEL in the index, the connection ID is the
	// lowest free file descriptor.
	fd, err := C.ConnectAttach(0, 0, C.int(ch.ID()), 0, 0)
	if fd < 0 {
		fmt.Println("ConnectAttach:", err)
		return 1
	}
	if err := syscall.SetNonblock(int(fd), true); err != nil {
		fmt.Println("fcntl(F_SETFL, O_NONBLOCK):", err)
		return 1
	}
	f := os.NewFile(uintptr(fd), "armrefuse")
	defer f.Close()
	buf := make([]byte, 64)
	counts := func() string {
		return fmt.Sprintf("The server has answered %d reads and %d arms.", s.reads.Load(), s.arms.Load())
	}

	if err := f.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		fmt.Println("SetReadDeadline:", err, "(the descriptor is not registered with the poller)")
		return 1
	}
	// Restored before f.Close, which also sends a message to the server.
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	t0 := time.Now()
	n, err := f.Read(buf)
	fmt.Printf("Read 1: %d bytes, error %v, after %v. %s\n", n, err, time.Since(t0).Round(time.Millisecond), counts())
	if !errors.Is(err, os.ErrDeadlineExceeded) || s.reads.Load() != 1 || s.arms.Load() != 1 {
		fmt.Println("FAIL: Read 1 must read once, arm once and wait until its deadline")
		return 1
	}

	f.SetReadDeadline(time.Now().Add(time.Second))
	t0 = time.Now()
	n, err = f.Read(buf)
	fmt.Printf("Read 2: %d bytes %q, error %v, after %v. %s\n", n, buf[:n], err, time.Since(t0).Round(time.Millisecond), counts())
	if err != nil || string(buf[:n]) != "hello" {
		fmt.Println("FAIL: Read 2 must return \"hello\" after the refused arm")
		return 1
	}
	fmt.Println("PASS")
	return 0
}
