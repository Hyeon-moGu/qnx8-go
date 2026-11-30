// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

// Msgserver is a QNX message-passing server written in Go. It attaches a
// name (default go-msg-demo, so /dev/name/local/go-msg-demo) and answers
// a small request/reply protocol, which qnx/tests/neutrino/client.c
// speaks from C:
//
//	request = uint16 type (native byte order), then the payload
//	0x201 upper  reply status len(payload), reply data the payload upper-cased
//	0x202 stats  reply status 0, reply data two uint64: messages served and
//	             pulses received (application pulses, codes 0-127)
//	0x203 quit   reply status 0, then detach the name and exit 0
//	other        MsgError(ENOSYS)
//
// The types are above _IO_MAX (0x1ff): name_attach channels also receive
// resource-manager messages, which package neutrino answers itself.
//
// Usage:
//
//	msgserver [-name NAME] [-v]
package main

import (
	"bytes"
	"encoding/binary"
	"flag"
	"fmt"
	"log"
	"os"
	"syscall"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino"
)

const (
	msgUpper = 0x201
	msgStats = 0x202
	msgQuit  = 0x203
)

func main() {
	name := flag.String("name", "go-msg-demo", "name to attach")
	verbose := flag.Bool("v", false, "log every message and pulse")
	flag.Parse()
	log.SetFlags(0)
	log.SetPrefix("msgserver: ")

	ch, err := neutrino.Attach(*name)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("attached %s (chid %d, pid %d)", *name, ch.ID(), os.Getpid())

	var served, pulses uint64
	buf := make([]byte, 4096)
	reply := make([]byte, 4096)
	var m neutrino.Message
	for {
		n, err := ch.Receive(buf, &m)
		if err != nil {
			log.Fatal(err)
		}
		if m.IsPulse() {
			if m.Pulse.Code.IsKernel() {
				if *verbose {
					log.Printf("kernel pulse %d", m.Pulse.Code)
				}
				continue
			}
			pulses++
			if *verbose {
				log.Printf("pulse code %d value %d", m.Pulse.Code, m.Pulse.Value)
			}
			continue
		}
		served++
		if n < 2 {
			m.Error(syscall.EINVAL)
			continue
		}
		typ := binary.NativeEndian.Uint16(buf)
		payload := buf[2:n]
		if *verbose {
			log.Printf("message %#x, %d bytes, from pid %d", typ, n, m.Info.PID)
		}
		switch typ {
		case msgUpper:
			if m.Info.SrcMsgLen > n {
				// The payload did not fit in buf: read the rest.
				full := make([]byte, m.Info.SrcMsgLen-2)
				k, err := m.Read(full, 2)
				if err != nil {
					m.Error(syscall.EFAULT)
					continue
				}
				payload = full[:k]
			}
			out := reply
			if len(payload) > len(out) {
				out = make([]byte, len(payload))
			}
			k := copy(out, bytes.ToUpper(payload))
			m.Reply(len(payload), out[:k])
		case msgStats:
			var b [16]byte
			binary.NativeEndian.PutUint64(b[0:], served)
			binary.NativeEndian.PutUint64(b[8:], pulses)
			m.Reply(0, b[:])
		case msgQuit:
			m.Reply(0, nil)
			if err := ch.Close(); err != nil {
				log.Fatal(err)
			}
			fmt.Fprintf(os.Stderr, "msgserver: served %d messages and %d pulses; detached %s, exiting\n", served, pulses, *name)
			return
		default:
			m.Error(syscall.ENOSYS)
		}
	}
}
