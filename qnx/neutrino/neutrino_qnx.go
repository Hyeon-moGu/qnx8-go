// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package neutrino

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"
	"unsafe"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/internal/nto"
)

// ChannelID is a channel ID (chid), as returned by ChannelCreate.
type ChannelID int32

// ConnectionID is a connection ID (coid), as returned by ConnectAttach or
// name_open. Connections made by this package are side-channel
// connections, with the _NTO_SIDE_CHANNEL bit set.
type ConnectionID int32

// ServerConnectionID is a server connection ID (scoid). It is the
// server-side handle of all connections from one client process to a
// channel. MsgInfo and _PULSE_CODE_DISCONNECT pulses report it.
type ServerConnectionID int32

// ReceiveID identifies a received message (rcvid_t) until it is replied
// to. It is 0 for a pulse.
type ReceiveID int64

// NodeID is a node descriptor (nd). LocalNode is this node.
type NodeID uint32

// LocalNode is ND_LOCAL_NODE (sys/netmgr.h).
const LocalNode NodeID = nto.ND_LOCAL_NODE

// ChannelFlags are the flags of ChannelCreate (_NTO_CHF_*).
type ChannelFlags uint32

const (
	// ChannelUnblock is _NTO_CHF_UNBLOCK. With it, a client that a signal
	// or a timeout interrupts while it is REPLY-blocked stays blocked. The
	// server receives a PulseUnblock pulse whose value is the rcvid.
	ChannelUnblock ChannelFlags = nto.NTO_CHF_UNBLOCK
	// ChannelDisconnect is _NTO_CHF_DISCONNECT. When all connections from
	// a client process are detached, or the process ends, the server
	// receives a PulseDisconnect pulse that carries the scoid.
	ChannelDisconnect ChannelFlags = nto.NTO_CHF_DISCONNECT
	// ChannelThreadDeath is _NTO_CHF_THREAD_DEATH. The channel receives a
	// PulseThreadDeath pulse when a thread of this process ends.
	ChannelThreadDeath ChannelFlags = nto.NTO_CHF_THREAD_DEATH
	// ChannelCOIDDisconnect is _NTO_CHF_COID_DISCONNECT. The channel
	// receives a PulseCOIDDeath pulse when a server that this process is
	// connected to goes away. On QNX 8.0, every channel of the process made
	// with this flag receives one such pulse for each connection to a
	// killed server, file descriptors included
	// (qnx/tests/serverdeath/cclient.c, "coid").
	ChannelCOIDDisconnect ChannelFlags = nto.NTO_CHF_COID_DISCONNECT
	// ChannelFixedPriority is _NTO_CHF_FIXED_PRIORITY. With it, receiving
	// threads do not inherit the priority of the sender (see ServerFlags).
	ChannelFixedPriority ChannelFlags = nto.NTO_CHF_FIXED_PRIORITY
	// ChannelSenderLen is _NTO_CHF_SENDER_LEN.
	ChannelSenderLen ChannelFlags = nto.NTO_CHF_SENDER_LEN
	// ChannelReplyLen is _NTO_CHF_REPLY_LEN.
	ChannelReplyLen ChannelFlags = nto.NTO_CHF_REPLY_LEN
	// ChannelPrivate is _NTO_CHF_PRIVATE.
	ChannelPrivate ChannelFlags = nto.NTO_CHF_PRIVATE

	// ServerFlags are the flags a server should normally use. With them,
	// the server learns about clients that go away and decides itself how
	// to answer a client that is interrupted. It also keeps its priority
	// instead of taking the sender's.
	//
	// ChannelFixedPriority is included because of priority inheritance. On
	// a channel without it, a thread that receives a message takes the
	// sender's priority, higher or lower than its own. The thread keeps
	// that priority until it receives again. In Go, goroutines move between
	// threads. The inherited priority would land on the goroutines that the
	// scheduler runs on that thread in the meantime, and their work is
	// unrelated to the client (TestServerPriority, TestPriorityClients).
	//
	// A Go server on a channel made with ServerFlags runs at the priority
	// its process was started with. This holds while no thread of the
	// process has taken another priority elsewhere, for example from a
	// channel without ChannelFixedPriority such as the one of Attach. The
	// flag keeps the priority of a thread, but it does not restore it.
	//
	// A server that wants to handle each message at its sender's priority
	// creates its channel with ChannelUnblock|ChannelDisconnect instead. It
	// handles the message on the goroutine that received it, locked to its
	// thread with runtime.LockOSThread. The resmgr package does so with
	// its option InheritPriority.
	//
	// The channel of name_attach, which Attach uses, has ChannelUnblock and
	// ChannelDisconnect but not ChannelFixedPriority. On QNX 8.0, a signal
	// to a REPLY-blocked client produces PulseUnblock on it, and a client
	// that ends produces PulseDisconnect (facts.c, "name-open").
	ServerFlags = ChannelUnblock | ChannelDisconnect | ChannelFixedPriority
)

// PulseCode is the code of a pulse. Codes from PulseCodeMin to
// PulseCodeMax are for applications. The kernel sends the negative codes.
type PulseCode int8

