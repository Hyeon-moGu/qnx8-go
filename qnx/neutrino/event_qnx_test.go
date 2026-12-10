// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package neutrino_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino"
)

// The messages of TestEvent hold a kind byte, then the event at offset 8.
const (
	evUnregistered = 1 + iota // an event the client did not register
	evRegistered              // registered for the server
	evUpdateable              // registered, updateable: the server sets the value
	evFixed                   // registered, not updateable: the server sets the value
	evDone
)

const evCode = 9

func init() {
	if a := os.Getenv("NTO2_EVENT_CLIENT"); a != "" {
		os.Exit(eventClient(a))
	}
}

// eventClient is the client process of TestEvent. arg is "PID CHID" of
// the server's channel.
func eventClient(arg string) int {
	f := strings.Fields(arg)
	pid, _ := strconv.Atoi(f[0])
	chid, _ := strconv.Atoi(f[1])
	fail := func(format string, args ...any) int {
		fmt.Printf("event client: "+format+"\n", args...)
		return 1
	}
	ch, err := neutrino.NewChannel(0)
	if err != nil {
		return fail("%v", err)
	}
	self, err := neutrino.Connect(neutrino.LocalNode, 0, ch.ID())
	if err != nil {
		return fail("%v", err)
	}
	srv, err := neutrino.Connect(neutrino.LocalNode, pid, neutrino.ChannelID(chid))
	if err != nil {
		return fail("%v", err)
	}
	buf := make([]byte, 64)
	var m neutrino.Message
	// pulse waits up to 2 s for a pulse. It returns the pulse value, or -1.
	pulse := func() int64 {
		n, err := ch.ReceiveTimeout(buf, &m, 2*time.Second)
		if err != nil || n != 0 || m.Pulse.Code != evCode {
			return -1
		}
		return m.Pulse.Value
	}
	for kind := evUnregistered; kind < evDone; kind++ {
		ev := neutrino.PulseEvent(self, neutrino.SenderPriority, evCode, int64(kind))
		if kind == evUpdateable {
			ev.SetUpdateable()
		}
		if kind != evUnregistered {
			if err := ev.Register(srv); err != nil {
				return fail("Register: %v", err)
			}
			if !ev.Registered() {
				return fail("event not in registered form after Register")
			}
		}
		msg := make([]byte, 8)
		msg[0] = byte(kind)
		msg, _ = ev.AppendBinary(msg)
		if _, err := srv.Send(msg, nil); err != nil {
			return fail("Send: %v", err)
		}
		want := map[int]int64{evUnregistered: -1, evRegistered: evRegistered, evUpdateable: 33, evFixed: evFixed}[kind]
		if kind == evUnregistered {
			// Nothing arrives, and the server checks that it got EACCES.
			if _, err := ch.ReceiveTimeout(buf, &m, 300*time.Millisecond); !errors.Is(err, syscall.ETIMEDOUT) {
				return fail("unregistered event: %v %+v", err, m)
			}
			continue
		}
		if got := pulse(); got != want {
			return fail("kind %d: pulse value %d, want %d", kind, got, want)
		}
		if kind != evRegistered {
			if err := ev.Unregister(); err != nil {
				return fail("Unregister: %v", err)
			}
		}
	}
	if _, err := srv.Send([]byte{evDone}, nil); err != nil {
		return fail("Send: %v", err)
	}
	fmt.Println("event client: ok")
	return 0
}

