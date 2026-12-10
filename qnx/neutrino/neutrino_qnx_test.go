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
	"runtime"
	"runtime/pprof"
	"sort"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino"
	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/internal/nto"
)

var (
	floodTime = flag.Duration("flood", 30*time.Second, "duration of TestSignalFlood")
	floodMin  = flag.Int("floodmin", 300000, "round trips TestSignalFlood must reach in the 30 s; a floor against a stall, not a speed check (0: no minimum)")
	cServer   = flag.String("cserver", "", "name of a C server (qnx/tests/neutrino/server.c) for TestCServer")
)

// server runs a goroutine that answers every message on ch with
// handle(m, data) until ch is closed.
func server(t testing.TB, ch *neutrino.Channel, handle func(m *neutrino.Message, data []byte)) *sync.WaitGroup {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		buf := make([]byte, 256)
		var m neutrino.Message
		for {
			n, err := ch.Receive(buf, &m)
			if errors.Is(err, neutrino.ErrClosed) {
				return
			}
			if err != nil {
				t.Errorf("Receive: %v", err)
				return
			}
			if !m.IsPulse() {
				handle(&m, buf[:n])
			}
		}
	}()
	return &wg
}

func newPair(t testing.TB, flags neutrino.ChannelFlags) (*neutrino.Channel, *neutrino.Connection) {
	t.Helper()
	ch, err := neutrino.NewChannel(flags)
	if err != nil {
		t.Fatal(err)
	}
	co, err := neutrino.Connect(neutrino.LocalNode, 0, ch.ID())
	if err != nil {
		ch.Close()
		t.Fatal(err)
	}
	return ch, co
}

func TestRoundTrip(t *testing.T) {
	ch, co := newPair(t, neutrino.ServerFlags)
	if co.ID()&nto.NTO_SIDE_CHANNEL == 0 {
		t.Errorf("connection ID %#x is not a side channel", co.ID())
	}
	wg := server(t, ch, func(m *neutrino.Message, data []byte) {
		switch {
		case bytes.HasPrefix(data, []byte("upper ")):
			m.Reply(len(data), bytes.ToUpper(data))
		case bytes.HasPrefix(data, []byte("error")):
			m.Error(syscall.ENOTSUP)
		case bytes.HasPrefix(data, []byte("negative")):
			if err := m.Reply(-1, nil); !errors.Is(err, syscall.EINVAL) {
				t.Errorf("Reply(-1) = %v, want EINVAL", err)
			}
			m.Reply(1, nil)
		case bytes.HasPrefix(data, []byte("long")):
			// The message is longer than the 256-byte receive buffer.
			if m.Info.SrcMsgLen != 1000 || m.Info.MsgLen != 256 {
				t.Errorf("MsgLen %d SrcMsgLen %d, want 256 1000", m.Info.MsgLen, m.Info.SrcMsgLen)
			}
			rest := make([]byte, 2000)
			n, err := m.Read(rest, 256)
			if err != nil || n != 744 || rest[0] != byte(256%251) || rest[743] != byte(999%251) {
				t.Errorf("Read = %d, %v", n, err)
			}
			// Reply in two parts, with MsgWrite at offset 4, then MsgReply
			// at 0.
			if n, err := m.Write([]byte("tail"), 4); n != 4 || err != nil {
				t.Errorf("Write = %d, %v", n, err)
			}
			m.Reply(8, []byte("head"))
		case bytes.HasPrefix(data, []byte("info")):
			if m.Info.PID != os.Getpid() || m.Info.COID != co.ID() || m.Info.ChID != ch.ID() || m.Info.DstMsgLen != 16 {
				t.Errorf("Info = %+v", m.Info)
			}
			m.Reply(0, nil)
		}
	})
	defer wg.Wait()
	defer ch.Close()
	defer co.Close()

	reply := make([]byte, 16)
	st, err := co.Send([]byte("upper hello"), reply)
	if err != nil || st != 11 || string(reply[:11]) != "UPPER HELLO" {
		t.Errorf("Send = %d, %v, %q", st, err, reply)
	}
	short := make([]byte, 3)
	if st, err := co.Send([]byte("upper truncated"), short); err != nil || st != 15 || string(short) != "UPP" {
		t.Errorf("Send with a short reply buffer = %d, %v, %q", st, err, short)
	}
	if _, err := co.Send([]byte("error"), reply); !errors.Is(err, syscall.ENOTSUP) {
		t.Errorf("Send = %v, want ENOTSUP", err)
	}
	if st, err := co.Send([]byte("negative"), nil); err != nil || st != 1 {
		t.Errorf("Send = %d, %v", st, err)
	}
	long := make([]byte, 1000)
	copy(long, "long")
	for i := 4; i < len(long); i++ {
		long[i] = byte(i % 251)
	}
	clear(reply)
	if st, err := co.Send(long, reply[:8]); err != nil || st != 8 || string(reply[:8]) != "headtail" {
		t.Errorf("Send long = %d, %v, %q", st, err, reply[:8])
	}
	if _, err := co.Send([]byte("info"), reply); err != nil {
		t.Error(err)
	}
	if err := co.SendPulse(neutrino.SenderPriority, -1, 0); !errors.Is(err, syscall.EINVAL) {
		t.Errorf("SendPulse with a kernel code = %v, want EINVAL", err)
	}
}

