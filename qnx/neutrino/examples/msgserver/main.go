// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

// Msgserver is a QNX message-passing server written in Go. It attaches a
// name, by default go-msg-demo, which appears as
// /dev/name/local/go-msg-demo. It answers a small request and reply
// protocol, which qnx/tests/neutrino/client.c speaks from C:
//
//	request = uint16 type (native byte order), then the payload
//	0x201 upper  reply status len(payload), reply data the payload upper-cased
//	0x202 stats  reply status 0, reply data two uint64: messages served and
//	             pulses received (application pulses, codes 0-127)
//	0x203 quit   reply status 0, then detach the name and exit 0
//	0x204 subscribe  at offset 8 a struct sigevent that the client
//	             registered for this server, reply status 0. The server keeps
//	             the event and the message's rcvid until the client
//	             disconnects.
//	0x205 notify at offset 8 an int64 value. The server delivers every kept
//	             event with that value (neutrino.ReceiveID.DeliverEvent), reply
//	             status the number of events delivered
//	other        MsgError(ENOSYS)
//
// The types are above _IO_MAX (0x1ff), because name_attach channels also
// receive resource-manager messages, which package neutrino answers
// itself. The channel of name_attach does not have
// neutrino.ChannelFixedPriority. The thread that receives a message takes
// the priority of the client that sent it (see neutrino.Attach).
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
	"slices"
	"syscall"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino"
)

const (
	msgUpper     = 0x201
	msgStats     = 0x202
	msgQuit      = 0x203
	msgSubscribe = 0x204
	msgNotify    = 0x205
)

// A subscription is an event a client sent with msgSubscribe and the
// rcvid of that message, which stays usable for DeliverEvent after the
// reply while the client is connected.
type subscription struct {
	rcvid neutrino.ReceiveID
	scoid neutrino.ServerConnectionID
	ev    neutrino.Event
}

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
	var subs []subscription
	buf := make([]byte, 4096)
	reply := make([]byte, 4096)
	var m neutrino.Message
	for {
		n, err := ch.Receive(buf, &m)
		if err != nil {
			log.Fatal(err)
		}
		if m.IsPulse() {
			if m.Pulse.Code == neutrino.PulseDisconnect {
				// Forget the client's rcvids. Once its scoid is given to
				// another client, they would reach that one. Receive has
				// detached the scoid already. This loop is the only
				// goroutine that receives and delivers, so nothing can
				// use them before they are dropped here.
				subs = slices.DeleteFunc(subs, func(s subscription) bool { return s.scoid == m.Pulse.SCOID })
			}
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
				// The payload did not fit in buf, so read the rest.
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
		case msgSubscribe:
			ev, err := neutrino.EventFromBytes(buf[min(8, n):n])
			if err != nil {
				m.Error(syscall.EINVAL)
				continue
			}
			subs = append(subs, subscription{m.RcvID, m.Info.SCOID, ev})
			m.Reply(0, nil)
		case msgNotify:
			if n < 16 {
				m.Error(syscall.EINVAL)
				continue
			}
			v := int64(binary.NativeEndian.Uint64(buf[8:]))
			delivered := 0
			subs = slices.DeleteFunc(subs, func(s subscription) bool {
				s.ev.SetValue(v) // arrives if the client made the event updateable
				if err := s.rcvid.DeliverEvent(&s.ev); err != nil {
					if *verbose {
						log.Printf("deliver to pid of scoid %#x: %v; dropped", s.scoid, err)
					}
					return true
				}
				delivered++
				return false
			})
			m.Reply(delivered, nil)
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
