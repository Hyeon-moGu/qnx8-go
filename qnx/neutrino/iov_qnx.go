// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package neutrino

import (
	"syscall"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/internal/nto"
)

// The vectored forms of Send, Reply, Read and Write take the message in
// several buffers, like an iov_t array in C. The kernel gathers the parts
// in order, or scatters into them. A header and a payload then need not be
// copied into one buffer first. Up to maxStackParts parts are passed
// without allocating.

// maxStackParts is the number of parts passed in an array on the stack.
const maxStackParts = 8

// iovecs fills a with the parts of b, or allocates if b has more parts
// than a holds.
func iovecs(a *[maxStackParts]nto.Iovec, b [][]byte) []nto.Iovec {
	v := a[:0]
	if len(b) > len(a) {
		v = make([]nto.Iovec, 0, len(b))
	}
	for _, p := range b {
		var e nto.Iovec
		if len(p) > 0 {
			e.Base = &p[0]
			e.Len = uint64(len(p))
		}
		v = append(v, e)
	}
	return v
}

func first(v []nto.Iovec) *nto.Iovec {
	if len(v) == 0 {
		return nil
	}
	return &v[0]
}

// SendV is Send with the message gathered from the parts of msg and the
// reply scattered into the parts of reply, in order (MsgSendv). It
// returns the status the server gave. The reply fills the parts one after
// another, up to their total size. Signals are blocked on the thread for
// the duration of the call, for the reasons given at Send, because
// MsgSendv blocks exactly as MsgSend does.
func (c *Connection) SendV(msg, reply [][]byte) (int, error) {
	if c.closed.Load() {
		return 0, closedErr("send")
	}
	var sa, ra [maxStackParts]nto.Iovec
	s, r := iovecs(&sa, msg), iovecs(&ra, reply)
	n, e := nto.MsgSendv(int32(c.id), first(s), len(s), first(r), len(r), &nto.BlockSignals, 0, 0)
	if e != 0 {
		if c.closed.Load() {
			return 0, closedErr("send")
		}
		return 0, errnoErr("MsgSendv", e)
	}
	return int(n), nil
}

// ReplyV is Reply with the reply data gathered from parts (MsgReplyv).
// status must not be negative (see Reply). MsgReplyv does not block, like
// MsgReply. The client is waiting for the reply, so the kernel copies the
// data immediately. ReplyV calls it without blocking signals, as Reply
// does.
func (r ReceiveID) ReplyV(status int, parts [][]byte) error {
	if status < 0 {
		return errnoErr("MsgReplyv", syscall.EINVAL)
	}
	var a [maxStackParts]nto.Iovec
	v := iovecs(&a, parts)
	if e := nto.MsgReplyv(int64(r), int64(status), first(v), len(v)); e != 0 {
		return errnoErr("MsgReplyv", e)
	}
	return nil
}

// ReadV is Read into several buffers (MsgReadv). It copies message bytes
// from offset off of the client's message into the parts in order. It
// returns the number of bytes copied, 0 at the end of the message. Like
// MsgRead it does not block, because the client waits for the reply and
// its message stays where it is.
func (r ReceiveID) ReadV(parts [][]byte, off int) (int, error) {
	var a [maxStackParts]nto.Iovec
	v := iovecs(&a, parts)
	n, e := nto.MsgReadv(int64(r), first(v), len(v), off)
	if e != 0 {
		return 0, errnoErr("MsgReadv", e)
	}
	return int(n), nil
}

// WriteV is Write from several buffers (MsgWritev). It copies the parts in
// order into the client's reply buffer at offset off, truncated to the
// buffer. It returns the number of bytes copied. It does not block.
func (r ReceiveID) WriteV(parts [][]byte, off int) (int, error) {
	var a [maxStackParts]nto.Iovec
	v := iovecs(&a, parts)
	n, e := nto.MsgWritev(int64(r), first(v), len(v), off)
	if e != 0 {
		return 0, errnoErr("MsgWritev", e)
	}
	return int(n), nil
}