func TestPulse(t *testing.T) {
	ch, co := newPair(t, 0)
	defer ch.Close()
	defer co.Close()
	const value = int64(0x123456789abc)
	if err := co.SendPulse(neutrino.SenderPriority, 7, value); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, neutrino.PulseSize)
	var m neutrino.Message
	m.Info.PID = 12345 // must be cleared for a pulse
	n, err := ch.Receive(buf, &m)
	if err != nil || n != 0 || !m.IsPulse() || m.Pulse.Code != 7 || m.Pulse.Value != value || m.Info != (neutrino.MsgInfo{}) {
		t.Fatalf("Receive = %d, %v, %+v", n, err, m)
	}
	if _, err := ch.Receive(buf[:neutrino.PulseSize-1], &m); err == nil {
		t.Errorf("Receive into %d bytes succeeded", neutrino.PulseSize-1)
	}

	// ReceivePulse leaves messages queued.
	done := make(chan error)
	go func() { _, err := co.Send([]byte("m"), nil); done <- err }()
	time.Sleep(20 * time.Millisecond)
	co.SendPulse(neutrino.SenderPriority, 9, -1)
	var p neutrino.Pulse
	if err := ch.ReceivePulse(&p); err != nil || p.Code != 9 || p.Value != -1 {
		t.Fatalf("ReceivePulse = %v, %+v", err, p)
	}
	if n, err := ch.Receive(buf, &m); err != nil || m.IsPulse() || n != 1 {
		t.Fatalf("Receive after ReceivePulse = %d, %v, %+v", n, err, m)
	}
	m.Reply(0, nil)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestTimeout(t *testing.T) {
	ch, co := newPair(t, 0)
	defer ch.Close()
	defer co.Close()
	buf := make([]byte, 64)
	var m neutrino.Message
	for _, d := range []time.Duration{0, 30 * time.Millisecond, 200 * time.Millisecond} {
		t0 := time.Now()
		_, err := ch.ReceiveTimeout(buf, &m, d)
		el := time.Since(t0)
		if !errors.Is(err, syscall.ETIMEDOUT) || !os.IsTimeout(err) || el < d || el > d+time.Second {
			t.Errorf("ReceiveTimeout(%v) = %v after %v", d, err, el)
		}
	}
	// A pending pulse is returned immediately even with a zero timeout.
	co.SendPulse(neutrino.SenderPriority, 1, 0)
	if _, err := ch.ReceiveTimeout(buf, &m, 0); err != nil || !m.IsPulse() {
		t.Errorf("ReceiveTimeout(0) with a pulse queued = %v", err)
	}
	// Nobody receives, so the message is not delivered.
	t0 := time.Now()
	_, err := co.SendTimeout([]byte("lost"), nil, 50*time.Millisecond)
	if el := time.Since(t0); !errors.Is(err, syscall.ETIMEDOUT) || el < 50*time.Millisecond || el > time.Second {
		t.Errorf("SendTimeout = %v after %v", err, el)
	}
	if _, err := ch.ReceiveTimeout(buf, &m, 0); !errors.Is(err, syscall.ETIMEDOUT) {
		t.Errorf("timed-out message was delivered: %v %+v", err, m)
	}
	// The server received it. With ChannelUnblock the timeout only
	// notifies the server, which replies when it wants to.
	ch2, co2 := newPair(t, neutrino.ServerFlags)
	defer ch2.Close()
	defer co2.Close()
	res := make(chan error)
	go func() {
		st, err := co2.SendTimeout([]byte("slow"), nil, 50*time.Millisecond)
		if err == nil && st != 5 {
			err = fmt.Errorf("status %d", st)
		}
		res <- err
	}()
	if _, err := ch2.Receive(buf, &m); err != nil {
		t.Fatal(err)
	}
	rcvid := m.RcvID
	if _, err := ch2.Receive(buf, &m); err != nil || m.Pulse.Code != neutrino.PulseUnblock || neutrino.ReceiveID(m.Pulse.Value) != rcvid {
		t.Fatalf("after the client's timeout: %v %+v, want PulseUnblock for %#x", err, m.Pulse, rcvid)
	}
	var info neutrino.MsgInfo
	if err := rcvid.Info(&info); err != nil || !info.UnblockRequested() {
		t.Errorf("Info = %v, UnblockRequested %v", err, info.UnblockRequested())
	}
	rcvid.Reply(5, nil)
	if err := <-res; err != nil {
		t.Errorf("SendTimeout on a ChannelUnblock channel = %v, want the reply", err)
	}
}

