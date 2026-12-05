// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package neutrino gives Go programs on QNX OS 8.0 the synchronous message
// passing of the QNX Neutrino kernel: channels, connections, messages,
// replies and pulses, and the name service of name_attach and name_open.
//
// A server creates a Channel (NewChannel, or Attach to register a name),
// receives with Channel.Receive and answers every message with
// Message.Reply or Message.Error. A client makes a Connection (Connect, or
// Open to find a server by name), sends with Connection.Send, which blocks
// until the reply, and sends pulses with Connection.SendPulse. The peers
// may be Go or C programs: the messages are bytes and the calls are the
// C library's ChannelCreate, MsgReceive, MsgSend and so on.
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
// goroutines keep running; each blocked goroutine holds one OS thread.
// A signal makes a blocked call return EINTR (QNX has no SA_RESTART).
// Receive repeats MsgReceive, which is safe because nothing is dequeued.
// Send blocks signals on its thread for the duration of MsgSend instead,
// because an EINTR there can mean that the server already has the message
// (see Connection.Send).
//
// A thread that receives a message takes the sender's priority unless the
// channel has ChannelFixedPriority, which ServerFlags includes: goroutines
// move between threads, so an inherited priority would carry over to
// unrelated goroutines (see ServerFlags; Attach's channel inherits).
//
// Channel and connection IDs are process-wide, and a received message may
// be replied to from any goroutine, on any thread. Channel and Connection
// are safe for concurrent use. Closing one ends the calls blocked on it.
//
// The steady-state operations (Receive, Reply, Send) do not allocate.
//
// # Events, vectors, several receivers
//
// A server notifies a client asynchronously with an Event: the client
// builds a pulse event for a channel of its own (PulseEvent), registers it
// for the server (Event.Register; QNX 8.0 delivers no other event) and
// sends it in a message; the server keeps the message's ReceiveID and,
// after replying, delivers the event whenever it wants
// (ReceiveID.DeliverEvent). See Event for the rules measured on QNX 8.0.
//
// Connection.SendV, ReceiveID.ReplyV, ReadV and WriteV are the vectored
// forms (MsgSendv, MsgReplyv, MsgReadv, MsgWritev): a header and a
// payload in separate buffers, and the rest of a message longer than the
// receive buffer read into several.
//
// Any number of goroutines may receive on one Channel. A server that does
// so and keeps state per client sets Channel.SetManualDetach and detaches
// a client's server connection itself, after dropping its state.
//
// The package is built only for GOOS=qnx (GOARCH amd64 or arm64), without
// cgo: it reaches the C library through assembly trampolines and the
// runtime's entry points for package syscall, as golang.org/x/sys/unix does
// on darwin and openbsd. Structure layouts and constants come from the QNX
// SDP 8.0 headers through cgo -godefs (scripts/gen-neutrino.sh). Every
// statement here about how QNX 8.0 behaves was checked on QNX 8.0 targets;
// the reproducer is qnx/tests/neutrino/facts.c.
//
// Package resmgr, below this one, implements a QNX resource manager on top
// of it.
package neutrino
