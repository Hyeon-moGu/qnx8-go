// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package neutrino

import (
	"syscall"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/internal/nto"
)

// A Message is what Receive returns: a message from a client, to be
// replied to, or a pulse. A Message is a plain value; the caller owns it
// and may reuse it for the next Receive once it has been replied to.
type Message struct {
	// RcvID identifies the client until the message is replied to; it is
	// 0 for a pulse.
	RcvID ReceiveID
	// Info describes the sender. It is the zero value for a pulse.
	Info MsgInfo
	// Pulse is the pulse, if RcvID is 0.
	Pulse Pulse
}

// IsPulse reports whether m is a pulse rather than a message.
func (m *Message) IsPulse() bool { return m.RcvID == 0 }

// Reply replies to the message (MsgReply); see ReceiveID.Reply.
func (m *Message) Reply(status int, data []byte) error { return m.RcvID.Reply(status, data) }

// Error replies to the message with an error (MsgError); see
// ReceiveID.Error.
func (m *Message) Error(errno syscall.Errno) error { return m.RcvID.Error(errno) }

// Read reads message bytes at offset off (MsgRead); see ReceiveID.Read.
func (m *Message) Read(p []byte, off int) (int, error) { return m.RcvID.Read(p, off) }

// Write writes reply bytes at offset off (MsgWrite); see ReceiveID.Write.
func (m *Message) Write(p []byte, off int) (int, error) { return m.RcvID.Write(p, off) }

// ReplyV replies with data in several parts (MsgReplyv); see
// ReceiveID.ReplyV.
func (m *Message) ReplyV(status int, parts [][]byte) error { return m.RcvID.ReplyV(status, parts) }

// ReadV reads message bytes into several buffers (MsgReadv); see
// ReceiveID.ReadV.
func (m *Message) ReadV(parts [][]byte, off int) (int, error) { return m.RcvID.ReadV(parts, off) }

// WriteV writes reply bytes from several buffers (MsgWritev); see
// ReceiveID.WriteV.
func (m *Message) WriteV(parts [][]byte, off int) (int, error) { return m.RcvID.WriteV(parts, off) }

// Reply replies to the client with status and data (MsgReply). The
// client's Send returns status and the data is copied into its reply
// buffer, truncated to the buffer's size. status must not be negative:
// the client cannot tell a negative status from an error (MsgSend_r
// returns -errno; a reply status of -5 arrives as -5, the same as EIO,
// facts.c "r-convention"), so Reply rejects it with EINVAL and the
// message stays unreplied. A rcvid may be replied to from any thread of
// the process. Reply does not allocate.
func (r ReceiveID) Reply(status int, data []byte) error {
	if status < 0 {
		return errnoErr("MsgReply", syscall.EINVAL)
	}
	if e := nto.MsgReply(int64(r), int64(status), nto.Bytes(data), len(data)); e != 0 {
		return errnoErr("MsgReply", e)
	}
	return nil
}

// Error replies to the client with an error (MsgError): the client's Send
// returns an error wrapping errno. Error(0) makes Send return status 0.
func (r ReceiveID) Error(errno syscall.Errno) error {
	if e := nto.MsgError(int64(r), int32(errno)); e != 0 {
		return errnoErr("MsgError", e)
	}
	return nil
}

// Read copies message bytes from offset off of the client's message into
// p (MsgRead) and returns the number of bytes copied, 0 at the end of the
// message. It is the way to get the parts of a message that did not fit
// in the receive buffer.
func (r ReceiveID) Read(p []byte, off int) (int, error) {
	n, e := nto.MsgRead(int64(r), nto.Bytes(p), len(p), off)
	if e != 0 {
		return 0, errnoErr("MsgRead", e)
	}
	return int(n), nil
}

// Write copies p into the client's reply buffer at offset off (MsgWrite),
// truncated to the buffer, and returns the number of bytes copied. The
// client stays blocked until Reply or Error, whose data (if any) is
// written at offset 0.
func (r ReceiveID) Write(p []byte, off int) (int, error) {
	n, e := nto.MsgWrite(int64(r), nto.Bytes(p), len(p), off)
	if e != 0 {
		return 0, errnoErr("MsgWrite", e)
	}
	return int(n), nil
}

// Info refreshes the information about the client (MsgInfo), for
// example to check MsgInfo.UnblockRequested during a long operation.
func (r ReceiveID) Info(info *MsgInfo) error {
	var raw nto.MsgInfo
	if e := nto.MsgInfoOf(int64(r), &raw); e != 0 {
		return errnoErr("MsgInfo", e)
	}
	info.set(&raw)
	return nil
}
