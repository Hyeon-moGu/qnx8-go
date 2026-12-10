// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package neutrino

import (
	"encoding/binary"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/internal/nto"
)

// A Channel is the server side of message passing. Messages and pulses
// sent to it are received with Receive. A Channel is safe for concurrent
// use. Any number of goroutines may receive on it at the same time, and a
// message may be replied to from any goroutine. The rcvid is not tied to
// the receiving thread (TestReplyFromOtherThread).
type Channel struct {
	id     ChannelID
	attach uintptr // name_attach_t * (C memory) for channels made by Attach
	name   string
	closed atomic.Bool
	manual atomic.Bool // SetManualDetach
}

// NewChannel creates a channel with ChannelCreate(flags). Most servers
// want ServerFlags.
func NewChannel(flags ChannelFlags) (*Channel, error) {
	r, e := nto.ChannelCreate(uint32(flags))
	if e != 0 {
		return nil, errnoErr("ChannelCreate", e)
	}
	return &Channel{id: ChannelID(r)}, nil
}

// Attach registers name in the local name space (/dev/name/local/name)
// with name_attach(NULL, name, 0) and returns the channel name_attach
// created. Clients find it with Open (name_open), from Go or C.
//
// name_attach makes the channel itself, with ChannelUnblock and
// ChannelDisconnect but without ChannelFixedPriority. A goroutine that
// receives on it runs at the priority of the client it received from,
// until its next receive. So does any other goroutine that the scheduler
// runs on that thread in the meantime (TestPriorityClients). A server that
// must keep its priority uses NewChannel(ServerFlags) instead. Its clients
// then connect by process and channel ID with Connect.
//
// The channel also behaves like one made with ChannelCOIDDisconnect. When
// a server that the process is connected to dies, Receive returns a
// PulseCOIDDeath pulse for each such connection
// (qnx/tests/serverdeath/cclient.c, "nameattach").
//
// Receive on the channel handles two kinds of input besides the
// application's messages:
//
//   - It detaches the scoid of a PulseDisconnect.
//   - It answers messages in the resource-manager range from _IO_BASE to
//     _IO_MAX itself and does not return them. It replies EOK to
//     _IO_CONNECT and ENOSYS to everything else.
//
// On QNX 8.0, no _IO_CONNECT reaches the server for name_open, which
// returns a side-channel connection. None reaches it for an open of
// /dev/name/local/name either, which returns a file descriptor (facts.c,
// "name-open"). The EOK reply therefore only serves clients that send
// _IO_CONNECT explicitly. Application messages should not start with a
// 16-bit type in that range.
func Attach(name string) (*Channel, error) {
	p, err := nto.CString(name)
	if err != nil {
		return nil, err
	}
	na, e := nto.NameAttachTo(p, 0)
	if na == 0 {
		return nil, errnoErr("name_attach", e)
	}
	var a nto.NameAttach
	nto.Memcpy(unsafe.Pointer(&a), na, unsafe.Sizeof(a))
	return &Channel{id: ChannelID(a.Chid), attach: na, name: name}, nil
}

// ID returns the channel ID.
func (c *Channel) ID() ChannelID { return c.id }

// Name returns the name given to Attach, or "".
func (c *Channel) Name() string { return c.name }

// Close destroys the channel with ChannelDestroy. For a channel made by
// Attach, it calls name_detach, which also removes the name and destroys
// the channel. Goroutines blocked in Receive on c promptly return an error
// that wraps ErrClosed, because the kernel ends a blocked MsgReceive with
// ESRCH when its channel is destroyed. Clients blocked on the channel get
// ESRCH (facts.c, "destroy"). As with file descriptors, the number is
// free for reuse once Close returns. A Receive that starts concurrently
// with Close may therefore find a channel created meanwhile under the
// same number.
func (c *Channel) Close() error {
	if !c.closed.CompareAndSwap(false, true) {
		return closedErr("close")
	}
	if c.attach != 0 {
		if e := nto.NameDetach(c.attach, 0); e != 0 {
			return errnoErr("name_detach", e)
		}
		return nil
	}
	if e := nto.ChannelDestroy(int32(c.id)); e != 0 {
		return errnoErr("ChannelDestroy", e)
	}
	return nil
}

// Receive waits for a message or a pulse on c (MsgReceive). It returns
// the number of message bytes placed in buf, and fills in m. For a pulse
// it returns 0 and m.IsPulse() is true. buf must hold at least PulseSize
// bytes. A message longer than buf is not truncated for the sender. The
// rest can be read with m.Read, and m.Info.SrcMsgLen is its full length.
//
// The thread of the calling goroutine blocks in the kernel, and the Go
// scheduler runs other goroutines meanwhile. A signal makes MsgReceive
// return EINTR without dequeuing anything (facts.c, "eintr-receive").
// Receive then simply calls it again.
//
// Pulses from the kernel are returned like other pulses, after Receive has
// done what the kernel requires of the server. For PulseDisconnect, it
// detaches the server connection with ConnectDetach(scoid). Until that is
// done, the scoid stays allocated (facts.c, "disconnect"). The scoid may
// be given to a new client as soon as it is detached. A server that keeps
// per-client state by scoid should therefore drop that state before it
// receives again. A server that receives on several goroutines cannot
// ensure that, so it detaches the connection itself (SetManualDetach).
// PulseUnblock needs no action, because the client stays blocked until it
// is replied to. An early reply lets the client go sooner, for example
// ReceiveID(p.Value).Error(syscall.EINTR).
//
// Receive does not allocate.
func (c *Channel) Receive(buf []byte, m *Message) (int, error) {
	return c.receive(buf, m, 0, 0)
}

