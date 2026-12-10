// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package hubmsg

import (
	"bytes"
	"testing"
	"time"
)

// TestRequestBytes checks the encoding against the layout of hubmsg.h,
// byte by byte.
func TestRequestBytes(t *testing.T) {
	r := Request{Type: TypeSet, Name: "setpoint", Value: 21.5}
	b, err := r.Encode(make([]byte, 64))
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{
		0x01, 0x48, 0, 0, 0, 0, 0, 0, // type 0x4801 little-endian, zero[3]
		's', 'e', 't', 'p', 'o', 'i', 'n', 't', 0, 0, 0, 0, 0, 0, 0, 0, // name[16]
		0, 0, 0, 0, 0, 0x80, 0x35, 0x40, // 21.5 as an IEEE 754 double, little-endian
	}
	if !bytes.Equal(b, want) {
		t.Errorf("Encode:\n got % x\nwant % x", b, want)
	}
	got, err := DecodeRequest(b)
	if err != nil || got != r {
		t.Errorf("DecodeRequest = %+v, %v, want %+v", got, err, r)
	}
}

func TestRequestErrors(t *testing.T) {
	if _, err := (&Request{Type: TypeGet, Name: "temp"}).Encode(make([]byte, RequestSize-1)); err != ErrFormat {
		t.Errorf("Encode into a short buffer: %v", err)
	}
	if _, err := (&Request{Type: TypeGet, Name: "sixteen-chars-xx"}).Encode(make([]byte, RequestSize)); err != ErrFormat {
		t.Errorf("Encode of a name that does not fit: %v", err)
	}
	if _, err := DecodeRequest(make([]byte, RequestSize-1)); err != ErrFormat {
		t.Errorf("DecodeRequest of a short message: %v", err)
	}
	b, err := (&Request{Type: TypeGet, Name: "temp"}).Encode(make([]byte, RequestSize))
	if err != nil {
		t.Fatal(err)
	}
	b[3] = 1
	if _, err := DecodeRequest(b); err != ErrFormat {
		t.Errorf("DecodeRequest with a non-zero reserved field: %v", err)
	}
	// A name that fills all 16 bytes has no NUL. It decodes, and the
	// store then rejects it as too long.
	b[3] = 0
	copy(b[8:24], "abcdefghijklmnop")
	if r, err := DecodeRequest(b); err != nil || r.Name != "abcdefghijklmnop" {
		t.Errorf("DecodeRequest of a full name: %+v, %v", r, err)
	}
}

// TestWatchBytes checks the encoding of hub_watch_t against hubmsg.h.
func TestWatchBytes(t *testing.T) {
	w := Watch{Name: "setpoint"}
	for i := range w.Event {
		w.Event[i] = byte(0xa0 + i)
	}
	b, err := w.Encode(make([]byte, 64))
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != WatchSize || Type(b) != TypeWatch || !bytes.Equal(b[:2], []byte{0x03, 0x48}) ||
		string(b[8:16]) != "setpoint" || b[16] != 0 || b[24] != 0xa0 || b[55] != 0xa0+31 {
		t.Errorf("Encode: % x", b)
	}
	got, err := DecodeWatch(b)
	if err != nil || got != w {
		t.Errorf("DecodeWatch = %+v, %v", got, err)
	}
	b[2] = 1
	if _, err := DecodeWatch(b); err != ErrFormat {
		t.Errorf("DecodeWatch with a non-zero reserved field: %v", err)
	}
	if _, err := DecodeWatch(b[:WatchSize-1]); err != ErrFormat {
		t.Errorf("DecodeWatch of a short message: %v", err)
	}
	if Type([]byte{1}) != 0 {
		t.Errorf("Type of one byte")
	}
}

func TestReply(t *testing.T) {
	r := Reply{Value: -3.25, Updates: 7, Time: time.Unix(1764583200, 123456789)}
	b, err := r.Encode(make([]byte, ReplySize))
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{
		0, 0, 0, 0, 0, 0, 0x0a, 0xc0, // -3.25
		7, 0, 0, 0, 0, 0, 0, 0, // updates
		0x15, 0x0d, 0xfb, 0x43, 0x12, 0x0f, 0x7d, 0x18, // 1764583200123456789 ns = 0x187d0f1243fb0d15
	}
	if !bytes.Equal(b, want) {
		t.Errorf("Encode:\n got % x\nwant % x", b, want)
	}
	got, err := DecodeReply(b)
	if err != nil || got.Value != r.Value || got.Updates != r.Updates || !got.Time.Equal(r.Time) {
		t.Errorf("DecodeReply = %+v, %v, want %+v", got, err, r)
	}
	if _, err := DecodeReply(b[:ReplySize-1]); err != ErrFormat {
		t.Errorf("DecodeReply of a short reply: %v", err)
	}
}
