// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package resmgr

import (
	"context"
	"errors"
	"syscall"
	"unsafe"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino"
	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/internal/nto"
)

// Events are the readiness conditions of a Pollable File.
type Events uint8

const (
	// Readable means that a read would not wait (_NOTIFY_COND_INPUT).
	Readable Events = 1 << iota
	// Writable means that a write would not wait (_NOTIFY_COND_OUTPUT).
	Writable
)

// ErrWouldBlock is what Read and Write of a Pollable File return, with 0
// bytes, when they would have to wait. It is syscall.EAGAIN.
var ErrWouldBlock error = syscall.EAGAIN

// A Pollable is a File whose reads or writes may have to wait, like a
// pipe or a device. Read and Write return ErrWouldBlock instead of
// waiting. Poll reports which of Readable and Writable hold now. It also
// returns a channel that is closed when they may have changed, for
// example when data is added or taken. A nil channel means that they
// never change. A queue of lines that readers wait for looks like this:
//
//	type queue struct {
//		mu      sync.Mutex
//		lines   [][]byte
//		changed chan struct{} // closed and replaced by add
//	}
//
//	func (q *queue) add(l []byte) {
//		q.mu.Lock()
//		q.lines = append(q.lines, l)
//		close(q.changed)
//		q.changed = make(chan struct{})
//		q.mu.Unlock()
//	}
//
//	type reader struct {
//		q    *queue
//		next int // each open reads every line
//	}
//
//	func (r *reader) Poll() (resmgr.Events, <-chan struct{}) {
//		r.q.mu.Lock()
//		defer r.q.mu.Unlock()
//		if r.next < len(r.q.lines) {
//			return resmgr.Readable | resmgr.Writable, r.q.changed
//		}
//		return resmgr.Writable, r.q.changed
//	}
//
//	func (r *reader) Read(ctx context.Context, p []byte, off int64) (int, error) {
//		r.q.mu.Lock()
//		defer r.q.mu.Unlock()
//		if r.next == len(r.q.lines) {
//			return 0, resmgr.ErrWouldBlock
//		}
//		r.next++
//		return copy(p, r.q.lines[r.next-1]), nil
//	}
//
// The reader also needs Write and Close. The Server does the rest the
// way a QNX server does:
//
//   - A read or write on a descriptor opened without O_NONBLOCK waits.
//     When Read or Write returns ErrWouldBlock, the Server waits until
//     Poll's channel is closed and tries again. The wait ends with EINTR
//     when the client asks to be unblocked because of a signal or a
//     timeout. It ends with EBADF when the file is closed. With
//     O_NONBLOCK, set at open or later with fcntl(F_SETFL), the client
//     gets EAGAIN.
//   - I/O notification (_IO_NOTIFY) works, so poll(), select() and
//     ionotify() work on the path. An arm (_NOTIFY_ACTION_POLLARM,
//     CONDARM or TRANARM) delivers its event once when the condition
//     holds. The event goes with MsgDeliverEvent and the rcvid of the
//     notify message. A condition that holds already is reported in the
//     reply, and nothing is armed.
//   - Arms belong to the client's descriptor, and a dup has separate
//     arms. A new arm of a condition replaces the descriptor's earlier
//     one. An arm with no event (SIGEV_NONE or a NULL event) removes it.
//     Arms go away without an event when the descriptor is closed. They
//     also go away when the client process goes, before its server
//     connection ID can be reused.
//   - fcntl(F_GETFL) and fcntl(F_SETFL) work, as they do for every File
//     of the Server. They send _IO_DEVCTL with DCMD_ALL_GETFLAGS and
//     DCMD_ALL_SETFLAGS.
//
// Package os makes a file that is not a regular file or a directory
// non-blocking and then registers it with the Go runtime's poller. Read
// deadlines and many blocked readers then cost no thread each. A
// Pollable handler should therefore report os.ModeCharDevice in
// Info.Mode.
//
// Poll is called like Read and Write, never at the same time as another
// method of the File. The Server calls it whenever it must know the
// conditions, so it must not block.
type Pollable interface {
	File
	Poll() (Events, <-chan struct{})
}