// TestBlockedReceivers blocks 1000 goroutines in Receive on one channel,
// checks that other goroutines keep running meanwhile, then sends 1000
// messages and checks that every receiver got one and was answered.
func TestBlockedReceivers(t *testing.T) {
	const N = 1000
	ch, co := newPair(t, 0)
	defer ch.Close()
	defer co.Close()
	// More Ps let the scheduler hand off several blocked Ps per sysmon
	// round, so the threads are created faster.
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(64))
	t0 := time.Now()
	threads0 := pprof.Lookup("threadcreate").Count()
	var inReceive, served atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < N; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, 64)
			var m neutrino.Message
			inReceive.Add(1)
			n, err := ch.Receive(buf, &m)
			if err != nil || m.IsPulse() {
				t.Errorf("Receive = %v %+v", err, m)
				return
			}
			served.Add(1)
			m.Reply(int(binary.NativeEndian.Uint32(buf[:n]))+1, nil)
		}()
	}
	// Wait until the receivers are blocked in the kernel. Each holds a
	// thread, so about N threads must have been created.
	deadline := time.Now().Add(60 * time.Second)
	for pprof.Lookup("threadcreate").Count()-threads0 < N-10 || inReceive.Load() < N {
		if time.Now().After(deadline) {
			t.Fatalf("only %d threads created, %d goroutines in Receive", pprof.Lookup("threadcreate").Count()-threads0, inReceive.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Other goroutines still run.
	var ticks atomic.Int64
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
				ticks.Add(1)
				runtime.Gosched()
			}
		}
	}()
	time.Sleep(100 * time.Millisecond)
	close(stop)
	if ticks.Load() == 0 || served.Load() != 0 {
		t.Fatalf("ticks %d served %d while %d receivers were blocked", ticks.Load(), served.Load(), N)
	}
	t.Logf("%d receivers blocked on %d new threads after %v; another goroutine ran %d times in 100ms", N, pprof.Lookup("threadcreate").Count()-threads0, time.Since(t0).Round(time.Millisecond), ticks.Load())

	var sum atomic.Int64
	var swg sync.WaitGroup
	for s := 0; s < 8; s++ {
		swg.Add(1)
		go func(s int) {
			defer swg.Done()
			var msg [4]byte
			for i := s; i < N; i += 8 {
				binary.NativeEndian.PutUint32(msg[:], uint32(i))
				st, err := co.Send(msg[:], nil)
				if err != nil {
					t.Errorf("Send: %v", err)
					return
				}
				sum.Add(int64(st))
			}
		}(s)
	}
	swg.Wait()
	wg.Wait()
	if served.Load() != N || sum.Load() != N*(N+1)/2 {
		t.Fatalf("served %d, sum %d", served.Load(), sum.Load())
	}
}