// ReceiveTimeout is Receive with a timeout. It arms
// TimerTimeout(CLOCK_MONOTONIC, _NTO_TIMEOUT_RECEIVE) immediately before
// MsgReceive, with signals blocked in between. The internal package nto
// explains why. ReceiveTimeout returns an error that wraps
// syscall.ETIMEDOUT if nothing arrives within d. If d <= 0, it polls.
func (c *Channel) ReceiveTimeout(buf []byte, m *Message, d time.Duration) (int, error) {
	return c.receive(buf, m, nto.NTO_TIMEOUT_RECEIVE, timeoutNS(d))
}

func (c *Channel) receive(buf []byte, m *Message, tflags uint32, ntime uint64) (int, error) {
	if len(buf) < PulseSize {
		return 0, errShortBuffer
	}
	var mask *nto.Sigset
	if tflags != 0 {
		mask = &nto.BlockSignals
	}
	for {
		if c.closed.Load() {
			return 0, closedErr("receive")
		}
		var info nto.MsgInfo
		r, e := nto.MsgReceive(int32(c.id), unsafe.Pointer(&buf[0]), len(buf), &info, mask, tflags, ntime)
		if e != 0 {
			if e == syscall.EINTR {
				continue
			}
			if c.closed.Load() {
				return 0, closedErr("receive")
			}
			return 0, errnoErr("MsgReceive", e)
		}
		if r == 0 {
			var p nto.Pulse
			copy(unsafe.Slice((*byte)(unsafe.Pointer(&p)), unsafe.Sizeof(p)), buf)
			*m = Message{Pulse: Pulse{
				Code:  PulseCode(p.Code),
				Value: int64(binary.NativeEndian.Uint64(p.Value[:])),
				SCOID: ServerConnectionID(p.Scoid),
			}}
			c.kernelPulse(&m.Pulse)
			return 0, nil
		}
		m.RcvID = ReceiveID(r)
		m.Pulse = Pulse{}
		m.Info.set(&info)
		n := m.Info.MsgLen
		if c.attach != 0 && n >= 2 {
			if t := binary.NativeEndian.Uint16(buf); t >= nto.IO_BASE && t <= nto.IO_MAX {
				if t == nto.IO_CONNECT {
					m.RcvID.Reply(0, nil)
				} else {
					m.RcvID.Error(syscall.ENOSYS)
				}
				continue
			}
		}
		return n, nil
	}
}

// ReceivePulse waits for a pulse only (MsgReceivePulse). Messages stay
// queued for Receive. Kernel pulses are handled as Receive handles them.
func (c *Channel) ReceivePulse(p *Pulse) error {
	for {
		if c.closed.Load() {
			return closedErr("receive pulse")
		}
		var raw nto.Pulse
		var info nto.MsgInfo
		if e := nto.MsgReceivePulse(int32(c.id), &raw, &info, nil, 0, 0); e != 0 {
			if e == syscall.EINTR {
				continue
			}
			if c.closed.Load() {
				return closedErr("receive pulse")
			}
			return errnoErr("MsgReceivePulse", e)
		}
		*p = Pulse{
			Code:  PulseCode(raw.Code),
			Value: int64(binary.NativeEndian.Uint64(raw.Value[:])),
			SCOID: ServerConnectionID(raw.Scoid),
		}
		c.kernelPulse(p)
		return nil
	}
}

func (c *Channel) kernelPulse(p *Pulse) {
	if p.Code == PulseDisconnect && !c.manual.Load() {
		nto.ConnectDetach(int32(p.SCOID))
	}
}

// SetManualDetach(true) makes Receive and ReceivePulse return
// PulseDisconnect without detaching the server connection. The caller
// must then call p.SCOID.Detach() itself, after it has dropped what it
// keeps for that client.
//
// A server needs this when it receives on several goroutines at the same
// time and keeps state per client, such as open files or rcvids for
// DeliverEvent. Once the scoid is detached, the kernel may give it to a
// new client immediately. Another goroutine may then receive the first
// message of that client before the goroutine that got the pulse has
// dropped the state of the old client. The new client would find that
// state. Detaching only after the state is gone closes that window. A
// server with a single receiving goroutine does not need it.
func (c *Channel) SetManualDetach(manual bool) { c.manual.Store(manual) }

// Detach detaches the server connection with ConnectDetach(scoid). It is
// for servers that use Channel.SetManualDetach. After a PulseDisconnect,
// the scoid stays allocated until Detach is called (facts.c,
// "disconnect").
func (id ServerConnectionID) Detach() error {
	if e := nto.ConnectDetach(int32(id)); e != 0 {
		return errnoErr("ConnectDetach", e)
	}
	return nil
}
