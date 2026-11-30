// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package nto

import (
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// TestHelper exercises callHelper's argument passing, errno, signal mask
// and timeout paths directly.
func TestHelper(t *testing.T) {
	chid, e := ChannelCreate(0)
	if e != 0 {
		t.Fatalf("ChannelCreate: %v", e)
	}
	defer ChannelDestroy(chid)
	coid, e := ConnectAttach(ND_LOCAL_NODE, 0, chid, NTO_SIDE_CHANNEL, 0)
	if e != 0 {
		t.Fatalf("ConnectAttach: %v", e)
	}
	defer ConnectDetach(coid)
	if coid&NTO_SIDE_CHANNEL == 0 {
		t.Errorf("coid %#x is not a side channel", coid)
	}

	// Timed receive with nothing queued: ETIMEDOUT after about 50 ms.
	var info MsgInfo
	var buf [64]byte
	t0 := time.Now()
	_, e = MsgReceive(chid, unsafe.Pointer(&buf[0]), len(buf), &info, &BlockSignals, NTO_TIMEOUT_RECEIVE, uint64(50*time.Millisecond))
	if d := time.Since(t0); e != syscall.ETIMEDOUT || d < 40*time.Millisecond || d > 2*time.Second {
		t.Fatalf("timed MsgReceive = %v after %v, want ETIMEDOUT after 50ms", e, d)
	}

	// Round trip with a 64-bit status.
	done := make(chan int64)
	go func() {
		reply := make([]byte, 8)
		st, _ := MsgSend(coid, unsafe.Pointer(&[]byte("ping")[0]), 4, unsafe.Pointer(&reply[0]), len(reply), &BlockSignals, 0, 0)
		done <- st
	}()
	rcvid, _ := MsgReceive(chid, unsafe.Pointer(&buf[0]), len(buf), &info, nil, 0, 0)
	if rcvid <= 0 || string(buf[:info.Msglen]) != "ping" {
		t.Fatalf("MsgReceive = %d, %q", rcvid, buf[:info.Msglen])
	}
	const big = int64(1) << 40
	if e := MsgReply(rcvid, big, nil, 0); e != 0 {
		t.Fatalf("MsgReply: %v", e)
	}
	if st := <-done; st != big {
		t.Fatalf("MsgSend status = %d, want %d", st, big)
	}

	// errno from a non-_r function.
	p, _ := CString("/no/such/name/m7")
	fd, errno := NameOpen(p, 0)
	if fd != -1 || errno != syscall.ENOENT {
		t.Fatalf("name_open of a missing name = %d, %v", fd, errno)
	}
	// Error numbers of both signs are decoded (facts.c, "r-convention").
	if e := ChannelDestroy(chid + 1000); e != syscall.ESRCH {
		t.Errorf("ChannelDestroy(bad) = %v, want ESRCH", e)
	}
	if e := MsgError(12345, 5); e != syscall.ESRCH {
		t.Errorf("MsgError(bad) = %v, want ESRCH", e)
	}
	if e := MsgReply(12345, 0, nil, 0); e != syscall.ESRCH {
		t.Errorf("MsgReply(bad) = %v, want ESRCH", e)
	}
	if e := ConnectDetach(0x40001234); e != syscall.EINVAL {
		t.Errorf("ConnectDetach(bad) = %v, want EINVAL", e)
	}
}
