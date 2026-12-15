// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package neutrino gives Go programs on QNX OS 8.0 the synchronous message
// passing of the QNX Neutrino kernel. It covers channels, connections,
// messages, replies and pulses, and the name service of name_attach and
// name_open.
//
// A server creates a Channel with NewChannel, or with Attach to register a
// name. It receives with Channel.Receive and answers every message with
// Message.Reply or Message.Error. A client makes a Connection with Connect,
// or with Open to find a server by name. It sends with Connection.Send,
// which blocks until the reply, and sends pulses with Connection.SendPulse.
// The peers may be Go or C programs. The messages are bytes, and the calls
// are those of the C library, such as ChannelCreate, MsgReceive and
// MsgSend.
//
//	runtime.LockOSThread() // this thread takes each client's priority, as in C
//	ch, _ := neutrino.Attach("demo")
//	buf := make([]byte, 512)
//	var m neutrino.Message
//	for {
//		n, err := ch.Receive(buf, &m)
//		if err != nil { ... }
//		if m.IsPulse() { continue }
//		m.Reply(0, bytes.ToUpper(buf[:n]))
//	}
//
// # Blocking, signals and threads
//
// MsgReceive and MsgSend block the calling thread in the kernel. They are
// made through the runtime's blocking system-call entry point, so other
// goroutines keep running. Each blocked goroutine holds one OS thread.
//
// A signal makes a blocked call return EINTR, because QNX has no
// SA_RESTART. Receive repeats MsgReceive, which is safe because nothing is
// dequeued (facts.c, "eintr-receive"). For MsgSend an EINTR would be
// ambiguous. While MsgSend is SEND-blocked, the server has not received
// the message (facts.c, "eintr-send-blocked"). While it is REPLY-blocked
// on a channel without ChannelUnblock, the server has received the
// message but cannot reply any more (facts.c, "eintr-reply-blocked").
// Retrying would deliver the message twice, and returning EINTR would lose
// the reply. So Send blocks signals on its thread for the duration of
// MsgSend. Every call whose interruption would leave its effect unknown is
// made the same way, such as MsgRegisterEvent, MsgDeliverEvent and
// name_attach. A signal directed at the thread stays pending until the
// call returns.
//
// Channel and connection IDs are process-wide, and a received message may
// be replied to from any goroutine, on any thread. Channel and Connection
// are safe for concurrent use. Closing one ends the calls blocked on it.
//
// The steady-state operations (Receive, Reply, Send) do not allocate.
//
// # Priorities
//
// A thread that receives a message takes the sender's priority, higher or
// lower than its own, unless the channel has ChannelFixedPriority. The
// thread keeps that priority until it receives again. In Go, goroutines
// move between threads. The inherited priority would land on the
// goroutines that the scheduler runs on that thread in the meantime, and
// their work is unrelated to the client (TestServerPriority,
// TestPriorityClients). ServerFlags therefore includes
// ChannelFixedPriority. A server on such a channel runs at the priority
// its process was started with, as long as no thread of the process has
// taken another priority elsewhere, for example from the channel of
// Attach. The flag keeps the priority of a thread, but it does not restore
// it.
//
// A server that wants to handle each message at its sender's priority
// creates its channel with ChannelUnblock|ChannelDisconnect instead. It
// handles the message on the goroutine that received it, locked to its
// thread with runtime.LockOSThread. Package resmgr does so with its option
// InheritPriority.
//
// # Clients that go away
//
// When a client process has detached its last connection to a channel
// with ChannelDisconnect, or has ended, the server receives a
// PulseDisconnect with the client's server connection ID (scoid). The
// scoid stays allocated until the server detaches it (facts.c,
// "disconnect"). After that a new client may get the same scoid. Receive
// detaches it before it returns the pulse, so a server that keeps state
// per client by scoid should drop that state before it receives again. A
// server that receives on several goroutines cannot ensure that, because
// another goroutine may receive the first message of the new client
// before the state is gone. It sets Channel.SetManualDetach and detaches
// the connection itself, after it has dropped the state of the client.
//
// # Events, vectors, several receivers
//
// A server notifies a client asynchronously with an Event:
//
//  1. The client builds a pulse event for one of its channels with
//     PulseEvent.
//  2. The client registers the event for the server with Event.Register.
//     QNX 8.0 delivers only registered events.
//  3. The client sends the event to the server in a message.
//  4. The server keeps the ReceiveID of that message and replies.
//  5. Later, the server delivers the event with ReceiveID.DeliverEvent,
//     as often as it wants.
//
// See Event for the rules that QNX 8.0 applies to events.
//
// Connection.SendV, ReceiveID.ReplyV, ReadV and WriteV are the vectored
// forms, built on MsgSendv, MsgReplyv, MsgReadv and MsgWritev. With them a
// header and a payload can stay in separate buffers. The rest of a message
// longer than the receive buffer can be read into several buffers.
//
// Any number of goroutines may receive on one Channel. A server that does
// so and keeps state per client detaches the server connections itself
// (see "Clients that go away").
//
// # Device control
//
// Devctl sends a device control command to the resource manager behind a
// file descriptor, with devctl of the C library. A command holds a class,
// a number, a data size and the direction of the data. DevctlNone,
// DevctlFrom, DevctlTo and DevctlToFrom build one as the macros of
// devctl.h do. DevctlCommand, DevctlSize and DevctlDirection take it
// apart. A file of the file system and a Server of package resmgr answer
// DcmdAllGetFlags and DcmdAllSetFlags, which get and set the file status
// flags of the open:
//
//	var b [4]byte
//	_, err := neutrino.Devctl(fd, neutrino.DcmdAllGetFlags, b[:])
//	flags := binary.NativeEndian.Uint32(b[:])
//
// devctl sends one message and waits for the reply, so Devctl blocks and
// handles signals as Send does. DevctlTimeout sets a time limit, as
// SendTimeout does. DevctlV gathers and scatters the data as SendV does.
// The errors of the server arrive as their errno, except ENOSYS, which the
// C library turns into ENOTTY. A server of package resmgr answers devctl
// through a File that is a Devctler.
//
// The package is built only for qnx/amd64 and qnx/arm64, and without cgo.
// It reaches the C library through assembly trampolines and the runtime's
// entry points for package syscall, as golang.org/x/sys/unix does on
// darwin and openbsd. Structure layouts and constants come from the QNX
// SDP 8.0 headers through cgo -godefs (scripts/gen-neutrino.sh). Every
// statement here about the behavior of QNX 8.0 was checked on QNX 8.0
// targets. The reproducers are qnx/tests/neutrino/facts.c and, for device
// control, qnx/tests/neutrino/devctlfacts.c.
//
// Package resmgr, below this one, implements a QNX resource manager on top
// of it.
package neutrino
