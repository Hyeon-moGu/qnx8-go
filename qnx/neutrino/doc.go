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
// A signal makes a blocked call return EINTR, because QNX has no
// SA_RESTART. Receive repeats MsgReceive, which is safe because nothing is
// dequeued. Send instead blocks signals on its thread for the duration of
// MsgSend, because an EINTR there can mean that the server already has the
// message (see Connection.Send).
//
// A thread that receives a message takes the sender's priority, unless the
// channel has ChannelFixedPriority. ServerFlags includes that flag because
// goroutines move between threads, so an inherited priority would carry
// over to unrelated goroutines. The channel that Attach creates does
// inherit the priority. See ServerFlags for the details.
//
// Channel and connection IDs are process-wide, and a received message may
// be replied to from any goroutine, on any thread. Channel and Connection
// are safe for concurrent use. Closing one ends the calls blocked on it.
//
// The steady-state operations (Receive, Reply, Send) do not allocate.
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
// so and keeps state per client sets Channel.SetManualDetach and detaches
// a client's server connection itself, after dropping its state.
//
// The package is built only for qnx/amd64 and qnx/arm64, and without cgo.
// It reaches the C library through assembly trampolines and the runtime's
// entry points for package syscall, as golang.org/x/sys/unix does on
// darwin and openbsd. Structure layouts and constants come from the QNX
// SDP 8.0 headers through cgo -godefs (scripts/gen-neutrino.sh). Every
// statement here about the behavior of QNX 8.0 was checked on QNX 8.0
// targets. The reproducer is qnx/tests/neutrino/facts.c.
//
// Package resmgr, below this one, implements a QNX resource manager on top
// of it.
package neutrino
