// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package neutrino

import (
	"encoding/binary"
	"errors"
	"unsafe"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/internal/nto"
)

// An Event is how a server notifies a client. It is a struct sigevent
// (sys/siginfo.h) that the client fills in, registers for the server and
// passes to it in a message. The server delivers it later with
// ReceiveID.DeliverEvent, at any time and as often as it wants. This is
// how a QNX server tells a client that something changed, and ionotify
// works the same way. Package neutrino makes pulse events. A Go client
// receives them with Channel.Receive or Channel.ReceivePulse, and a C
// client with MsgReceive or MsgReceivePulse.
//
// The client side:
//
//	ch, _ := neutrino.NewChannel(0)          // where the pulses arrive
//	self, _ := neutrino.Connect(neutrino.LocalNode, 0, ch.ID())
//	ev := neutrino.PulseEvent(self, neutrino.SenderPriority, code, value)
//	ev.Register(server)                      // MsgRegisterEvent: for this server only
//	msg = ev.AppendBinary(msg)               // in the request to the server
//	...
//	ch.ReceivePulse(&p)                      // p.Code == code
//
// and the server side:
//
//	ev, _ := neutrino.EventFromBytes(msg[off:])
//	m.Reply(0, nil)
//	...
//	rcvid.DeliverEvent(&ev)                  // MsgDeliverEvent
//
// On QNX 8.0 (qnx/tests/neutrino/facts.c, "events"):
//
//   - The kernel delivers only an event that the client registered with
//     MsgRegisterEvent. Register registers it for the process of the
//     delivering server, and RegisterAnyServer for any server. For any
//     other event, DeliverEvent fails with EACCES and nothing arrives.
//   - The rcvid of a message stays usable for DeliverEvent after the
//     message has been replied to, and after the client has sent other
//     messages. It stays usable for as long as the client has a
//     connection to the server's channel. When the client's last
//     connection goes away, DeliverEvent fails with ESRCH. But once the
//     client connects again and gets the same server connection ID, the
//     old rcvid delivers again. A server must therefore forget the rcvids
//     of a client when it receives the client's PulseDisconnect, before
//     the server connection is detached (see Channel.SetManualDetach).
//   - A value set by the server with SetValue arrives only if the client
//     made the event updateable with SetUpdateable before registering it.
//     Otherwise the registered value arrives.
//
// Registering takes one of the 255 event registrations a QNX 8.0 process
// may hold (PORTING_NOTES, ionotify facts). Unregister gives it back.
type Event struct {
	raw nto.Sigevent
}

// EventSize is the size of struct sigevent. It is the number of bytes an
// Event occupies in a message (AppendBinary, EventFromBytes).
const EventSize = int(unsafe.Sizeof(nto.Sigevent{}))

// ErrEventFormat is returned by EventFromBytes for a short buffer.
var ErrEventFormat = errors.New("neutrino: event shorter than struct sigevent")

// PulseEvent returns an event that, when delivered, sends a pulse with
// code and value over conn (SIGEV_PULSE_INIT). conn is a connection to a
// channel of the calling process, usually made with Connect(LocalNode, 0,
// ch.ID()). priority is the pulse's priority, or SenderPriority
// (SIGEV_PULSE_PRIO_INHERIT).
func PulseEvent(conn *Connection, priority int, code PulseCode, value int64) Event {
	var e Event
	e.raw.Notify = nto.SIGEV_PULSE
	*e.int32At(nto.SIGEV_COID_OFF) = int32(conn.ID())
	if priority == SenderPriority {
		priority = nto.SIGEV_PULSE_PRIO_INHERIT
	}
	*e.int16At(nto.SIGEV_PRIORITY_OFF) = int16(priority)
	*e.int16At(nto.SIGEV_CODE_OFF) = int16(code)
	e.SetValue(value)
	return e
}

func (e *Event) int32At(off uintptr) *int32 {
	return (*int32)(unsafe.Add(unsafe.Pointer(&e.raw), off))
}

func (e *Event) int16At(off uintptr) *int16 {
	return (*int16)(unsafe.Add(unsafe.Pointer(&e.raw), off))
}

