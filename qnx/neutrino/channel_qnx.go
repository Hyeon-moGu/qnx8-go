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

// A Channel is the server side of message passing: messages and pulses
// sent to it are received with Receive. A Channel is safe for concurrent
// use; any number of goroutines may receive on it at the same time, and a
// message may be replied to from any goroutine (the rcvid is not tied to
// the receiving thread: TestReplyFromOtherThread).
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
// ChannelDisconnect but without ChannelFixedPriority: a goroutine that
// receives on it runs, until its next receive, at the priority of the
// client it received from, and so does whatever else the scheduler runs
// on that thread meanwhile (TestPriorityClients). A server that must keep
// its own priority uses NewChannel(ServerFlags) instead, with clients that
// connect by process and channel ID (Connect). The channel also behaves
// as one made with ChannelCOIDDisconnect: when a server that the process
// is connected to dies, Receive returns a PulseCOIDDeath pulse for each
// such connection (qnx/tests/serverdeath/cclient.c, "nameattach").
//
// Receive on the channel handles what arrives there besides the
// application's messages: PulseDisconnect
// (the scoid is detached), and messages in the resource-manager range
// _IO_BASE.._IO_MAX, which Receive answers itself and does not return:
// _IO_CONNECT with EOK, everything else with ENOSYS. On QNX 8.0 no
// _IO_CONNECT reached the server, neither for name_open (which returned a
// side-channel connection) nor for open() of /dev/name/local/name (which
// returned a descriptor; facts.c, "name-open"), so that reply only serves
// clients that send one explicitly. Application messages should
// therefore not start with a 16-bit type in that range.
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

// Close destroys the channel: ChannelDestroy, or name_detach for a
// channel made by Attach (which also removes the name and destroys the
// channel). Goroutines blocked in Receive on c return an error wrapping
// ErrClosed promptly (the kernel ends a blocked MsgReceive with ESRCH when
// its channel is destroyed), and clients blocked on the channel get
// ESRCH (facts.c, "destroy"). As with file descriptors, the number is
// free for reuse once Close returns, so a Receive that starts
// concurrently with Close may find a channel created meanwhile under the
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
// bytes. A message longer than buf is not truncated for the sender: the
// rest can be read with m.Read (m.Info.SrcMsgLen is its full length).
//
// The calling goroutine's thread blocks in the kernel; the Go scheduler
// runs other goroutines meanwhile. A signal makes MsgReceive return EINTR
// without dequeuing anything (facts.c, "eintr-receive"); Receive then
// simply calls it again.
//
// Pulses from the kernel are returned like other pulses, after Receive has
// done what the kernel requires of the server: for PulseDisconnect it
// detaches the server connection (ConnectDetach(scoid)); until that is
// done the scoid stays allocated (facts.c, "disconnect"). Because the
// scoid may be given to a new client as soon as it is detached, a server
// that keeps per-client state by scoid should drop it before it receives
// again; a server that receives on several goroutines cannot ensure that
// and detaches itself instead (SetManualDetach). PulseUnblock needs no
// action: the client stays blocked until it is replied to; replying early
// (for example ReceiveID(p.Value).Error(syscall.EINTR)) lets it go sooner.
//
// Receive does not allocate.
func (c *Channel) Receive(buf []byte, m *Message) (int, error) {
	return c.receive(buf, m, 0, 0)
}

// ReceiveTimeout is Receive with a timeout: TimerTimeout(CLOCK_MONOTONIC,
// _NTO_TIMEOUT_RECEIVE) is armed immediately before MsgReceive, with
// signals blocked in between (see the internal package for why). It
// returns an error wrapping syscall.ETIMEDOUT if nothing arrives in time
// d; d <= 0 polls.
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

// ReceivePulse waits for a pulse only (MsgReceivePulse); messages stay
// queued for Receive. Kernel pulses are handled as by Receive.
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
// PulseDisconnect without detaching the server connection: the caller
// must call p.SCOID.Detach() itself, after it has dropped what it keeps
// for that client.
//
// A server that receives on several goroutines at once and keeps state per
// client (open files, rcvids for DeliverEvent) needs this. Once the scoid
// is detached the kernel may give it to a new client at once, and another
// goroutine may receive that client's first message before the goroutine
// that got the pulse has dropped the old client's state; the new client
// would then find it. Detaching only after the state is gone closes that
// window. A server with a single receiving goroutine does not need it.
func (c *Channel) SetManualDetach(manual bool) { c.manual.Store(manual) }

// Detach detaches the server connection (ConnectDetach(scoid)). It is for
// servers that use Channel.SetManualDetach; until it is called after a
// PulseDisconnect the scoid stays allocated (facts.c, "disconnect").
func (id ServerConnectionID) Detach() error {
	if e := nto.ConnectDetach(int32(id)); e != 0 {
		return errnoErr("ConnectDetach", e)
	}
	return nil
}