// whoami returns the kernel thread ID of the calling thread, as the
// receiver of a message sees it.
type whoami struct {
	ch *neutrino.Channel
	co *neutrino.Connection
	wg *sync.WaitGroup
}

func newWhoami(t *testing.T) *whoami {
	ch, co := newPair(t, 0)
	wg := server(t, ch, func(m *neutrino.Message, data []byte) {
		var b [8]byte
		binary.NativeEndian.PutUint64(b[:], uint64(m.Info.TID))
		m.Reply(0, b[:])
	})
	return &whoami{ch, co, wg}
}

func (w *whoami) tid(t *testing.T) int {
	var b [8]byte
	if _, err := w.co.Send(nil, b[:]); err != nil {
		t.Fatal(err)
	}
	return int(binary.NativeEndian.Uint64(b[:]))
}

func (w *whoami) close() { w.co.Close(); w.ch.Close(); w.wg.Wait() }

// TestReplyFromOtherThread receives on one locked thread and replies on
// another, while the first is still locked.
func TestReplyFromOtherThread(t *testing.T) {
	who := newWhoami(t)
	defer who.close()
	ch, co := newPair(t, 0)
	defer ch.Close()
	defer co.Close()
	type rx struct {
		rcvid neutrino.ReceiveID
		tid   int
	}
	got := make(chan rx)
	release := make(chan struct{})
	defer close(release)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		buf := make([]byte, 64)
		var m neutrino.Message
		if _, err := ch.Receive(buf, &m); err != nil {
			t.Error(err)
		}
		got <- rx{m.RcvID, who.tid(t)}
		<-release
	}()
	res := make(chan error)
	go func() {
		st, err := co.Send([]byte("x"), nil)
		if err == nil && st != 42 {
			err = fmt.Errorf("status %d", st)
		}
		res <- err
	}()
	r := <-got
	replied := make(chan int)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if err := r.rcvid.Reply(42, nil); err != nil {
			t.Error(err)
		}
		replied <- who.tid(t)
		<-release
	}()
	rtid := <-replied
	if err := <-res; err != nil {
		t.Fatal(err)
	}
	if r.tid == rtid {
		t.Fatalf("receiver and replier ran on the same thread %d", rtid)
	}
	t.Logf("received on thread %d, replied on thread %d", r.tid, rtid)
}

// TestConnectionOtherThread connects on one locked thread and sends on
// another, while the first is still locked.
func TestConnectionOtherThread(t *testing.T) {
	who := newWhoami(t)
	defer who.close()
	ch, err := neutrino.NewChannel(0)
	if err != nil {
		t.Fatal(err)
	}
	wg := server(t, ch, func(m *neutrino.Message, data []byte) { m.Reply(7, nil) })
	defer wg.Wait()
	defer ch.Close()
	type conn struct {
		co  *neutrino.Connection
		tid int
	}
	made := make(chan conn)
	release := make(chan struct{})
	defer close(release)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		co, err := neutrino.Connect(neutrino.LocalNode, 0, ch.ID())
		if err != nil {
			t.Error(err)
		}
		made <- conn{co, who.tid(t)}
		<-release
	}()
	c := <-made
	defer c.co.Close()
	sent := make(chan int)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if st, err := c.co.Send(nil, nil); err != nil || st != 7 {
			t.Errorf("Send = %d, %v", st, err)
		}
		sent <- who.tid(t)
		<-release
	}()
	stid := <-sent
	if stid == c.tid {
		t.Fatalf("connected and sent on the same thread %d", stid)
	}
	t.Logf("connected on thread %d, sent on thread %d", c.tid, stid)
}

