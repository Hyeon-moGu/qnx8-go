// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package neutrino

import (
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/internal/nto"
)

// A Connection is the client side of message passing: a connection to a
// channel, over which messages are sent with Send and pulses with
// SendPulse. A Connection is safe for concurrent use; connection IDs are
// valid in every thread of the process (TestConnectionOtherThread).
type Connection struct {
	id     ConnectionID
	named  bool // made by name_open: closed with name_close
	closed atomic.Bool
}

// Connect connects to channel chid of process pid on node nd with
// ConnectAttach(nd, pid, chid, _NTO_SIDE_CHANNEL, _NTO_COF_CLOEXEC). pid 0
// means the calling process.
//
// The connection is always a side channel: without _NTO_SIDE_CHANNEL,
// ConnectAttach takes the lowest free index, which is in the same number
// space as file descriptors, so the connection would appear to the rest
// of the program (and to os.File, dup2, child processes) as a file
// descriptor. Side-channel IDs (_NTO_SIDE_CHANNEL and above) cannot
// collide with them. _NTO_COF_CLOEXEC keeps the connection out of
// programs started with exec, as Go does for its file descriptors.
func Connect(nd NodeID, pid int, chid ChannelID) (*Connection, error) {
	r, e := nto.ConnectAttach(uint32(nd), int32(pid), int32(chid), nto.NTO_SIDE_CHANNEL, nto.NTO_COF_CLOEXEC)
	if e != 0 {
		return nil, errnoErr("ConnectAttach", e)
	}
	return &Connection{id: ConnectionID(r)}, nil
}

// Open connects to the server that attached name (name_open(name, 0)),
// for example a Go server made with Attach or a C server using
// name_attach. On QNX 8.0 name_open returns a side-channel connection ID
// (facts.c, "name-open").
func Open(name string) (*Connection, error) {
	p, err := nto.CString(name)
	if err != nil {
		return nil, err
	}
	r, e := nto.NameOpen(p, 0)
	if e != 0 {
		return nil, errnoErr("name_open", e)
	}
	return &Connection{id: ConnectionID(r), named: true}, nil
}

// ID returns the connection ID.
func (c *Connection) ID() ConnectionID { return c.id }

// Close detaches the connection (ConnectDetach, or name_close for a
// connection made by Open). A goroutine blocked in Send on c returns an
// error wrapping ErrClosed promptly: the kernel ends a MsgSend whose
// connection is detached with EBADF, whether the message was still
// waiting (it is not delivered) or already received (the server's
// reply then fails with ESRCH; facts.c, "detach"). As with file
// descriptors, the number may be reused once Close returns, so a Send
// that starts concurrently with Close may reach a connection created
// meanwhile under the same number.
func (c *Connection) Close() error {
	if !c.closed.CompareAndSwap(false, true) {
		return closedErr("close")
	}
	if c.named {
		if e := nto.NameClose(int32(c.id)); e != 0 {
			return errnoErr("name_close", e)
		}
		return nil
	}
	if e := nto.ConnectDetach(int32(c.id)); e != 0 {
		return errnoErr("ConnectDetach", e)
	}
	return nil
}

// Send sends msg and waits for the reply (MsgSend). It returns the
// status the server gave to MsgReply; up to len(reply) bytes of the
// reply data are in reply. A server's MsgError(errno) is returned as an
// error wrapping errno, as is a negative reply status (MsgSend_r cannot
// tell the two apart).
//
// The calling goroutine's thread blocks in the kernel; the Go scheduler
// runs other goroutines meanwhile. Signals are blocked on that thread for
// the duration of the call. Without that, a signal (the runtime's own
// SIGURG, or any process signal that lands on the thread) would end
// MsgSend with EINTR in one of two situations the caller cannot tell
// apart: while SEND-blocked, when the server has not received the message
// and a retry is safe, and while REPLY-blocked on a channel without
// _NTO_CHF_UNBLOCK, when the server has received it and will act on it
// but cannot reply any more (facts.c, "eintr-send-blocked",
// "eintr-reply-blocked"). Retrying would deliver it twice; returning
// EINTR would lose the reply. With signals blocked neither happens, and
// each Send delivers its message exactly once (TestSignalFlood). An
// EINTR from Send therefore always comes from the server (MsgError(rcvid,
// EINTR)). A signal directed at the thread meanwhile stays pending until
// the call returns. To give up on a Send, use SendTimeout, or Close the
// connection from another goroutine.
//
// Send does not allocate.
func (c *Connection) Send(msg, reply []byte) (int, error) {
	return c.send(msg, reply, 0, 0)
}

// SendTimeout is Send with a timeout armed with TimerTimeout
// (CLOCK_MONOTONIC, _NTO_TIMEOUT_SEND|_NTO_TIMEOUT_REPLY) immediately
// before MsgSend. What a timeout means depends on where the message was
// (facts.c, "send-timeout"):
//
//   - not yet received by the server: Send returns an error wrapping
//     syscall.ETIMEDOUT and the message is not delivered;
//   - received, on a channel without _NTO_CHF_UNBLOCK: Send returns
//     ETIMEDOUT although the server has the message (its reply will fail
//     with ESRCH);
//   - received, on a channel with _NTO_CHF_UNBLOCK (servers made with
//     ServerFlags or Attach): the client stays blocked, the server gets
//     PulseUnblock and decides; Send returns whatever it replies.
func (c *Connection) SendTimeout(msg, reply []byte, d time.Duration) (int, error) {
	return c.send(msg, reply, nto.NTO_TIMEOUT_SEND|nto.NTO_TIMEOUT_REPLY, timeoutNS(d))
}

func (c *Connection) send(msg, reply []byte, tflags uint32, ntime uint64) (int, error) {
	if c.closed.Load() {
		return 0, closedErr("send")
	}
	r, e := nto.MsgSend(int32(c.id), nto.Bytes(msg), len(msg), nto.Bytes(reply), len(reply), &nto.BlockSignals, tflags, ntime)
	if e != 0 {
		if c.closed.Load() {
			return 0, closedErr("send")
		}
		return 0, errnoErr("MsgSend", e)
	}
	return int(r), nil
}

// SendPulse sends a pulse (MsgSendPulse): it does not wait for the server.
// code must be between PulseCodeMin and PulseCodeMax (the negative codes
// belong to the kernel); value arrives as Pulse.Value. priority is the
// priority at which the receiving thread handles the pulse, or
// SenderPriority.
func (c *Connection) SendPulse(priority int, code PulseCode, value int64) error {
	if code < PulseCodeMin || code > PulseCodeMax {
		return errnoErr("MsgSendPulse", syscall.EINVAL)
	}
	if c.closed.Load() {
		return closedErr("send pulse")
	}
	if e := nto.MsgSendPulse(int32(c.id), int32(priority), int32(code), value); e != 0 {
		return errnoErr("MsgSendPulse", e)
	}
	return nil
}
