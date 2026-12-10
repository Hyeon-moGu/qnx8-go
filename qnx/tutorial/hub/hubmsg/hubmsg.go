// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package hubmsg is the QNX message-passing interface of the sensor hub.
// It mirrors in Go the message format of step4-messages/hubmsg.h. On QNX
// it also holds the server that answers these messages.
//
// The format is encoded field by field with an explicit byte order
// instead of by overlaying a Go struct on the bytes. Go does not promise
// a struct layout, and the explicit form is the same on every
// architecture. This file is plain Go and is tested on any system.
package hubmsg

import (
	"encoding/binary"
	"errors"
	"math"
	"time"

	"github.com/Hyeon-moGu/qnx8-go/qnx/tutorial/hub"
)

// The constants of hubmsg.h.
const (
	Name         = "sensorhub" // HUB_NAME: /dev/name/local/sensorhub
	TypeSet      = 0x4801      // HUB_MSG_SET
	TypeGet      = 0x4802      // HUB_MSG_GET
	TypeWatch    = 0x4803      // HUB_MSG_WATCH
	PulseEvent   = 0           // HUB_PULSE_EVENT (_PULSE_CODE_MINAVAIL)
	PulseChanged = 1           // HUB_PULSE_CHANGED (_PULSE_CODE_MINAVAIL + 1)
	EventsSensor = "events"    // HUB_EVENTS_SENSOR
	nameSize     = 16          // HUB_NAME_SIZE

	RequestSize = 32 // sizeof(hub_msg_t)
	ReplySize   = 24 // sizeof(hub_reply_t)
	WatchSize   = 56 // sizeof(hub_watch_t)
	EventSize   = 32 // sizeof(struct sigevent), checked against package neutrino by server_qnx_test.go
)

// The fields are little-endian (hubmsg.h).
var le = binary.LittleEndian

// A Request is a hub_msg_t.
type Request struct {
	Type  uint16
	Name  string
	Value float64
}

// ErrFormat is returned for bytes that are not a valid message.
var ErrFormat = errors.New("hubmsg: malformed message")

// Encode writes r into b, which must be at least RequestSize bytes, and
// returns b[:RequestSize]. The name must be valid (hub.ValidName).
func (r *Request) Encode(b []byte) ([]byte, error) {
	if len(b) < RequestSize || !hub.ValidName(r.Name) {
		return nil, ErrFormat
	}
	b = b[:RequestSize]
	clear(b)
	le.PutUint16(b[0:], r.Type)                     // type
	copy(b[8:8+nameSize], r.Name)                   // name, NUL-padded
	le.PutUint64(b[24:], math.Float64bits(r.Value)) // value
	return b, nil
}

// DecodeRequest reads a hub_msg_t from b.
func DecodeRequest(b []byte) (Request, error) {
	if len(b) < RequestSize || le.Uint16(b[2:]) != 0 || le.Uint32(b[4:]) != 0 {
		return Request{}, ErrFormat
	}
	return Request{
		Type:  le.Uint16(b[0:]),
		Name:  cname(b[8 : 8+nameSize]),
		Value: math.Float64frombits(le.Uint64(b[24:])),
	}, nil
}

// Type returns the type of the message in b, or 0 if b is too short. The
// type is the uint16 at offset 0 of every message of hubmsg.h.
func Type(b []byte) uint16 {
	if len(b) < 2 {
		return 0
	}
	return le.Uint16(b)
}

// A Watch is a hub_watch_t, a request to be notified of every change of
// the sensor Name. Event holds the bytes of the struct sigevent that the
// client registered for the hub. This file does not look inside it. On
// QNX, package neutrino reads it with EventFromBytes.
type Watch struct {
	Name  string
	Event [EventSize]byte
}

// Encode writes w into b, which must be at least WatchSize bytes, and
// returns b[:WatchSize]. The name must be valid (hub.ValidName).
func (w *Watch) Encode(b []byte) ([]byte, error) {
	if len(b) < WatchSize || !hub.ValidName(w.Name) {
		return nil, ErrFormat
	}
	b = b[:WatchSize]
	clear(b)
	le.PutUint16(b[0:], TypeWatch) // type
	copy(b[8:8+nameSize], w.Name)  // name, NUL-padded
	copy(b[24:], w.Event[:])       // event
	return b, nil
}

// DecodeWatch reads a hub_watch_t from b.
func DecodeWatch(b []byte) (Watch, error) {
	if len(b) < WatchSize || le.Uint16(b[0:]) != TypeWatch || le.Uint16(b[2:]) != 0 || le.Uint32(b[4:]) != 0 {
		return Watch{}, ErrFormat
	}
	var w Watch
	w.Name = cname(b[8 : 8+nameSize])
	copy(w.Event[:], b[24:24+EventSize])
	return w, nil
}

// cname returns the NUL-padded name in b.
func cname(b []byte) string {
	n := 0
	for n < len(b) && b[n] != 0 {
		n++
	}
	return string(b[:n])
}

// A Reply is a hub_reply_t.
type Reply struct {
	Value   float64
	Updates uint64
	Time    time.Time
}

// ReplyOf returns the reply that describes r.
func ReplyOf(r hub.Reading) Reply {
	return Reply{Value: r.Value, Updates: r.Updates, Time: r.Time}
}

// Encode writes r into b, which must be at least ReplySize bytes, and
// returns b[:ReplySize].
func (r *Reply) Encode(b []byte) ([]byte, error) {
	if len(b) < ReplySize {
		return nil, ErrFormat
	}
	b = b[:ReplySize]
	le.PutUint64(b[0:], math.Float64bits(r.Value))
	le.PutUint64(b[8:], r.Updates)
	le.PutUint64(b[16:], uint64(r.Time.UnixNano()))
	return b, nil
}

// DecodeReply reads a hub_reply_t from b.
func DecodeReply(b []byte) (Reply, error) {
	if len(b) < ReplySize {
		return Reply{}, ErrFormat
	}
	return Reply{
		Value:   math.Float64frombits(le.Uint64(b[0:])),
		Updates: le.Uint64(b[8:]),
		Time:    time.Unix(0, int64(le.Uint64(b[16:]))),
	}, nil
}