// TestEvent subscribes a client process to this process and delivers its
// events after the replies, from another goroutine.
func TestEvent(t *testing.T) {
	ch, err := neutrino.NewChannel(neutrino.ServerFlags)
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), fmt.Sprintf("NTO2_EVENT_CLIENT=%d %d", os.Getpid(), ch.ID()))
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	type delivered struct {
		kind int
		err  error
	}
	results := make(chan delivered, 10)
	var keep neutrino.ReceiveID
	var keepEv neutrino.Event
	var wg sync.WaitGroup
	buf := make([]byte, 256)
	var m neutrino.Message
	for done := false; !done; {
		n, err := ch.ReceiveTimeout(buf, &m, 10*time.Second)
		if err != nil {
			t.Fatalf("Receive: %v\n%s", err, out.Bytes())
		}
		if m.IsPulse() {
			continue
		}
		kind := int(buf[0])
		if kind == evDone {
			m.Reply(0, nil)
			done = true
			continue
		}
		ev, err := neutrino.EventFromBytes(buf[8:n])
		if err != nil || !ev.IsPulse() || ev.Code() != evCode {
			t.Errorf("kind %d: EventFromBytes = %v; pulse %v code %d", kind, err, ev.IsPulse(), ev.Code())
		}
		if kind == evUpdateable || kind == evFixed {
			ev.SetValue(int64(kind) * 11)
		}
		rcvid := m.RcvID
		if kind == evRegistered {
			keep, keepEv = rcvid, ev
		}
		m.Reply(0, nil)
		wg.Go(func() {
			time.Sleep(10 * time.Millisecond)
			results <- delivered{kind, rcvid.DeliverEvent(&ev)}
		})
	}
	err = cmd.Wait()
	if err != nil || !strings.Contains(out.String(), "event client: ok") {
		t.Fatalf("client: %v\n%s", err, out.Bytes())
	}
	wg.Wait()
	close(results)
	for r := range results {
		want := error(nil)
		if r.kind == evUnregistered {
			want = syscall.EACCES
		}
		if !errors.Is(r.err, want) && (want != nil || r.err != nil) {
			t.Errorf("kind %d: DeliverEvent = %v, want %v", r.kind, r.err, want)
		}
	}
	// The client has ended. Its PulseDisconnect is queued but not received,
	// so the scoid has not been detached and given to anyone else.
	if err := keep.DeliverEvent(&keepEv); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("DeliverEvent after the client ended = %v, want ESRCH", err)
	}
	t.Logf("a client process registered its events for this server and sent them; DeliverEvent after the reply, from another goroutine: unregistered EACCES, registered delivered, updateable value replaced, fixed value kept; after the client ended: ESRCH")
}

var eventServer = flag.String("eventserver", "", "name of a server that speaks the subscribe and notify messages of qnx/tests/neutrino/client.c, for TestServerEvents")

// TestServerEvents finds by name a server of the protocol of
// qnx/tests/neutrino/client.c, subscribes to it and has it deliver three
// events. Such a server is examples/msgserver in Go or server.c in C.
func TestServerEvents(t *testing.T) {
	if *eventServer == "" {
		t.Skip("no -eventserver")
	}
	co, err := neutrino.Open(*eventServer)
	if err != nil {
		t.Fatal(err)
	}
	defer co.Close()
	ch, err := neutrino.NewChannel(0)
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Close()
	self, err := neutrino.Connect(neutrino.LocalNode, 0, ch.ID())
	if err != nil {
		t.Fatal(err)
	}
	defer self.Close()
	ev := neutrino.PulseEvent(self, neutrino.SenderPriority, 7, 0)
	ev.SetUpdateable() // the server chooses the value
	if err := ev.Register(co); err != nil {
		t.Fatal(err)
	}
	defer ev.Unregister()
	msg := []byte{0x04, 0x02, 0, 0, 0, 0, 0, 0} // 0x204 subscribe, little-endian
	msg, _ = ev.AppendBinary(msg)
	if _, err := co.Send(msg, nil); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	var m neutrino.Message
	for i := int64(1); i <= 3; i++ {
		n := make([]byte, 16)
		n[0], n[1] = 0x05, 0x02 // 0x205 notify
		binary.NativeEndian.PutUint64(n[8:], uint64(2000+i))
		if st, err := co.Send(n, nil); err != nil || st < 1 {
			t.Fatalf("notify: %d, %v", st, err)
		}
		k, err := ch.ReceiveTimeout(buf, &m, 2*time.Second)
		if err != nil || k != 0 || m.Pulse.Code != 7 || m.Pulse.Value != 2000+i {
			t.Fatalf("pulse %d: %v %+v", i, err, m.Pulse)
		}
	}
	t.Logf("subscribed to %s; it delivered three events with the values it chose (2001-2003)", *eventServer)
}