// waitLocked is called with o.mu held after Read or Write of a Pollable
// file returned ErrWouldBlock. ch is Poll's channel from before that
// call. waitLocked releases o.mu. On a non-blocking open it returns
// EAGAIN. Otherwise it waits and returns:
//
//   - 0 when ch is closed, and the caller tries again
//   - EINTR when the client asks to be unblocked or the Server is closed
//   - EBADF when the file is closed
func (o *openFile) waitLocked(ctx context.Context, ch <-chan struct{}) syscall.Errno {
	nonblock := o.flags.Load()&nto.O_NONBLOCK != 0
	o.mu.Unlock()
	if nonblock || ch == nil {
		return syscall.EAGAIN
	}
	select {
	case <-ch:
		return 0
	case <-ctx.Done():
		return syscall.EINTR
	case <-o.done:
		return syscall.EBADF
	}
}

// conditions maps _NOTIFY_COND_* flags, and with _NOTIFY_COND_EXTEN the
// extended _NOTIFY_CONDE_RDNORM and WRNORM, to Events.
func conditions(flags int32) Events {
	f := uint32(flags)
	exten := f&nto.NOTIFY_COND_EXTEN != 0
	var e Events
	if f&nto.NOTIFY_COND_INPUT != 0 || exten && f&nto.NOTIFY_CONDE_RDNORM != 0 {
		e |= Readable
	}
	if f&nto.NOTIFY_COND_OUTPUT != 0 || exten && f&nto.NOTIFY_CONDE_WRNORM != 0 {
		e |= Writable
	}
	return e
}

// condFlags maps Events to _NOTIFY_COND_* flags. With exten it also sets
// the extended ones, as the C framework reports them to poll() and
// select(). For input and output the C framework reports 0xb0000003
// (notifyfacts.c).
func condFlags(e Events, exten bool) uint32 {
	var f uint32
	if e&Readable != 0 {
		f |= nto.NOTIFY_COND_INPUT
		if exten {
			f |= nto.NOTIFY_CONDE_RDNORM
		}
	}
	if e&Writable != 0 {
		f |= nto.NOTIFY_COND_OUTPUT
		if exten {
			f |= nto.NOTIFY_CONDE_WRNORM
		}
	}
	if exten && f != 0 {
		f |= nto.NOTIFY_COND_EXTEN
	}
	return f
}

// An armKey names one condition armed by one client descriptor.
type armKey struct {
	conn bindKey
	cond Events // Readable or Writable
}

// An arm is an event to deliver once when its condition holds.
type arm struct {
	rcvid neutrino.ReceiveID // of the notify message, usable until the client's connection goes
	ev    nto.Sigevent       // the client's event, as it sent it
	exten bool               // armed with _NOTIFY_COND_EXTEN (poll, select)
	tran  bool               // TRANARM: only after a change that came after the arm
	since <-chan struct{}    // Poll's channel when the arm was made
}

// event returns the event to deliver for condition c. poll() and
// select() arm with extended conditions. For such an arm, the C
// framework ORs the conditions met into the value and puts the negated
// extended ones into the code. The C library's poll() reads them, and
// sys/iomgr.h describes the code. In notifyfacts.c, a value of 0x1 is
// delivered as 0x90000001 with code -1. Other arms are delivered as the
// client sent them.
func (a *arm) event(c Events) neutrino.Event {
	ev := a.ev
	if a.exten {
		f := condFlags(c, true)
		p := unsafe.Pointer(&ev)
		v := (*uint64)(unsafe.Add(p, nto.SIGEV_VALUE_OFF))
		*v |= uint64(f &^ 0xffff)
		*(*int16)(unsafe.Add(p, nto.SIGEV_CODE_OFF)) = -int16(f & 0xffff)
	}
	e, _ := neutrino.EventFromBytes(unsafe.Slice((*byte)(unsafe.Pointer(&ev)), neutrino.EventSize))
	return e
}