// TestCloseWhileBlocked closes channels and connections that goroutines
// are blocked on, and checks that the goroutines return promptly and that
// repeating it does not keep creating threads.
func TestCloseWhileBlocked(t *testing.T) {
	g0 := runtime.NumGoroutine()
	var threads []int
	for round := 0; round < 5; round++ {
		// Receivers blocked on a channel that is destroyed.
		ch, co := newPair(t, 0)
		errs := make(chan error, 20)
		for i := 0; i < 10; i++ {
			go func() {
				buf := make([]byte, 64)
				var m neutrino.Message
				_, err := ch.Receive(buf, &m)
				errs <- err
			}()
		}
		// A sender SEND-blocked on ch2, where nobody receives. Another
		// sender REPLY-blocked on ch3, where the message is received but
		// never replied to.
		ch2, co2 := newPair(t, 0)
		ch3, co3 := newPair(t, 0)
		go func() { _, err := co2.Send([]byte("a"), nil); errs <- err }()
		go func() { _, err := co3.Send([]byte("b"), nil); errs <- err }()
		buf := make([]byte, 64)
		var m neutrino.Message
		if _, err := ch3.Receive(buf, &m); err != nil {
			t.Fatal(err)
		}
		// A sender blocked on a channel that the server destroys.
		ch4, co4 := newPair(t, 0)
		go func() { _, err := co4.Send([]byte("c"), nil); errs <- err }()
		time.Sleep(50 * time.Millisecond)

		t0 := time.Now()
		ch.Close()
		co2.Close()
		co3.Close()
		ch4.Close()
		// Twelve calls see their own Close and return ErrClosed. The
		// sender on ch4 sees the server's channel go away and gets ESRCH.
		var closed, gone int
		for i := 0; i < 13; i++ {
			select {
			case err := <-errs:
				switch {
				case errors.Is(err, neutrino.ErrClosed):
					closed++
				case errors.Is(err, syscall.ESRCH):
					gone++
				default:
					t.Errorf("blocked call returned %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("round %d: %d of 13 blocked calls returned", round, i)
			}
		}
		if closed != 12 || gone != 1 {
			t.Errorf("%d ErrClosed and %d ESRCH, want 12 and 1", closed, gone)
		}
		if d := time.Since(t0); d > time.Second {
			t.Errorf("blocked calls took %v to return", d)
		}
		if err := m.Reply(0, nil); !errors.Is(err, syscall.ESRCH) {
			t.Errorf("Reply to a client whose connection was closed = %v, want ESRCH", err)
		}
		if err := ch.Close(); !errors.Is(err, neutrino.ErrClosed) {
			t.Errorf("second Close = %v", err)
		}
		if _, err := co2.Send(nil, nil); !errors.Is(err, neutrino.ErrClosed) {
			t.Errorf("Send after Close = %v", err)
		}
		co.Close()
		ch2.Close()
		ch3.Close()
		co4.Close()
		threads = append(threads, pprof.Lookup("threadcreate").Count())
	}
	// Goroutines are gone, and after the first round the blocked calls
	// reuse the threads they had.
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > g0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > g0 {
		t.Errorf("%d goroutines before, %d after", g0, n)
	}
	if grow := threads[len(threads)-1] - threads[0]; grow > 4 {
		t.Errorf("thread count grew by %d over rounds 2-5: %v", grow, threads)
	}
	t.Logf("threads created after each round: %v", threads)
}

func TestAttach(t *testing.T) {
	name := fmt.Sprintf("qnx8go-test-%d", os.Getpid())
	ch, err := neutrino.Attach(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat("/dev/name/local/" + name); err != nil {
		t.Errorf("name not registered: %v", err)
	}
	if _, err := neutrino.Attach(name); err == nil {
		t.Errorf("second Attach of %s succeeded", name)
	}
	pulses := make(chan neutrino.Pulse, 10)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		buf := make([]byte, 64)
		var m neutrino.Message
		for {
			n, err := ch.Receive(buf, &m)
			if err != nil {
				return
			}
			if m.IsPulse() {
				pulses <- m.Pulse
				continue
			}
			m.Reply(n, bytes.ToUpper(buf[:n]))
		}
	}()
	co, err := neutrino.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	if co.ID()&nto.NTO_SIDE_CHANNEL == 0 {
		t.Errorf("name_open returned %#x, not a side channel", co.ID())
	}
	reply := make([]byte, 16)
	if st, err := co.Send([]byte("abc"), reply); err != nil || st != 3 || string(reply[:3]) != "ABC" {
		t.Errorf("Send = %d, %v, %q", st, err, reply)
	}
	// Messages in the resource-manager range are answered by Receive.
	var connect, read [2]byte
	binary.NativeEndian.PutUint16(connect[:], nto.IO_CONNECT)
	binary.NativeEndian.PutUint16(read[:], nto.IO_READ)
	if st, err := co.Send(connect[:], nil); err != nil || st != 0 {
		t.Errorf("_IO_CONNECT: %d, %v", st, err)
	}
	if _, err := co.Send(read[:], nil); !errors.Is(err, syscall.ENOSYS) {
		t.Errorf("_IO_READ: %v, want ENOSYS", err)
	}
	co.SendPulse(neutrino.SenderPriority, 3, 33)
	if p := <-pulses; p.Code != 3 || p.Value != 33 {
		t.Errorf("pulse %+v", p)
	}
	co.Close()
	select {
	case p := <-pulses:
		if p.Code != neutrino.PulseDisconnect {
			t.Errorf("pulse %+v, want PulseDisconnect", p)
		}
	case <-time.After(5 * time.Second):
		t.Errorf("no PulseDisconnect after name_close")
	}
	if err := ch.Close(); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if _, err := os.Stat("/dev/name/local/" + name); err == nil {
		t.Errorf("name still registered after Close")
	}
	// name_detach destroyed the channel.
	if e := nto.ChannelDestroy(int32(ch.ID())); e != syscall.ESRCH {
		t.Errorf("ChannelDestroy after name_detach = %v, want ESRCH", e)
	}
	if _, err := neutrino.Open(name); !errors.Is(err, syscall.ENOENT) {
		t.Errorf("Open after Close = %v, want ENOENT", err)
	}
}

// TestSignalFlood runs round trips while another goroutine sends SIGURG
// to the process as fast as it can and others spin. It checks that no
// message is lost, duplicated or corrupted. Half of the clients use a
// channel without ChannelUnblock, where an interrupted MsgSend would
// return EINTR after delivery. Then a control client makes the same calls
// under the same flood with signals not blocked. It shows what Send
// protects against.
func TestSignalFlood(t *testing.T) {
	if *floodTime <= 0 {
		t.Skip("-flood=0")
	}
	chA, err := neutrino.NewChannel(0)
	if err != nil {
		t.Fatal(err)
	}
	chB, err := neutrino.NewChannel(neutrino.ServerFlags)
	if err != nil {
		t.Fatal(err)
	}
	const clients = 4
	var lastSeq [clients + 1]atomic.Uint64 // last sequence number seen by the servers, per client
	var dup, gap, corrupt, ctlDelivered atomic.Int64
	serve := func(ch *neutrino.Channel) *sync.WaitGroup {
		return server(t, ch, func(m *neutrino.Message, data []byte) {
			if len(data) != 24 {
				corrupt.Add(1)
				m.Error(syscall.EINVAL)
				return
			}
			id := binary.NativeEndian.Uint64(data[0:])
			seq := binary.NativeEndian.Uint64(data[8:])
			if id > clients || binary.NativeEndian.Uint64(data[16:]) != ^seq {
				corrupt.Add(1)
				m.Error(syscall.EINVAL)
				return
			}
			prev := lastSeq[id].Swap(seq)
			switch {
			case id == clients:
				ctlDelivered.Add(1)
			case seq <= prev && prev != 0:
				dup.Add(1)
			case seq != prev+1:
				gap.Add(1)
			}
			var r [8]byte
			binary.NativeEndian.PutUint64(r[:], seq*3)
			m.Reply(int(seq&0xffff), r[:])
		})
	}
	// Two server goroutines per channel.
	wgA, wgB := serve(chA), serve(chB)
	wgA2, wgB2 := serve(chA), serve(chB)
	defer wgA2.Wait()
	defer wgB2.Wait()

	stop := make(chan struct{})
	var signals, spins atomic.Int64
	var bg sync.WaitGroup
	bg.Add(2)
	go func() {
		defer bg.Done()
		pid := syscall.Getpid()
		for {
			select {
			case <-stop:
				return
			default:
			}
			syscall.Kill(pid, syscall.SIGURG)
			signals.Add(1)
		}
	}()
	for i := 0; i < 1; i++ {
		go func() {
			defer bg.Done()
			x := 0
			for {
				select {
				case <-stop:
					spins.Add(int64(x))
					return
				default:
				}
				for j := 0; j < 1e5; j++ {
					x++
				}
			}
		}()
	}

	var trips atomic.Int64
	var cwg sync.WaitGroup
	deadline := time.Now().Add(*floodTime)
	for c := 0; c < clients; c++ {
		ch := chA
		if c%2 == 1 {
			ch = chB
		}
		co, err := neutrino.Connect(neutrino.LocalNode, 0, ch.ID())
		if err != nil {
			t.Fatal(err)
		}
		defer co.Close()
		cwg.Add(1)
		go func(id uint64) {
			defer cwg.Done()
			var msg [24]byte
			var reply [8]byte
			for seq := uint64(1); ; seq++ {
				if seq%1024 == 0 && time.Now().After(deadline) {
					return
				}
				binary.NativeEndian.PutUint64(msg[0:], id)
				binary.NativeEndian.PutUint64(msg[8:], seq)
				binary.NativeEndian.PutUint64(msg[16:], ^seq)
				st, err := co.Send(msg[:], reply[:])
				if err != nil {
					t.Errorf("client %d seq %d: %v", id, seq, err)
					return
				}
				if st != int(seq&0xffff) || binary.NativeEndian.Uint64(reply[:]) != seq*3 {
					corrupt.Add(1)
				}
				trips.Add(1)
			}
		}(uint64(c))
	}

	cwg.Wait()

	// The control runs after the clients and under the same flood. It
	// makes raw MsgSend calls on chA with signals not blocked, for a third
	// of the time.
	var ctlSent, ctlEINTR atomic.Int64
	ctl, err := neutrino.Connect(neutrino.LocalNode, 0, chA.ID())
	if err != nil {
		t.Fatal(err)
	}
	defer ctl.Close()
	ctlDeadline := time.Now().Add(*floodTime / 3)
	cwg.Add(1)
	go func() {
		defer cwg.Done()
		var msg [24]byte
		var reply [8]byte
		for seq := uint64(1); time.Now().Before(ctlDeadline); seq++ {
			binary.NativeEndian.PutUint64(msg[0:], clients)
			binary.NativeEndian.PutUint64(msg[8:], seq)
			binary.NativeEndian.PutUint64(msg[16:], ^seq)
			_, e := nto.MsgSend(int32(ctl.ID()), unsafe.Pointer(&msg[0]), len(msg), unsafe.Pointer(&reply[0]), len(reply), nil, 0, 0)
			ctlSent.Add(1)
			if e == syscall.EINTR {
				ctlEINTR.Add(1)
			}
		}
	}()
	cwg.Wait()
	close(stop)
	bg.Wait()
	chA.Close()
	chB.Close()
	wgA.Wait()
	wgB.Wait()

	t.Logf("%d round trips in %v by %d clients (2 on a channel without ChannelUnblock), %d SIGURG sent: %d duplicated, %d lost, %d corrupted",
		trips.Load(), *floodTime, clients, signals.Load(), dup.Load(), gap.Load(), corrupt.Load())
	// Every control send that did not return EINTR was delivered, so the
	// EINTRs beyond the undelivered sends came after delivery.
	t.Logf("control (MsgSend without blocking signals, same channel, %v): %d sends, %d returned EINTR, %d reached the server, so %d returned EINTR after the server had the message",
		*floodTime/3, ctlSent.Load(), ctlEINTR.Load(), ctlDelivered.Load(), ctlEINTR.Load()-(ctlSent.Load()-ctlDelivered.Load()))
	if dup.Load() != 0 || gap.Load() != 0 || corrupt.Load() != 0 {
		t.Fatal("messages duplicated, lost or corrupted")
	}
	if trips.Load() < int64(*floodMin) {
		t.Fatalf("only %d round trips, want at least %d", trips.Load(), *floodMin)
	}
	if signals.Load() == 0 {
		t.Fatal("no signals sent")
	}
}

func TestAllocs(t *testing.T) {
	ch, co := newPair(t, neutrino.ServerFlags)
	wg := server(t, ch, func(m *neutrino.Message, data []byte) { m.Reply(len(data), data) })
	defer wg.Wait()
	defer ch.Close()
	defer co.Close()
	msg := []byte("0123456789abcdef")
	reply := make([]byte, 16)
	co.Send(msg, reply)
	allocs := testing.AllocsPerRun(10000, func() {
		if _, err := co.Send(msg, reply); err != nil {
			t.Fatal(err)
		}
	})
	t.Logf("allocations per Send/Receive/Reply round trip: %v", allocs)
	if allocs != 0 {
		t.Errorf("%v allocations per round trip, want 0", allocs)
	}
}

// TestLatency reports the median and 99th percentile of 10,000 round
// trips between two goroutines.
func TestLatency(t *testing.T) {
	ch, co := newPair(t, neutrino.ServerFlags)
	wg := server(t, ch, func(m *neutrino.Message, data []byte) { m.Reply(0, data) })
	defer wg.Wait()
	defer ch.Close()
	defer co.Close()
	msg := make([]byte, 16)
	reply := make([]byte, 16)
	for i := 0; i < 1000; i++ {
		co.Send(msg, reply)
	}
	const N = 10000
	d := make([]time.Duration, N)
	for i := range d {
		t0 := time.Now()
		co.Send(msg, reply)
		d[i] = time.Since(t0)
	}
	sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
	t.Logf("round trip between goroutines, 16-byte message and reply, %d samples: median %.2f us, p99 %.2f us",
		N, float64(d[N/2])/1e3, float64(d[N*99/100])/1e3)
}

// TestCServer talks through name_open to the C server
// qnx/tests/neutrino/server.c, which scripts/neutrino-check.sh starts.
func TestCServer(t *testing.T) {
	if *cServer == "" {
		t.Skip("no -cserver")
	}
	co, err := neutrino.Open(*cServer)
	if err != nil {
		t.Fatal(err)
	}
	defer co.Close()
	reply := make([]byte, 64)
	for _, s := range []string{"hello from go", "x", string(bytes.Repeat([]byte("ab"), 30))} {
		msg := append([]byte{0x01, 0x02}, s...) // type 0x201, little-endian
		st, err := co.Send(msg, reply)
		if err != nil || st != len(s) || string(reply[:st]) != string(bytes.ToUpper([]byte(s))) {
			t.Errorf("Send(%q) = %d, %v, %q", s, st, err, reply[:max(st, 0)])
		}
	}
	if _, err := co.Send([]byte{0x09, 0x02}, reply); !errors.Is(err, syscall.ENOSYS) {
		t.Errorf("unknown request: %v, want ENOSYS", err)
	}
	if err := co.SendPulse(neutrino.SenderPriority, 5, 55); err != nil {
		t.Error(err)
	}
	var b [8]byte
	st, err := co.Send([]byte{0x02, 0x02}, b[:]) // stats
	if err != nil || binary.NativeEndian.Uint64(b[:]) < 1 {
		t.Errorf("stats = %d, %v, %v", st, err, b)
	}
	msg := make([]byte, 16)
	msg[0], msg[1] = 0x01, 0x02
	d := make([]time.Duration, 10000)
	for i := range d {
		t0 := time.Now()
		if _, err := co.Send(msg, reply); err != nil {
			t.Fatal(err)
		}
		d[i] = time.Since(t0)
	}
	sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
	t.Logf("Go client to C server round trip, %d samples: median %.2f us", len(d), float64(d[len(d)/2])/1e3)
}

func BenchmarkRoundTrip(b *testing.B) {
	ch, co := newPair(b, neutrino.ServerFlags)
	wg := server(b, ch, func(m *neutrino.Message, data []byte) { m.Reply(0, data) })
	defer wg.Wait()
	defer ch.Close()
	defer co.Close()
	msg := make([]byte, 16)
	reply := make([]byte, 16)
	b.ReportAllocs()
	for b.Loop() {
		co.Send(msg, reply)
	}
}