const (
	PulseCodeMin PulseCode = nto.PULSE_CODE_MINAVAIL // _PULSE_CODE_MINAVAIL
	PulseCodeMax PulseCode = nto.PULSE_CODE_MAXAVAIL // _PULSE_CODE_MAXAVAIL

	// PulseUnblock is _PULSE_CODE_UNBLOCK. Its value is the rcvid of the
	// interrupted client (see ChannelUnblock).
	PulseUnblock PulseCode = nto.PULSE_CODE_UNBLOCK
	// PulseDisconnect is _PULSE_CODE_DISCONNECT. Its SCOID is the server
	// connection that is gone. Receive detaches it before returning.
	PulseDisconnect PulseCode = nto.PULSE_CODE_DISCONNECT
	// PulseThreadDeath is _PULSE_CODE_THREADDEATH. Its value is the
	// thread ID.
	PulseThreadDeath PulseCode = nto.PULSE_CODE_THREADDEATH
	// PulseCOIDDeath is _PULSE_CODE_COIDDEATH. Its value is the coid.
	PulseCOIDDeath PulseCode = nto.PULSE_CODE_COIDDEATH
	// PulseUnblockTimer is _PULSE_CODE_UNBLOCK_TIMER. Its value is the
	// rcvid.
	PulseUnblockTimer PulseCode = nto.PULSE_CODE_UNBLOCK_TIMER
)

// IsKernel reports whether c is one of the codes the kernel sends.
func (c PulseCode) IsKernel() bool { return c < PulseCodeMin }

// SenderPriority, passed as the priority of SendPulse, delivers the pulse
// at the priority of the calling thread. On QNX 8.0, MsgSendPulse with
// priority -1 makes the receiving thread run at the sender's priority
// (qnx/tests/neutrino/facts.c, "pulse-priority").
const SenderPriority = -1

// Pulse is a received pulse (struct _pulse).
type Pulse struct {
	Code  PulseCode
	Value int64              // value.sival_long: the value given to MsgSendPulse
	SCOID ServerConnectionID // the server connection the pulse came through
}

// MsgInfo describes the sender of a message (struct _msg_info). It is
// filled for messages only. The kernel does not write _msg_info when
// MsgReceive returns a pulse (facts.c, "pulse-info").
type MsgInfo struct {
	Node      NodeID             // nd: the client's node
	SrcNode   NodeID             // srcnd: this node as the client knows it
	PID       int                // client process ID
	TID       int                // client thread ID
	ChID      ChannelID          // the channel the message arrived on
	SCOID     ServerConnectionID // the server connection
	COID      ConnectionID       // the client's connection ID
	Priority  int                // the client thread's priority
	Flags     int                // _NTO_MI_* flags
	MsgLen    int                // bytes received into the buffer
	SrcMsgLen int                // bytes the client sent, may exceed MsgLen (see Message.Read)
	DstMsgLen int                // size of the client's reply buffer
	TypeID    uint32
}

// UnblockRequested reports whether the client asked to be unblocked
// (_NTO_MI_UNBLOCK_REQ). The answer holds for the time the MsgInfo was
// filled in. ReceiveID.Info refreshes it.
func (i *MsgInfo) UnblockRequested() bool { return i.Flags&nto.NTO_MI_UNBLOCK_REQ != 0 }

func (i *MsgInfo) set(r *nto.MsgInfo) {
	*i = MsgInfo{
		Node:      NodeID(r.Nd),
		SrcNode:   NodeID(r.Srcnd),
		PID:       int(r.Pid),
		TID:       int(r.Tid),
		ChID:      ChannelID(r.Chid),
		SCOID:     ServerConnectionID(r.Scoid),
		COID:      ConnectionID(r.Coid),
		Priority:  int(r.Priority),
		Flags:     int(uint16(r.Flags)),
		MsgLen:    int(r.Msglen),
		SrcMsgLen: int(r.Srcmsglen),
		DstMsgLen: int(r.Dstmsglen),
		TypeID:    r.Id,
	}
}

// ErrClosed is returned (wrapped) by operations on a Channel or Connection
// after Close, including operations that were blocked when Close was
// called.
var ErrClosed = errors.New("neutrino: channel or connection closed")

// errShortBuffer is returned for receive buffers that cannot hold a pulse.
var errShortBuffer = errors.New("neutrino: receive buffer shorter than a pulse")

// PulseSize is the smallest buffer Receive accepts, because a pulse is
// received into the same buffer as a message.
const PulseSize = int(unsafe.Sizeof(nto.Pulse{}))

func errnoErr(op string, e syscall.Errno) error {
	return os.NewSyscallError(op, e)
}

func closedErr(op string) error {
	return fmt.Errorf("neutrino: %s: %w", op, ErrClosed)
}

// timeoutNS converts d to the relative nanoseconds of TimerTimeout. A d
// of zero or less means a timeout that has already expired.
func timeoutNS(d time.Duration) uint64 {
	if d <= 0 {
		return 0
	}
	return uint64(d)
}
