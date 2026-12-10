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

// TestServe runs Serve on a channel that the test creates, with no name
// attached. It talks to Serve as a client would, with messages through
// Send and with pulses.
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
	// Pulses are not answered, so wait until all three have been handled.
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

// TestEventSize checks the size of struct sigevent that hubmsg.h fixes
// against the one package neutrino has from the SDP headers.
func TestEventSize(t *testing.T) {
	if EventSize != neutrino.EventSize {
		t.Errorf("EventSize %d, neutrino.EventSize %d", EventSize, neutrino.EventSize)
	}
}

// TestWatch watches a sensor from this process with an event registered
// for any server. It changes the sensor three times:
//
//   - through the store, as HTTP or /dev/hub would
//   - with a message
//   - through the store again, after the client connection of the watch
//     was closed
func TestWatch(t *testing.T) {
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
	pulses, err := neutrino.NewChannel(0)
	if err != nil {
		t.Fatal(err)
	}
	defer pulses.Close()
	self, err := neutrino.Connect(neutrino.LocalNode, 0, pulses.ID())
	if err != nil {
		t.Fatal(err)
	}
	defer self.Close()
	ev := neutrino.PulseEvent(self, neutrino.SenderPriority, PulseChanged, 0)
	ev.SetUpdateable()
	if err := ev.RegisterAnyServer(); err != nil {
		t.Fatal(err)
	}
	defer ev.Unregister()
	w := Watch{Name: "setpoint"}
	b, _ := ev.AppendBinary(nil)
	copy(w.Event[:], b)
	msg, err := w.Encode(make([]byte, WatchSize))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Send(msg, make([]byte, ReplySize)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	var m neutrino.Message
	next := func() int64 {
		t.Helper()
		if _, err := pulses.ReceiveTimeout(buf, &m, 2*time.Second); err != nil || m.Pulse.Code != PulseChanged {
			t.Fatalf("no pulse: %v %+v", err, m.Pulse)
		}
		return m.Pulse.Value
	}
	st.Set("setpoint", 20)
	if v := next(); v != 1 {
		t.Errorf("first change: pulse value %d, want update 1", v)
	}
	req := Request{Type: TypeSet, Name: "setpoint", Value: 21}
	rb, _ := req.Encode(make([]byte, RequestSize))
	if _, err := conn.Send(rb, make([]byte, ReplySize)); err != nil {
		t.Fatal(err)
	}
	if v := next(); v != 2 {
		t.Errorf("second change, by a message: pulse value %d, want update 2", v)
	}
	st.Set("other", 1) // another sensor, so no pulse
	conn.Close()       // the watch goes with the client's last connection
	time.Sleep(100 * time.Millisecond)
	st.Set("setpoint", 22)
	if _, err := pulses.ReceiveTimeout(buf, &m, 200*time.Millisecond); !errors.Is(err, syscall.ETIMEDOUT) {
		t.Errorf("a pulse after the watcher's connection was closed: %v %+v", err, m.Pulse)
	}
	ch.Close()
	if err := <-served; err != nil {
		t.Errorf("Serve after Close: %v", err)
	}
}