// SetUpdateable sets SIGEV_FLAG_UPDATEABLE, which lets the server choose
// the value of each delivery (SetValue). It must be called before
// Register.
func (e *Event) SetUpdateable() { e.raw.Notify |= nto.SIGEV_FLAG_UPDATEABLE }

// IsPulse reports whether e is a pulse event (SIGEV_PULSE).
func (e *Event) IsPulse() bool { return e.raw.Notify&nto.SIGEV_TYPE_MASK == nto.SIGEV_PULSE }

// Registered reports whether e is in the form MsgRegisterEvent gives it
// (SIGEV_FLAG_HANDLE set).
func (e *Event) Registered() bool { return e.raw.Notify&nto.SIGEV_FLAG_HANDLE != 0 }

// Code returns the pulse code.
func (e *Event) Code() PulseCode { return PulseCode(*e.int16At(nto.SIGEV_CODE_OFF)) }

// Value returns the value (sigev_value.sival_long).
func (e *Event) Value() int64 {
	return int64(binary.NativeEndian.Uint64(e.raw.Value[:]))
}

// SetValue sets the value. A server may set it before DeliverEvent. It
// arrives only if the client made the event updateable.
func (e *Event) SetValue(v int64) { binary.NativeEndian.PutUint64(e.raw.Value[:], uint64(v)) }

// Register registers e for the server at the other end of the connection
// server, with MsgRegisterEvent(e, coid). Only the process of that server
// can deliver it. The kernel rewrites e into its registered form, which is
// what must be sent to the server.
//
// MsgRegisterEvent does not block. It is called with signals blocked,
// like every call in this package whose interruption would leave its
// effect unknown.
func (e *Event) Register(server *Connection) error {
	if ex := nto.MsgRegisterEvent(&e.raw, int32(server.ID())); ex != 0 {
		return errnoErr("MsgRegisterEvent", ex)
	}
	return nil
}

// RegisterAnyServer registers e for every server
// (_NTO_REGEVENT_ALLOW_ANY_SERVER).
func (e *Event) RegisterAnyServer() error {
	if ex := nto.MsgRegisterEvent(&e.raw, nto.NTO_REGEVENT_ALLOW_ANY_SERVER); ex != 0 {
		return errnoErr("MsgRegisterEvent", ex)
	}
	return nil
}

// Unregister gives up the registration of e (MsgUnregisterEvent).
func (e *Event) Unregister() error {
	if ex := nto.MsgUnregisterEvent(&e.raw); ex != 0 {
		return errnoErr("MsgUnregisterEvent", ex)
	}
	return nil
}

// AppendBinary appends the EventSize bytes of e's struct sigevent, in the
// layout of the C header, to b. The layout is that of the architecture the
// program runs on. Client and server are on the same node.
func (e *Event) AppendBinary(b []byte) ([]byte, error) {
	return append(b, unsafe.Slice((*byte)(unsafe.Pointer(&e.raw)), EventSize)...), nil
}

// EventFromBytes returns the event in the first EventSize bytes of b. A
// client puts the event there with AppendBinary, and a C client copies
// its struct sigevent there.
func EventFromBytes(b []byte) (Event, error) {
	var e Event
	if len(b) < EventSize {
		return e, ErrEventFormat
	}
	copy(unsafe.Slice((*byte)(unsafe.Pointer(&e.raw)), EventSize), b)
	return e, nil
}

// DeliverEvent delivers e to the client that sent the message r
// (MsgDeliverEvent). r may have been replied to already, because the
// rcvid stays usable while the client keeps a connection to the channel
// (see Event). It fails with EACCES if the client did not register e for
// this server, and with ESRCH if the client has gone. It may be called
// from any goroutine.
//
// MsgDeliverEvent does not block, because the kernel queues the pulse. It
// is called with signals blocked so that an EINTR cannot leave it unknown
// whether the event was delivered.
func (r ReceiveID) DeliverEvent(e *Event) error {
	if ex := nto.MsgDeliverEvent(int64(r), &e.raw); ex != 0 {
		return errnoErr("MsgDeliverEvent", ex)
	}
	return nil
}
