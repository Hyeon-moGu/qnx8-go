// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package neutrino_test

import (
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino"
	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/internal/nto"
)

var prioClient = flag.String("prioclient", "", "path of qnx/tests/serverprio/prioclient built for this target, for TestPriorityClients")

// threadSched reports the calling thread's ID, its assigned priority and
// the priority it runs at (sched_priority and sched_curpriority).
func threadSched() (tid, prio, cur int, err error) {
	self := nto.PthreadSelf()
	var p nto.SchedParam
	if _, e := nto.SchedGet(0, self, &p); e != 0 {
		return 0, 0, 0, fmt.Errorf("SchedGet: %w", e)
	}
	return int(self), int(p.Priority), int(p.Curpriority), nil
}

// setThreadPriority sets the calling thread's priority, keeping its
// policy. The goroutine must stay locked to the thread until it ends, so
// that the thread ends with it.
func setThreadPriority(prio int) error {
	var p nto.SchedParam
	if _, e := nto.SchedGet(0, 0, &p); e != 0 {
		return fmt.Errorf("SchedGet: %w", e)
	}
	p.Priority = int32(prio)
	if e := nto.SchedSet(0, 0, nto.SCHED_NOCHANGE, &p); e != 0 {
		return fmt.Errorf("SchedSet(%d): %w", prio, e)
	}
	return nil
}

// TestServerPriority checks the priority of a thread that receives a
// message from a sender of another priority. On a channel made with
// ServerFlags, the thread keeps its priority. On one made with
// ChannelUnblock|ChannelDisconnect, which lacks ChannelFixedPriority, it
// runs at the priority of the sender after the receive. That priority may
// be higher or lower than the one it had, and it lasts until the next
// receive. In a Go program, every goroutine that the scheduler runs on the
// thread meanwhile would run at that priority (TestPriorityClients shows
// it).
//
// Both the receiving and the sending goroutine stay locked to their
// threads until they end. The threads then end with them, together with
// the priorities they were given.
func TestServerPriority(t *testing.T) {
	cases := []struct {
		name    string
		flags   neutrino.ChannelFlags
		inherit bool
	}{
		{"ServerFlags", neutrino.ServerFlags, false},
		{"Unblock|Disconnect", neutrino.ChannelUnblock | neutrino.ChannelDisconnect, true},
	}
	deltas := []int{+5, -3}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ch, co := newPair(t, c.flags)
			defer ch.Close()
			defer co.Close()
			type obs struct {
				before, after int // the receiving thread's priority (current)
				err           error
			}
			before := make(chan obs, len(deltas))
			after := make(chan obs, len(deltas))
			go func() {
				runtime.LockOSThread() // never unlocked (see above)
				buf := make([]byte, 64)
				var m neutrino.Message
				for range deltas {
					_, _, b, err := threadSched()
					before <- obs{before: b, err: err}
					if err != nil {
						return
					}
					if _, err := ch.Receive(buf, &m); err != nil {
						after <- obs{err: err}
						return
					}
					_, _, a, err := threadSched()
					m.Reply(0, nil)
					after <- obs{before: b, after: a, err: err}
				}
			}()
			for _, d := range deltas {
				b := <-before
				if b.err != nil {
					t.Fatal(b.err)
				}
				prio := b.before + d
				sent := make(chan error)
				go func() {
					runtime.LockOSThread() // never unlocked (see above)
					if err := setThreadPriority(prio); err != nil {
						sent <- err
						return
					}
					_, err := co.Send([]byte("prio"), nil)
					sent <- err
				}()
				if err := <-sent; errors.Is(err, syscall.EPERM) {
					ch.Close() // ends the receiving goroutine
					t.Skipf("not allowed to change the priority (not root?): %v", err)
				} else if err != nil {
					t.Fatal(err)
				}
				a := <-after
				if a.err != nil {
					t.Fatal(a.err)
				}
				want := a.before
				if c.inherit {
					want = prio
				}
				t.Logf("receiving thread at priority %d, sender at %d: after the receive the receiving thread runs at %d", a.before, prio, a.after)
				if a.after != want {
					t.Errorf("receiving thread at priority %d, sender at %d: after the receive it runs at %d, want %d", a.before, prio, a.after, want)
				}
			}
		})
	}
}