// TestVectoredFlood makes SendV and ReplyV round trips for two seconds on
// a channel without ChannelUnblock. Meanwhile another goroutine sends
// SIGURG to the process as fast as it can. SendV blocks signals as Send
// does, so no message may be lost, duplicated or corrupted.
func TestVectoredFlood(t *testing.T) {
	ch, co := newPair(t, 0)
	defer ch.Close()
	defer co.Close()
	var wg sync.WaitGroup
	wg.Go(func() {
		buf := make([]byte, 64)
		var m neutrino.Message
		for {
			n, err := ch.Receive(buf, &m)
			if err != nil {
				return
			}
			if m.IsPulse() {
				continue
			}
			m.ReplyV(n, [][]byte{buf[8:n], buf[:8]}) // the two halves swapped
		}
	})
	stop := make(chan struct{})
	var signals int
	wg.Go(func() {
		pid := syscall.Getpid()
		for {
			select {
			case <-stop:
				return
			default:
			}
			syscall.Kill(pid, syscall.SIGURG)
			signals++
		}
	})
	var hdr, body, r1, r2 [8]byte
	trips := 0
	for t0 := time.Now(); time.Since(t0) < 2*time.Second; trips++ {
		binary.NativeEndian.PutUint64(hdr[:], uint64(trips))
		binary.NativeEndian.PutUint64(body[:], ^uint64(trips))
		st, err := co.SendV([][]byte{hdr[:], body[:]}, [][]byte{r1[:], r2[:]})
		if err != nil || st != 16 || r1 != body || r2 != hdr {
			close(stop)
			t.Fatalf("round trip %d: %d, %v, %x %x", trips, st, err, r1, r2)
		}
	}
	close(stop)
	ch.Close()
	wg.Wait()
	t.Logf("%d SendV/ReplyV round trips in 2 s, %d SIGURG sent: none lost, duplicated or corrupted", trips, signals)
	if trips == 0 || signals == 0 {
		t.Fatal("no round trips or no signals")
	}
}

// TestVectored sends a message in three parts to a server whose receive
// buffer holds only the first part. The server reads the rest with ReadV.
// It answers with WriteV and ReplyV into a reply in two parts.
func TestVectored(t *testing.T) {
	ch, co := newPair(t, neutrino.ServerFlags)
	defer ch.Close()
	defer co.Close()
	hdr := []byte("HEAD")
	body1 := bytes.Repeat([]byte("a"), 1000)
	body2 := bytes.Repeat([]byte("b"), 3000)
	done := make(chan error, 1)
	go func() {
		buf := make([]byte, 64)
		var m neutrino.Message
		n, err := ch.Receive(buf, &m)
		if err != nil {
			done <- err
			return
		}
		if n != 64 || m.Info.SrcMsgLen != 4004 || !bytes.Equal(buf[:4], hdr) {
			done <- fmt.Errorf("received %d of %d bytes, %q", n, m.Info.SrcMsgLen, buf[:4])
			m.Error(syscall.EINVAL)
			return
		}
		// The payload, from offset 4, into two buffers.
		p1, p2 := make([]byte, 1000), make([]byte, 4000)
		k, err := m.ReadV([][]byte{p1, p2}, 4)
		if err != nil || k != 4000 || !bytes.Equal(p1, body1) || !bytes.Equal(p2[:3000], body2) {
			done <- fmt.Errorf("ReadV = %d, %v", k, err)
			m.Error(syscall.EINVAL)
			return
		}
		// WriteV puts "xyz" at offset 10 of the reply, then ReplyV
		// writes from offset 0.
		if k, err := m.WriteV([][]byte{[]byte("x"), nil, []byte("yz")}, 10); k != 3 || err != nil {
			done <- fmt.Errorf("WriteV = %d, %v", k, err)
		}
		if err := m.ReplyV(-1, nil); !errors.Is(err, syscall.EINVAL) {
			done <- fmt.Errorf("ReplyV(-1) = %v", err)
		}
		done <- m.ReplyV(42, [][]byte{[]byte("0123"), []byte("456789")})
	}()
	r1, r2 := make([]byte, 6), make([]byte, 10)
	st, err := co.SendV([][]byte{hdr, body1, nil, body2}, [][]byte{r1, r2})
	if err != nil || st != 42 {
		t.Fatalf("SendV = %d, %v", st, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := string(r1) + string(r2); got != "0123456789xyz\x00\x00\x00" {
		t.Errorf("reply %q", got)
	}
	// More parts than SendV passes without allocating.
	parts := make([][]byte, 20)
	for i := range parts {
		parts[i] = []byte{byte('A' + i)}
	}
	go func() {
		buf := make([]byte, 64)
		var m neutrino.Message
		n, err := ch.Receive(buf, &m)
		if err != nil {
			done <- err
			return
		}
		done <- m.ReplyV(n, [][]byte{buf[:n]})
	}()
	reply := make([]byte, 20)
	if st, err := co.SendV(parts, [][]byte{reply}); err != nil || st != 20 || string(reply) != "ABCDEFGHIJKLMNOPQRST" {
		t.Errorf("SendV of 20 parts = %d, %v, %q", st, err, reply)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