// polled calls Poll with o.mu held. It reports false if o is closed.
func (o *openFile) polled(pf Pollable) (Events, <-chan struct{}, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return 0, nil, false
	}
	ev, ch := pf.Poll()
	return ev, ch, true
}

// disarm removes the arms of the client descriptor conn for the
// conditions in conds (every condition if conds is 0). When it returns, no
// event of those arms is being delivered or will be.
func (o *openFile) disarm(conn bindKey, conds Events) {
	if o.done == nil {
		return // not a Pollable file
	}
	o.armMu.Lock()
	defer o.armMu.Unlock()
	for k := range o.arms {
		if k.conn == conn && (conds == 0 || k.cond&conds != 0) {
			delete(o.arms, k)
		}
	}
}

// arm records an arm for each condition in conds and makes sure that
// the file's watcher looks at it.
func (s *Server) arm(o *openFile, conn bindKey, conds Events, a arm) {
	o.armMu.Lock()
	defer o.armMu.Unlock()
	if o.arms == nil {
		o.arms = make(map[armKey]arm)
	}
	for _, c := range []Events{Readable, Writable} {
		if conds&c != 0 {
			o.arms[armKey{conn, c}] = a
		}
	}
	if !o.watching {
		// The request that arms holds a count of s.wg, so the count is
		// not zero here even if Close is waiting.
		o.watching = true
		s.wg.Add(1)
		go s.watch(o)
		return
	}
	select {
	case o.kick <- struct{}{}:
	default:
	}
}

// watch delivers each arm of o once when its condition holds. It returns
// when no arm is left or when the file or the Server is closed.
func (s *Server) watch(o *openFile) {
	defer s.wg.Done()
	pf := o.f.(Pollable)
	for {
		ev, ch, open := o.polled(pf)
		o.armMu.Lock()
		if !open {
			o.arms = nil
		}
		for k, a := range o.arms {
			if ev&k.cond == 0 || a.tran && !closed(a.since) {
				continue
			}
			delete(o.arms, k)
			ev := a.event(k.cond)
			err := a.rcvid.DeliverEvent(&ev)
			s.tracef("notify deliver to scoid=%#x coid=%#x (%s): %s", k.conn.scoid, k.conn.coid, condName(k.cond), errName(err))
		}
		if len(o.arms) == 0 {
			o.watching = false
			o.armMu.Unlock()
			return
		}
		o.armMu.Unlock()
		select {
		case <-ch:
		case <-o.kick:
		case <-o.done:
		case <-s.ctx.Done():
			o.armMu.Lock()
			o.arms, o.watching = nil, false
			o.armMu.Unlock()
			return
		}
	}
}

