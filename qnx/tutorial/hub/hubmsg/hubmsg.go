// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package hubmsg is the QNX message-passing interface of the sensor hub:
// the message format of step4-messages/hubmsg.h, mirrored in Go, and (on
// QNX) the server that answers it.
//
// The format is encoded field by field with an explicit byte order
// instead of by overlaying a Go struct on the bytes: Go does not promise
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
	PulseEvent   = 0           // HUB_PULSE_EVENT (_PULSE_CODE_MINAVAIL)
	EventsSensor = "events"    // HUB_EVENTS_SENSOR
	nameSize     = 16          // HUB_NAME_SIZE

	RequestSize = 32 // sizeof(hub_msg_t)
	ReplySize   = 24 // sizeof(hub_reply_t)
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
	name := b[8 : 8+nameSize]
	n := 0
	for n < len(name) && name[n] != 0 {
		n++
	}
	return Request{
		Type:  le.Uint16(b[0:]),
		Name:  string(name[:n]),
		Value: math.Float64frombits(le.Uint64(b[24:])),
	}, nil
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
