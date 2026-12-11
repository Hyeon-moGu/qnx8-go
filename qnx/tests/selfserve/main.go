// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

// Command selfserve checks os.NewFile on a descriptor that a goroutine of
// the same process serves, while the program has one P.
//
// os.NewFile asks whether the descriptor is non-blocking with
// fcntl(F_GETFL). On QNX that is a message to the server of the
// descriptor, here a goroutine of this program. The goroutine needs a P
// to receive the message and to reply. So the goroutine that calls fcntl
// must give up its P while it waits, as it does in any other system call
// that sends a message.
//
// A goroutine serves a channel and answers the two device control
// messages that the C library sends for F_GETFL and F_SETFL.
// ConnectAttach without _NTO_SIDE_CHANNEL returns a file descriptor
// connected to that channel. With GOMAXPROCS=1 the program then calls
// os.NewFile ten times.
//
// A C thread ends the program with status 1 if that takes more than ten
// seconds. A goroutine could not do it, because no P would be free. The
// program is built with cgo, for ConnectAttach and that thread.
package main

/*
#include <pthread.h>
#include <unistd.h>
#include <sys/neutrino.h>

static void *watch(void *arg) {
	static const char msg[] = "FAIL: os.NewFile did not return within 10 s\n";
	(void)arg;
	sleep(10);
	write(1, msg, sizeof msg - 1);
	_exit(1);
	return 0;
}

static int start_watch(void) {
	pthread_t t;
	return pthread_create(&t, 0, watch, 0);
}
*/
import "C"

import (
	"encoding/binary"
	"fmt"
	"os"
	"runtime"
	"sync/atomic"
	"syscall"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino"
)

// Values from the SDP 8.0 headers sys/iomsg.h and sys/dcmd_all.h. The
// package internal/nto of qnx/neutrino generates the same values.
const (
	ioConnect = 0x100 // _IO_CONNECT
	ioDevctl  = 0x106 // _IO_DEVCTL
	ioClose   = 0x116 // _IO_CLOSE

	dcmdAllGetFlags  = 0x40040101 // DCMD_ALL_GETFLAGS
	dcmdAllSetFlags  = 0x80040102 // DCMD_ALL_SETFLAGS
	devctlDcmdOffset = 4          // offsetof(struct _io_devctl, dcmd)
	devctlSize       = 16         // sizeof(struct _io_devctl), the data follows
	devctlReplySize  = 16         // sizeof(struct _io_devctl_reply), nbytes at offset 8
)

type server struct {
	ch      *neutrino.Channel
	devctls atomic.Int32
	flags   atomic.Uint32 // the file status flags of fcntl(F_GETFL)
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
			s.devctls.Add(1)
			s.devctl(&m, msg)
		default:
			m.Error(syscall.ENOSYS)
		}
	}
}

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
	defer syscall.Close(int(fd))
	if rc := C.start_watch(); rc != 0 {
		fmt.Println("pthread_create:", syscall.Errno(rc))
		return 1
	}

	// Restored before the deferred calls, which send messages to the
	// server too.
	old := runtime.GOMAXPROCS(1)
	for i := 0; i < 10; i++ {
		// The file is not closed, so that the descriptor stays open
		// for the next round. The finalizer is not wanted either.
		f := os.NewFile(uintptr(fd), "selfserve")
		runtime.SetFinalizer(f, nil)
		if f == nil {
			runtime.GOMAXPROCS(old)
			fmt.Println("FAIL: os.NewFile returned nil")
			return 1
		}
	}
	runtime.GOMAXPROCS(old)

	if n := s.devctls.Load(); n < 10 {
		fmt.Printf("FAIL: the server has answered %d device control messages, want at least 10\n", n)
		return 1
	}
	fmt.Printf("os.NewFile returned 10 times with GOMAXPROCS=1. The server has answered %d device control messages.\n", s.devctls.Load())
	fmt.Println("PASS")
	return 0
}
