// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package hubmsg

import (
	"errors"
	"syscall"
	"testing"
	"time"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino"
	"github.com/Hyeon-moGu/qnx8-go/qnx/tutorial/hub"
)

// TestServe runs Serve on a channel of its own (no name is attached) and
// talks to it as a client would: messages with Send, a pulse.
func TestServe(t *testing.T) {
	ch, err := neutrino.NewChannel(neutrino.ServerFlags)
	if err != nil {
		t.Fatal(err)
	}
	st := hub.NewStore()
	served := make(chan error)
	go func() { served <- Serve(ch, st) }()
	conn, err := neutrino.Connect(neutrino.LocalNode, 0, ch.ID())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	send := func(r Request) (Reply, error) {
		msg, err := r.Encode(make([]byte, RequestSize))
		if err != nil {
			t.Fatal(err)
		}
		reply := make([]byte, ReplySize)
		if _, err := conn.Send(msg, reply); err != nil {
			return Reply{}, err
		}
		return DecodeReply(reply)
	}

	before := time.Now()
	r, err := send(Request{Type: TypeSet, Name: "setpoint", Value: 21.5})
	if err != nil || r.Value != 21.5 || r.Updates != 1 || r.Time.Before(before.Add(-time.Second)) {
		t.Errorf("set: %+v, %v", r, err)
	}
	if r, err := send(Request{Type: TypeGet, Name: "setpoint"}); err != nil || r.Value != 21.5 {
		t.Errorf("get: %+v, %v", r, err)
	}
	if _, err := send(Request{Type: TypeGet, Name: "nothing"}); !errors.Is(err, syscall.ENOENT) {
		t.Errorf("get of an unknown sensor: %v, want ENOENT", err)
	}
	if _, err := send(Request{Type: 0x4899, Name: "temp"}); !errors.Is(err, syscall.ENOSYS) {
		t.Errorf("unknown type: %v, want ENOSYS", err)
	}
	if _, err := conn.Send([]byte{1, 0x48}, nil); !errors.Is(err, syscall.EINVAL) {
		t.Errorf("short message: %v, want EINVAL", err)
	}

	for range 3 {
		if err := conn.SendPulse(neutrino.SenderPriority, PulseEvent, 2); err != nil {
			t.Fatal(err)
		}
	}
	// Pulses are not answered: wait until all three have been handled.
	for i := 0; ; i++ {
		if r, ok := st.Get(EventsSensor); ok && r.Value == 6 {
			break
		}
		if i == 500 {
			t.Fatal("events did not reach 6")
		}
		time.Sleep(10 * time.Millisecond)
	}

	if err := ch.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-served; err != nil {
		t.Errorf("Serve after Close: %v", err)
	}
}
