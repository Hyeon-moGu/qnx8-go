// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package hubmsg

import (
	"context"
	"errors"
	"log"
	"sync"
	"syscall"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino"
	"github.com/Hyeon-moGu/qnx8-go/qnx/tutorial/hub"
)

// ServeName attaches name with name_attach, so that it appears as
// /dev/name/local/NAME. It serves the hub's messages on it until ctx is
// cancelled. Then it detaches the name and returns.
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
// from s, until ch is closed. Then it returns nil. It is the receive loop
// of a C server (MsgReceive, then MsgReply or MsgError) written in Go.
//
// The goroutine that calls Serve blocks in MsgReceive while it waits, and
// holds an OS thread meanwhile. The Go scheduler runs the rest of the
// program on other threads. Several goroutines may call Serve on the same
// channel, like the threads of a C server's pool. One is plenty for an
// in-memory store.
//
// A client that sent HUB_MSG_WATCH is notified of every change of its
// sensor. The store calls back on every change, from the goroutine that
// made the change. That goroutine may serve an HTTP request, a write to
// /dev/hub or a message. The callback delivers the client's event with
// the rcvid of the watch message, which stays usable after the reply.
// When the client goes, its watches are dropped before its server
// connection is detached. Once the connection is detached, the scoid can
// be given to another client, and the old rcvids would then reach that
// client.
func Serve(ch *neutrino.Channel, s hub.Sensors) error {
	w := &watches{by: make(map[neutrino.ServerConnectionID][]watch)}
	stop := s.Watch(w.changed)
	defer stop()
	ch.SetManualDetach(true) // this loop detaches, after dropping the watches
	buf := make([]byte, 128) // larger than any request, and than a pulse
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
			switch m.Pulse.Code {
			case neutrino.PulseDisconnect:
				// A client process has no connection left to the hub.
				w.drop(m.Pulse.SCOID)
				m.Pulse.SCOID.Detach()
			case PulseEvent:
				// A pulse has no reply, so an error has nobody to go to.
				// Add fails only for values that are not finite.
				_, _ = s.Add(EventsSensor, float64(m.Pulse.Value))
			}
			continue
		}
		if Type(buf[:n]) == TypeWatch {
			w.watch(&m, buf[:n], s, out)
			continue
		}
		answer(&m, buf[:n], s, out)
	}
}

// answer replies to one message. The errors of Reply and Error are
// ignored. They fail only if the client was killed while it waited, and
// then there is nobody to tell.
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
	reply(m, r, out)
}

func reply(m *neutrino.Message, r hub.Reading, out []byte) {
	rep := ReplyOf(r)
	b, err := rep.Encode(out)
	if err != nil { // cannot happen, because out is ReplySize bytes
		_ = m.Error(syscall.EIO)
		return
	}
	_ = m.Reply(0, b)
}

// A watch is one HUB_MSG_WATCH. It holds the sensor, the rcvid of the
// message and the client's event.
type watch struct {
	name  string
	rcvid neutrino.ReceiveID
	ev    neutrino.Event
}

// watches holds the watches of all clients, by server connection. mu
// protects by. Events are delivered with mu held, so that drop cannot
// return while a delivery with a client's rcvid is under way.
type watches struct {
	mu sync.Mutex
	by map[neutrino.ServerConnectionID][]watch
}

// watch answers HUB_MSG_WATCH. It keeps the watch and replies with the
// sensor's reading, which is all zero if there is none yet.
func (w *watches) watch(m *neutrino.Message, msg []byte, s hub.Sensors, out []byte) {
	req, err := DecodeWatch(msg)
	if err != nil || !hub.ValidName(req.Name) {
		_ = m.Error(syscall.EINVAL)
		return
	}
	ev, err := neutrino.EventFromBytes(req.Event[:])
	if err != nil || !ev.IsPulse() {
		_ = m.Error(syscall.EINVAL)
		return
	}
	w.mu.Lock()
	w.by[m.Info.SCOID] = append(w.by[m.Info.SCOID], watch{req.Name, m.RcvID, ev})
	w.mu.Unlock()
	r, _ := s.Get(req.Name)
	reply(m, r, out)
}

// changed is the store's callback. It delivers the event of every watch
// of the sensor, with the update count as the value. The value arrives if
// the client made the event updateable. A watch is dropped when its
// delivery fails. Delivery fails with EACCES if the client did not
// register the event for the hub, and with ESRCH if the client has gone.
func (w *watches) changed(r hub.Reading) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for scoid, l := range w.by {
		kept := l[:0]
		for _, x := range l {
			if x.name == r.Name {
				x.ev.SetValue(int64(r.Updates))
				if err := x.rcvid.DeliverEvent(&x.ev); err != nil {
					log.Printf("messages: watch of %s dropped: %v", x.name, err)
					continue
				}
			}
			kept = append(kept, x)
		}
		if len(kept) == 0 {
			delete(w.by, scoid)
		} else {
			w.by[scoid] = kept
		}
	}
}

// drop forgets the watches of a client that has gone.
func (w *watches) drop(scoid neutrino.ServerConnectionID) {
	w.mu.Lock()
	delete(w.by, scoid)
	w.mu.Unlock()
}
