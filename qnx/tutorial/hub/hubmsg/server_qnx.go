// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package hubmsg

import (
	"context"
	"errors"
	"log"
	"syscall"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino"
	"github.com/Hyeon-moGu/qnx8-go/qnx/tutorial/hub"
)

// ServeName attaches name (name_attach: /dev/name/local/NAME) and serves
// the hub's messages on it until ctx is cancelled; then it detaches the
// name and returns.
func ServeName(ctx context.Context, name string, s hub.Sensors) error {
	ch, err := neutrino.Attach(name)
	if err != nil {
		return err
	}
	log.Printf("messages: attached %s (chid %d)", name, ch.ID())
	served := make(chan error, 1)
	go func() { served <- Serve(ch, s) }()
	select {
	case err := <-served: // Serve failed by itself
		return errors.Join(err, ch.Close())
	case <-ctx.Done():
	}
	// name_detach removes the name and destroys the channel, which ends
	// the MsgReceive that Serve is blocked in.
	err = ch.Close()
	err = errors.Join(err, <-served)
	log.Printf("messages: detached %s", name)
	return err
}

// Serve receives the hub's messages and pulses on ch and answers them
// from s, until ch is closed; then it returns nil. It is the receive loop
// of a C server (MsgReceive, then MsgReply or MsgError) written in Go.
//
// The goroutine that calls Serve blocks in MsgReceive while it waits, and
// holds an OS thread meanwhile; the Go scheduler runs the rest of the
// program on other threads. Several goroutines may call Serve on the same
// channel, like the threads of a C server's pool; one is plenty for an
// in-memory store.
func Serve(ch *neutrino.Channel, s hub.Sensors) error {
	buf := make([]byte, 64) // larger than any request, and than a pulse
	out := make([]byte, ReplySize)
	var m neutrino.Message
	for {
		n, err := ch.Receive(buf, &m)
		if errors.Is(err, neutrino.ErrClosed) {
			return nil
		}
		if err != nil {
			return err
		}
		if m.IsPulse() {
			// Kernel pulses (a client process went away) need nothing
			// more: Receive has already done what the kernel requires.
			if m.Pulse.Code == PulseEvent {
				// A pulse has no reply, so an error has nobody to go to;
				// Add fails only for values that are not finite.
				_, _ = s.Add(EventsSensor, float64(m.Pulse.Value))
			}
			continue
		}
		answer(&m, buf[:n], s, out)
	}
}

// answer replies to one message. The errors of Reply and Error are
// ignored: they fail only if the client is gone (it was killed while
// waiting), and then there is nobody to tell.
func answer(m *neutrino.Message, msg []byte, s hub.Sensors, out []byte) {
	req, err := DecodeRequest(msg)
	if err != nil {
		_ = m.Error(syscall.EINVAL)
		return
	}
	var r hub.Reading
	switch req.Type {
	case TypeSet:
		if r, err = s.Set(req.Name, req.Value); err != nil {
			_ = m.Error(syscall.EINVAL)
			return
		}
	case TypeGet:
		var ok bool
		if r, ok = s.Get(req.Name); !ok {
			_ = m.Error(syscall.ENOENT)
			return
		}
	default:
		_ = m.Error(syscall.ENOSYS)
		return
	}
	rep := ReplyOf(r)
	b, err := rep.Encode(out)
	if err != nil { // cannot happen: out is ReplySize bytes
		_ = m.Error(syscall.EIO)
		return
	}
	_ = m.Reply(0, b)
}