func closed(ch <-chan struct{}) bool {
	if ch == nil {
		return false
	}
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func condName(e Events) string {
	switch e {
	case Readable:
		return "input"
	case Writable:
		return "output"
	case Readable | Writable:
		return "input|output"
	}
	return "none"
}

func errName(err error) string {
	if err == nil {
		return "ok"
	}
	var e syscall.Errno
	if errors.As(err, &e) {
		return reply{errno: e}.describe()
	}
	return err.Error()
}

var notifyActions = [...]string{"TRANARM", "CONDARM", "POLL", "POLLARM", "EDGEARM"}

// notify answers _IO_NOTIFY on the open file o of the client descriptor
// conn. Only a Pollable file supports notification. The others get
// ENOSYS, as procnto answers for /dev/null (qnx/tests/facts/ionotify.c,
// step 1). Package os then uses blocking I/O on them.
func (s *Server) notify(m *neutrino.Message, msg []byte, o *openFile, conn bindKey) {
	var n nto.IoNotify
	if !decode(msg, &n, size(&n)) {
		m.RcvID.Error(syscall.EINVAL)
		return
	}
	pf, ok := o.f.(Pollable)
	act := int(n.Action) & nto.NOTIFY_ACTION_MASK
	name := "?"
	if act < len(notifyActions) {
		name = notifyActions[act]
	}
	if !ok {
		s.tracef("notify %s flags=%#x: ENOSYS", name, uint32(n.Flags))
		m.RcvID.Error(syscall.ENOSYS)
		return
	}
	rcvid := m.RcvID
	s.start(rcvid, func(ctx context.Context) reply {
		r := s.notifyArm(rcvid, &n, act, o, pf, conn)
		s.tracef("notify %s flags=%#x: %s", name, uint32(n.Flags), r.what)
		return r.reply
	})
}

type notifyResult struct {
	reply
	what string
}

func (s *Server) notifyArm(rcvid neutrino.ReceiveID, n *nto.IoNotify, act int, o *openFile, pf Pollable, conn bindKey) notifyResult {
	exten := uint32(n.Flags)&nto.NOTIFY_COND_EXTEN != 0
	if exten && n.Nfds == 0 {
		// poll() and select() send extended conditions with the pollfd
		// array, so nfds is 1 or more. ionotify() sends them without it,
		// and the C framework refuses that with EINVAL (notifyfacts.c).
		// The pipe, socket and pty servers of QNX do the same
		// (qnx/tests/facts/ionotify.c, step 4.3).
		return notifyResult{fail(syscall.EINVAL), "EINVAL (extended conditions without pollfds)"}
	}
	want := conditions(n.Flags)
	ev, ch, open := o.polled(pf)
	if !open {
		return notifyResult{fail(syscall.EBADF), "EBADF"}
	}
	met := ev & want
	noEvent := n.Event.Notify&nto.SIGEV_TYPE_MASK == nto.SIGEV_NONE
	answer := func(e Events, what string) notifyResult {
		var r nto.IoNotifyReply
		r.Flags = condFlags(e, exten)
		return notifyResult{reply{data: asBytes(&r)}, what + ", met " + condName(e)}
	}
	newArm := func(tran bool) {
		s.arm(o, conn, want, arm{rcvid: rcvid, ev: n.Event, exten: exten, tran: tran, since: ch})
	}
	switch act {
	case nto.NOTIFY_ACTION_POLL:
		if noEvent {
			o.disarm(conn, want)
		}
		return answer(met, "polled")
	case nto.NOTIFY_ACTION_POLLARM:
		switch {
		case met != 0:
			return answer(met, "nothing armed")
		case noEvent:
			o.disarm(conn, want)
			return answer(0, "disarmed")
		case want == 0:
			return answer(0, "nothing to arm")
		}
		newArm(false)
		return answer(0, "armed")
	case nto.NOTIFY_ACTION_CONDARM:
		if met != 0 {
			return answer(met, "nothing armed")
		}
		if noEvent || want == 0 {
			o.disarm(conn, want)
			return notifyResult{fail(syscall.EAGAIN), "EAGAIN, nothing armed"}
		}
		newArm(false)
		return notifyResult{fail(syscall.EAGAIN), "EAGAIN, armed"}
	case nto.NOTIFY_ACTION_TRANARM, nto.NOTIFY_ACTION_EDGEARM:
		// Both arm even when the condition holds now, and fire on the
		// next change after which it holds. An EDGEARM is served as a
		// TRANARM. The C framework also arms an EDGEARM and delivers it
		// on the next write (notifyfacts.c).
		if noEvent || want == 0 {
			o.disarm(conn, want)
			return answer(0, "disarmed")
		}
		newArm(true)
		return answer(0, "armed for the next change")
	}
	return notifyResult{fail(syscall.EINVAL), "EINVAL (action not supported)"}
}

// devctl answers _IO_DEVCTL. It serves DCMD_ALL_GETFLAGS and
// DCMD_ALL_SETFLAGS for every open file, which fcntl(F_GETFL) and
// fcntl(F_SETFL) send. Every other command gets ENOTTY, including the
// DCMD_CHR_ISATTY that isatty sends.
func (s *Server) devctl(m *neutrino.Message, msg []byte, key bindKey) {
	var d nto.IoDevctl
	decode(msg, &d, size(&d))
	dcmd := d.Dcmd
	s.mu.Lock()
	b, ok := s.binds[key]
	s.mu.Unlock()
	if !ok {
		m.RcvID.Error(syscall.EBADF)
		return
	}
	o := b.o
	if dcmd != nto.DCMD_ALL_GETFLAGS && dcmd != nto.DCMD_ALL_SETFLAGS {
		dv, ok := o.f.(Devctler)
		if !ok {
			s.tracef("devctl dcmd=%#x: ENOTTY", uint32(dcmd))
			m.RcvID.Error(syscall.ENOTTY)
			return
		}
		s.devctlFile(m, msg, &d, o, dv)
		return
	}
	var r nto.IoDevctlReply
	if dcmd == nto.DCMD_ALL_SETFLAGS {
		var v int32
		if !decode(msg[min(len(msg), int(size(&d))):], &v, size(&v)) {
			m.RcvID.Error(syscall.EINVAL)
			return
		}
		for {
			old := o.flags.Load()
			if o.flags.CompareAndSwap(old, old&^setFlags|v&setFlags) {
				break
			}
		}
		s.tracef("devctl SETFLAGS %#x", uint32(v))
		m.RcvID.Reply(0, asBytes(&r))
		return
	}
	v := o.flags.Load() | int32(o.access())
	s.tracef("devctl GETFLAGS: %#x", uint32(v))
	r.Nbytes = uint32(size(&v))
	m.RcvID.Reply(0, append(asBytes(&r), asBytes(&v)...))
}

// devctlFile passes the devctl message m, decoded into d, to the
// Devctler of the open o.
func (s *Server) devctlFile(m *neutrino.Message, msg []byte, d *nto.IoDevctl, o *openFile, dv Devctler) {
	cmd := uint32(d.Dcmd)
	hdr := int(size(d))
	var r nto.IoDevctlReply
	// The client's buffers bound the data: what it sent after the header,
	// or the room in its reply buffer after the reply header.
	n := min(int(d.Nbytes), max(m.Info.SrcMsgLen-hdr, m.Info.DstMsgLen-int(size(&r)), 0))
	rcvid := m.RcvID
	data := make([]byte, n)
	got := 0
	if cmd&nto.DEVDIR_TO != 0 {
		// msg is the receive buffer, which the next receive overwrites.
		got = copy(data, msg[min(hdr, len(msg)):])
	}
	s.start(rcvid, func(ctx context.Context) reply {
		if cmd&nto.DEVDIR_TO != 0 {
			if got < n {
				if _, err := rcvid.Read(data[got:], hdr+got); err != nil {
					return fail(errnoOf(err))
				}
			}
		}
		o.mu.Lock()
		closed := o.closed
		var info int
		var err error
		if !closed {
			info, err = dv.Devctl(ctx, cmd, data)
		}
		o.mu.Unlock()
		if closed {
			return fail(syscall.EBADF)
		}
		s.tracef("devctl dcmd=%#x nbytes=%d: dev_info %d, %s", cmd, n, info, errName(err))
		if err != nil {
			return fail(errnoOf(err))
		}
		r.Val = int32(info)
		if cmd&nto.DEVDIR_FROM == 0 {
			return reply{data: asBytes(&r)}
		}
		r.Nbytes = uint32(n)
		return reply{data: append(asBytes(&r), data...)}
	})
}

// setFlags are the flags fcntl(F_SETFL) may change.
const setFlags = nto.O_NONBLOCK | nto.O_APPEND

// access returns the O_ACCMODE value of the open.
func (o *openFile) access() int {
	switch {
	case o.read && o.write:
		return nto.O_RDWR
	case o.write:
		return nto.O_WRONLY
	}
	return nto.O_RDONLY
}