// TestPriorityClients is an experiment that runs when -prioclient is
// given. C client processes at different priorities send one message each
// to a Go server goroutine. The goroutine is locked to its thread only
// from a receive until it has read the priority of the thread, so that it
// reads the thread that received. After each receive, the server records
// that priority and replies. It then yields to another goroutine, which
// records the priority it runs at. GOMAXPROCS is 1 for the test, so that
// goroutine runs on the same thread. The server records the priority of
// its thread again before it receives the next message. This is done on
// four channels:
//
//   - a channel made with ServerFlags
//   - a channel made with ChannelUnblock|ChannelDisconnect
//   - the channel of Attach (name_attach)
//   - again a channel made with ServerFlags, whose receiving goroutine may
//     now run on a thread that kept a priority it inherited before
func TestPriorityClients(t *testing.T) {
	if *prioClient == "" {
		t.Skip("no -prioclient")
	}
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	prios := []int{6, 15, 30}
	type config struct {
		name string
		open func() (*neutrino.Channel, error)
		args func(ch *neutrino.Channel) []string
	}
	byID := func(ch *neutrino.Channel) []string {
		return []string{strconv.Itoa(os.Getpid()), strconv.Itoa(int(ch.ID()))}
	}
	name := fmt.Sprintf("nto2-prio-%d", os.Getpid())
	serverFlags := func() (*neutrino.Channel, error) { return neutrino.NewChannel(neutrino.ServerFlags) }
	configs := []config{
		{"NewChannel(ServerFlags)", serverFlags, byID},
		{"NewChannel(ChannelUnblock|ChannelDisconnect)", func() (*neutrino.Channel, error) {
			return neutrino.NewChannel(neutrino.ChannelUnblock | neutrino.ChannelDisconnect)
		}, byID},
		{"Attach (name_attach)", func() (*neutrino.Channel, error) { return neutrino.Attach(name) },
			func(*neutrino.Channel) []string { return []string{"-n", name} }},
		{"NewChannel(ServerFlags), again", serverFlags, byID},
	}
	for _, c := range configs {
		ch, err := c.open()
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s (ServerFlags = %#x)", c.name, uint32(neutrino.ServerFlags))
		work, done := make(chan struct{}), make(chan string)
		go func() { // the goroutine the server yields to
			for range work {
				tid, prio, cur, err := threadSched()
				done <- fmt.Sprintf("thread %d, priority %d, running at %d (err %v)", tid, prio, cur, err)
			}
		}()
		serverDone := make(chan struct{})
		go func() {
			defer close(serverDone)
			buf := make([]byte, 64)
			var m neutrino.Message
			tid, prio, cur, _ := threadSched()
			t.Logf("  server goroutine before its first receive: thread %d, priority %d, running at %d", tid, prio, cur)
			for i := 0; i < len(prios); {
				// Without the lock the goroutine may continue on another
				// thread when Receive returns, if its P was given away
				// while it waited.
				runtime.LockOSThread()
				n, err := ch.Receive(buf, &m)
				if err != nil {
					runtime.UnlockOSThread()
					t.Errorf("Receive: %v", err)
					return
				}
				if m.IsPulse() {
					runtime.UnlockOSThread()
					continue // the disconnect of the previous client
				}
				i++
				tid, prio, cur, err := threadSched()
				runtime.UnlockOSThread()
				var cprio, cpid int32
				if n >= 8 {
					cprio, cpid = int32(binary.NativeEndian.Uint32(buf)), int32(binary.NativeEndian.Uint32(buf[4:]))
				}
				rec := fmt.Sprintf("server goroutine after the receive: thread %d, priority %d, running at %d (err %v)", tid, prio, cur, err)
				m.Reply(0, []byte(rec))
				work <- struct{}{}
				w := <-done
				tid2, prio2, cur2, _ := threadSched()
				t.Logf("  client pid %d at priority %d:\n    %s\n    the goroutine it then yielded to: %s\n    server goroutine before its next receive: thread %d, priority %d, running at %d",
					cpid, cprio, rec, w, tid2, prio2, cur2)
			}
		}()
		for _, p := range prios {
			args := append(c.args(ch), strconv.Itoa(p))
			out, err := exec.Command(*prioClient, args...).CombinedOutput()
			if err != nil {
				t.Errorf("prioclient %s: %v: %s", strings.Join(args, " "), err, out)
			}
		}
		<-serverDone
		close(work)
		ch.Close()
	}
}
