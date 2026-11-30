// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package resmgr

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino"
	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/internal/nto"
)

// Info is what stat(2) and ls -l report for the path.
type Info struct {
	// Mode holds the permission bits and the file type: a regular file,
	// or a character device if os.ModeCharDevice is set.
	Mode    os.FileMode
	Size    int64
	ModTime time.Time
	UID     int
	GID     int
}

// OpenRequest describes an open(2) of the path.
type OpenRequest struct {
	Read  bool // opened for reading (_IO_FLAG_RD in the connect message's ioflag)
	Write bool // opened for writing (_IO_FLAG_WR)
	// Flags are the other open(2) flags (O_APPEND, O_CREAT, O_TRUNC, ...):
	// outside the access bits, ioflag carries the O_ values of fcntl.h
	// (sys/iomsg.h).
	Flags  int
	Client neutrino.MsgInfo // the process that opens
}

// A Handler serves a registered path. Open is called for every open of
// the path and returns the File that serves it; returning an error (a
// syscall.Errno, os.ErrPermission, ...) fails the open with that error.
// Stat reports the path's Info for stat and fstat. Both may be called
// concurrently.
type Handler interface {
	Open(ctx context.Context, req *OpenRequest) (File, error)
	Stat(ctx context.Context) (Info, error)
}

// A File serves one open of the path, and every descriptor dup'ed from
// it. The Server tracks the file offset: Read and Write get the offset at
// which the client reads or writes (for a plain read(2) the current
// offset, which then advances by the count returned; for pread(2) the
// given offset). Read returns 0 (with nil or io.EOF) at the end of the
// data. Calls on one File are never concurrent.
type File interface {
	Read(ctx context.Context, p []byte, off int64) (int, error)
	Write(ctx context.Context, p []byte, off int64) (int, error)
	Close() error
}

// Options are optional settings of Register.
type Options struct {
	// Trace, if not nil, is called from the receive loop with a one-line
	// description of every message and pulse the Server receives.
	Trace func(string)
}

// A Server is a registered path and the channel that serves it.
type Server struct {
	path   string
	h      Handler
	trace  func(string)
	ch     *neutrino.Channel
	link   int32
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	mu     sync.Mutex
	closed bool
	binds  map[bindKey]binding
	reqs   map[neutrino.ReceiveID]context.CancelFunc
	wg     sync.WaitGroup

	closeOnce sync.Once
	closeErr  error
}

// A bindKey identifies a client's connection: QNX delivers every I/O
// message of one connection with the same scoid and coid.
type bindKey struct {
	scoid neutrino.ServerConnectionID
	coid  neutrino.ConnectionID
}

type binding struct {
	o   *openFile
	pid int // the process that holds the connection
}

// openFile is one open of the path (an OCB in QNX terms).
type openFile struct {
	mu     sync.Mutex // serializes the requests on it
	f      File
	read   bool
	write  bool
	flags  int
	offset int64
	closed bool
	refs   int // bindings that refer to it; protected by Server.mu
}

// maxIO bounds the buffer of a single read request.
const maxIO = 1 << 20

// Register registers path (for example "/dev/example") for h with
// pathmgr_link(path, ND_LOCAL_NODE, 0, chid, 0, _FTYPE_ANY,
// PATHMGR_FLAG_SELF) on a new channel with neutrino.ServerFlags. Clients
// that open the path block until Serve runs.
func Register(path string, h Handler, opts *Options) (*Server, error) {
	p, err := nto.CString(path)
	if err != nil {
		return nil, err
	}
	ch, err := neutrino.NewChannel(neutrino.ServerFlags)
	if err != nil {
		return nil, err
	}
	link, e := nto.PathmgrLink(p, nto.ND_LOCAL_NODE, 0, int32(ch.ID()), 0, nto.FTYPE_ANY, nto.PATHMGR_FLAG_SELF)
	if e != 0 {
		ch.Close()
		return nil, &os.PathError{Op: "pathmgr_link", Path: path, Err: e}
	}
	s := &Server{
		path:  path,
		h:     h,
		ch:    ch,
		link:  link,
		done:  make(chan struct{}),
		binds: make(map[bindKey]binding),
		reqs:  make(map[neutrino.ReceiveID]context.CancelFunc),
	}
	if opts != nil {
		s.trace = opts.Trace
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	return s, nil
}

// Path returns the registered path.
func (s *Server) Path() string { return s.path }

// Close removes the path, cancels the requests in progress and waits for
// their replies (new requests get EBADF meanwhile), destroys the channel,
// which ends Serve and releases every client still waiting (with ESRCH),
// and closes the Files still open.
func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		defer close(s.done)
		if e := nto.Close(s.link); e != 0 {
			s.closeErr = &os.PathError{Op: "close link", Path: s.path, Err: e}
		}
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		s.cancel()
		s.wg.Wait()
		if err := s.ch.Close(); err != nil && s.closeErr == nil {
			s.closeErr = err
		}
		s.mu.Lock()
		var opens []*openFile
		for k, b := range s.binds {
			delete(s.binds, k)
			if b.o.refs--; b.o.refs == 0 {
				opens = append(opens, b.o)
			}
		}
		s.mu.Unlock()
		for _, o := range opens {
			s.closeFile(o)
		}
	})
	return s.closeErr
}

// Serve receives and answers requests until Close, then returns nil once
// Close has finished.
func (s *Server) Serve() error {
	buf := make([]byte, 2048)
	var m neutrino.Message
	for {
		n, err := s.ch.Receive(buf, &m)
		if err != nil {
			if errors.Is(err, neutrino.ErrClosed) {
				<-s.done
				return nil
			}
			return err
		}
		if m.IsPulse() {
			s.pulse(m.Pulse)
			continue
		}
		s.dispatch(&m, buf[:n])
	}
}

func (s *Server) tracef(format string, args ...any) {
	if s.trace != nil {
		s.trace(fmt.Sprintf(format, args...))
	}
}

func (s *Server) pulse(p neutrino.Pulse) {
	switch p.Code {
	case neutrino.PulseDisconnect:
		// The client process has no connection to us left (it closed
		// them or it ended). neutrino has detached the scoid.
		s.tracef("pulse disconnect scoid=%#x", p.SCOID)
		s.mu.Lock()
		var opens []*openFile
		for k, b := range s.binds {
			if k.scoid == p.SCOID {
				delete(s.binds, k)
				if b.o.refs--; b.o.refs == 0 {
					opens = append(opens, b.o)
				}
			}
		}
		closed := s.closed
		if !closed {
			// A request may still hold the file: close it on its own
			// goroutine so that the receive loop does not wait.
			for _, o := range opens {
				s.wg.Add(1)
				go func() {
					defer s.wg.Done()
					s.closeFile(o)
				}()
			}
		}
		s.mu.Unlock()
		if closed {
			for _, o := range opens {
				s.closeFile(o)
			}
		}
	case neutrino.PulseUnblock:
		// A client waiting for a reply was interrupted. It stays blocked
		// until it is answered: cancel its request so that the answer
		// comes soon. The pulse may be older than the reply to that
		// request, and the rcvid already that of the client's next
		// request; only a message whose client still asks to be
		// unblocked (_NTO_MI_UNBLOCK_REQ) is cancelled.
		rcvid := neutrino.ReceiveID(p.Value)
		s.mu.Lock()
		cancel := s.reqs[rcvid]
		s.mu.Unlock()
		var info neutrino.MsgInfo
		pending := cancel != nil && rcvid.Info(&info) == nil && info.UnblockRequested()
		s.tracef("pulse unblock rcvid=%#x (request in progress: %v)", rcvid, pending)
		if pending {
			cancel()
		}
	default:
		s.tracef("pulse code=%d", p.Code)
	}
}

// closeFile closes o once every request on it has returned.
func (s *Server) closeFile(o *openFile) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return nil
	}
	o.closed = true
	return o.f.Close()
}

// start registers a request so that an unblock pulse can cancel it and
// runs fn on a new goroutine; fn's result is the reply. It must be called
// from the receive loop.
func (s *Server) start(rcvid neutrino.ReceiveID, fn func(ctx context.Context) reply) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		rcvid.Error(syscall.EBADF)
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.reqs[rcvid] = cancel
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		r := fn(ctx)
		s.mu.Lock()
		delete(s.reqs, rcvid)
		s.mu.Unlock()
		cancel()
		r.send(rcvid)
	}()
}

// reply is the answer to a request: an error, or a status and data.
type reply struct {
	errno  syscall.Errno
	status int
	data   []byte
}

func (r reply) send(rcvid neutrino.ReceiveID) {
	if r.errno != 0 {
		rcvid.Error(r.errno)
		return
	}
	rcvid.Reply(r.status, r.data)
}

func fail(e syscall.Errno) reply { return reply{errno: e} }

// errnoOf maps a Handler or File error to the errno the client gets.
func errnoOf(err error) syscall.Errno {
	var e syscall.Errno
	switch {
	case errors.As(err, &e):
		return e
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return syscall.EINTR
	case errors.Is(err, os.ErrPermission):
		return syscall.EACCES
	case errors.Is(err, os.ErrNotExist):
		return syscall.ENOENT
	case errors.Is(err, os.ErrExist):
		return syscall.EEXIST
	case errors.Is(err, os.ErrClosed):
		return syscall.EBADF
	}
	return syscall.EIO
}

// decode copies the first n bytes of b into *v, which must be at least n
// bytes; it reports whether b was long enough.
func decode[T any](b []byte, v *T, n uintptr) bool {
	if uintptr(len(b)) < n || n > unsafe.Sizeof(*v) {
		return false
	}
	copy(unsafe.Slice((*byte)(unsafe.Pointer(v)), n), b)
	return true
}

func size[T any](v *T) uintptr { return unsafe.Sizeof(*v) }

func asBytes[T any](v *T) []byte {
	return unsafe.Slice((*byte)(unsafe.Pointer(v)), unsafe.Sizeof(*v))
}

func (s *Server) dispatch(m *neutrino.Message, msg []byte) {
	rcvid := m.RcvID
	if len(msg) < 2 {
		rcvid.Error(syscall.ENOSYS)
		return
	}
	key := bindKey{m.Info.SCOID, m.Info.COID}
	switch t := *(*uint16)(unsafe.Pointer(&msg[0])); t {
	case nto.IO_CONNECT:
		s.connect(m, msg)
	case nto.IO_DUP:
		s.dup(m, msg)
	case nto.IO_CLOSE:
		s.tracef("close coid=%#x", m.Info.COID)
		s.mu.Lock()
		b, ok := s.binds[key]
		last := false
		if ok {
			delete(s.binds, key)
			b.o.refs--
			last = b.o.refs == 0
		}
		s.mu.Unlock()
		if !ok {
			rcvid.Error(syscall.EBADF)
			return
		}
		if !last {
			rcvid.Reply(0, nil)
			return
		}
		s.start(rcvid, func(ctx context.Context) reply {
			if err := s.closeFile(b.o); err != nil {
				return fail(errnoOf(err))
			}
			return reply{}
		})
	case nto.IO_READ, nto.IO_WRITE, nto.IO_STAT, nto.IO_LSEEK:
		s.mu.Lock()
		b, ok := s.binds[key]
		s.mu.Unlock()
		if !ok {
			s.tracef("message %#x on unknown coid=%#x: EBADF", t, m.Info.COID)
			rcvid.Error(syscall.EBADF)
			return
		}
		s.ioMsg(m, msg, t, b.o)
	case nto.IO_DEVCTL:
		var d nto.IoDevctl
		decode(msg, &d, size(&d))
		s.tracef("devctl dcmd=%#x: ENOTTY", uint32(d.Dcmd))
		rcvid.Error(syscall.ENOTTY)
	default:
		s.tracef("message type %#x: ENOSYS", t)
		rcvid.Error(syscall.ENOSYS)
	}
}

func (s *Server) connect(m *neutrino.Message, msg []byte) {
	rcvid := m.RcvID
	var c nto.IoConnect
	hdr := unsafe.Offsetof(c.Path)
	if !decode(msg, &c, hdr) {
		rcvid.Error(syscall.EINVAL)
		return
	}
	// The path is relative to the registered one: only "" is ours.
	pathLen := int(c.Path_len)
	if pathLen > 1 && int(hdr) < len(msg) && msg[hdr] != 0 {
		s.tracef("connect subtype=%d path=%q: ENOENT", c.Subtype, cstr(msg[hdr:]))
		rcvid.Error(syscall.ENOENT)
		return
	}
	switch c.Subtype {
	case nto.IO_CONNECT_OPEN:
		access := c.Ioflag & (nto.IO_FLAG_RD | nto.IO_FLAG_WR)
		req := &OpenRequest{
			Read:   access&nto.IO_FLAG_RD != 0,
			Write:  access&nto.IO_FLAG_WR != 0,
			Flags:  int(c.Ioflag &^ nto.IO_FLAG_MASK),
			Client: m.Info,
		}
		s.tracef("connect open ioflag=%#x (read=%v write=%v) mode=%#o", c.Ioflag, req.Read, req.Write, c.Mode)
		switch {
		case req.Flags&nto.O_DIRECTORY != 0 || c.Eflag&nto.IO_CONNECT_EFLAG_DIR != 0:
			rcvid.Error(syscall.ENOTDIR)
			return
		case req.Flags&nto.O_CREAT != 0 && req.Flags&nto.O_EXCL != 0:
			rcvid.Error(syscall.EEXIST)
			return
		}
		key := bindKey{m.Info.SCOID, m.Info.COID}
		pid := m.Info.PID
		s.start(rcvid, func(ctx context.Context) reply {
			f, err := s.h.Open(ctx, req)
			if err != nil {
				return fail(errnoOf(err))
			}
			o := &openFile{f: f, read: req.Read, write: req.Write, flags: req.Flags, refs: 1}
			s.mu.Lock()
			old, had := s.binds[key]
			s.binds[key] = binding{o, pid}
			var drop *openFile
			if had {
				if old.o.refs--; old.o.refs == 0 {
					drop = old.o
				}
			}
			s.mu.Unlock()
			if drop != nil {
				s.closeFile(drop)
			}
			return reply{}
		})
	case nto.IO_CONNECT_COMBINE, nto.IO_CONNECT_COMBINE_CLOSE:
		// The I/O message follows the path, 8-byte aligned (observed:
		// facts.c "combine"), and is extra_len bytes long.
		at := (int(hdr) + pathLen + 7) &^ 7
		if at+int(c.Extra_len) > len(msg) || c.Extra_len < 2 {
			rcvid.Error(syscall.EINVAL)
			return
		}
		sub := msg[at : at+int(c.Extra_len)]
		t := *(*uint16)(unsafe.Pointer(&sub[0]))
		if c.Subtype != nto.IO_CONNECT_COMBINE_CLOSE || t != nto.IO_STAT {
			s.tracef("connect combine subtype=%d with message %#x: ENOSYS", c.Subtype, t)
			rcvid.Error(syscall.ENOSYS)
			return
		}
		var st nto.IoStat
		decode(sub, &st, size(&st))
		s.tracef("connect combine-close + stat format=%d", st.Zero)
		s.start(rcvid, func(ctx context.Context) reply { return s.stat(ctx, st.Zero) })
	default:
		s.tracef("connect subtype=%d: ENOSYS", c.Subtype)
		rcvid.Error(syscall.ENOSYS)
	}
}

func (s *Server) dup(m *neutrino.Message, msg []byte) {
	var d nto.IoDup
	if !decode(msg, &d, size(&d)) {
		m.RcvID.Error(syscall.EINVAL)
		return
	}
	src := bindKey{neutrino.ServerConnectionID(d.Info.Scoid), neutrino.ConnectionID(d.Info.Coid)}
	dst := bindKey{m.Info.SCOID, m.Info.COID}
	s.tracef("dup pid=%d coid=%#x onto pid=%d coid=%#x", d.Info.Pid, d.Info.Coid, m.Info.PID, m.Info.COID)
	s.mu.Lock()
	b, ok := s.binds[src]
	if !ok || b.pid != int(d.Info.Pid) {
		s.mu.Unlock()
		m.RcvID.Error(syscall.EBADF)
		return
	}
	var drop *openFile
	if old, had := s.binds[dst]; had && old.o != b.o {
		if old.o.refs--; old.o.refs == 0 {
			drop = old.o
		}
	} else if had {
		b.o.refs--
	}
	b.o.refs++
	s.binds[dst] = binding{b.o, m.Info.PID}
	s.mu.Unlock()
	if drop == nil {
		m.RcvID.Reply(0, nil)
		return
	}
	s.start(m.RcvID, func(ctx context.Context) reply {
		s.closeFile(drop)
		return reply{}
	})
}

func (s *Server) ioMsg(m *neutrino.Message, msg []byte, t uint16, o *openFile) {
	switch t {
	case nto.IO_READ:
		var r nto.IoRead
		if !decode(msg, &r, size(&r)) {
			m.RcvID.Error(syscall.EINVAL)
			return
		}
		xtype := r.Xtype & nto.IO_XTYPE_MASK
		pread, at := false, int64(0)
		switch xtype {
		case nto.IO_XTYPE_NONE:
		case nto.IO_XTYPE_OFFSET:
			var x nto.XtypeOffset
			if !decode(msg[size(&r):], &x, size(&x)) {
				m.RcvID.Error(syscall.EINVAL)
				return
			}
			pread, at = true, x.Offset
		default:
			m.RcvID.Error(syscall.ENOSYS)
			return
		}
		n := min(int(r.Nbytes), maxIO)
		s.tracef("read nbytes=%d xtype=%d", r.Nbytes, xtype)
		s.start(m.RcvID, func(ctx context.Context) reply {
			o.mu.Lock()
			defer o.mu.Unlock()
			if o.closed {
				return fail(syscall.EBADF)
			}
			if !o.read {
				return fail(syscall.EBADF)
			}
			off := o.offset
			if pread {
				off = at
			}
			p := make([]byte, n)
			got, err := o.f.Read(ctx, p, off)
			if err != nil && err != io.EOF && got == 0 {
				return fail(errnoOf(err))
			}
			if !pread {
				o.offset += int64(got)
			}
			return reply{status: got, data: p[:got]}
		})
	case nto.IO_WRITE:
		var w nto.IoWrite
		if !decode(msg, &w, size(&w)) {
			m.RcvID.Error(syscall.EINVAL)
			return
		}
		xtype := w.Xtype & nto.IO_XTYPE_MASK
		dataAt := int(size(&w))
		pwrite, at := false, int64(0)
		switch xtype {
		case nto.IO_XTYPE_NONE:
		case nto.IO_XTYPE_OFFSET:
			var x nto.XtypeOffset
			if !decode(msg[dataAt:], &x, size(&x)) {
				m.RcvID.Error(syscall.EINVAL)
				return
			}
			pwrite, at = true, x.Offset
			dataAt += int(size(&x))
		default:
			m.RcvID.Error(syscall.ENOSYS)
			return
		}
		n := int(w.Nbytes)
		if n > maxIO {
			m.RcvID.Error(syscall.EFBIG)
			return
		}
		s.tracef("write nbytes=%d xtype=%d", w.Nbytes, xtype)
		rcvid := m.RcvID
		s.start(rcvid, func(ctx context.Context) reply {
			o.mu.Lock()
			defer o.mu.Unlock()
			if o.closed || !o.write {
				return fail(syscall.EBADF)
			}
			// The data follows the header in the client's message;
			// MsgRead copies it from there whatever part of it fitted in
			// the receive buffer.
			p := make([]byte, n)
			if got, err := rcvid.Read(p, dataAt); err != nil || got != n {
				return fail(syscall.EFAULT)
			}
			off := o.offset
			if pwrite {
				off = at
			}
			wrote, err := o.f.Write(ctx, p, off)
			if err != nil && wrote == 0 {
				return fail(errnoOf(err))
			}
			if !pwrite {
				o.offset += int64(wrote)
			}
			return reply{status: wrote}
		})
	case nto.IO_STAT:
		var st nto.IoStat
		decode(msg, &st, size(&st))
		s.tracef("stat format=%d", st.Zero)
		s.start(m.RcvID, func(ctx context.Context) reply { return s.stat(ctx, st.Zero) })
	case nto.IO_LSEEK:
		var l nto.IoLseek
		if !decode(msg, &l, size(&l)) {
			m.RcvID.Error(syscall.EINVAL)
			return
		}
		s.tracef("lseek whence=%d offset=%d", l.Whence, int64(l.Offset))
		s.start(m.RcvID, func(ctx context.Context) reply {
			o.mu.Lock()
			defer o.mu.Unlock()
			var base int64
			switch int(l.Whence) {
			case nto.SEEK_SET:
			case nto.SEEK_CUR:
				base = o.offset
			case nto.SEEK_END:
				info, err := s.h.Stat(ctx)
				if err != nil {
					return fail(errnoOf(err))
				}
				base = info.Size
			default:
				return fail(syscall.EINVAL)
			}
			off := base + int64(l.Offset)
			if off < 0 {
				return fail(syscall.EINVAL)
			}
			o.offset = off
			res := uint64(off)
			return reply{data: asBytes(&res)}
		})
	}
}

// stat answers _IO_STAT with a struct stat in the form the client asked
// for. 64-bit clients ask for _STAT_FORM_T64_2008, which is the layout of
// struct stat on 64-bit QNX 8.0 (sys/stat.h); other forms are refused.
func (s *Server) stat(ctx context.Context, format uint32) reply {
	if format != nto.STAT_FORM_T64_2008 && format != nto.STAT_FORM_UNSET {
		return fail(syscall.ENOTSUP)
	}
	info, err := s.h.Stat(ctx)
	if err != nil {
		return fail(errnoOf(err))
	}
	var st nto.Stat
	st.Ino = 1
	st.Size = info.Size
	st.Uid = int32(info.UID)
	st.Gid = int32(info.GID)
	st.Mode = uint32(info.Mode.Perm())
	if info.Mode&os.ModeCharDevice != 0 {
		st.Mode |= nto.S_IFCHR
	} else {
		st.Mode |= nto.S_IFREG
	}
	st.Nlink = 1
	st.Blksize = 4096
	st.Blocksize = 512
	st.Nblocks = int32((info.Size + 511) / 512)
	st.Blocks = uint64(st.Nblocks)
	sec := info.ModTime.Unix()
	st.Mtime, st.Atime, st.Ctime = sec, sec, sec
	st.X__old_st_mtime, st.X__old_st_atime, st.X__old_st_ctime = uint32(sec), uint32(sec), uint32(sec)
	return reply{data: asBytes(&st)}
}

func cstr(b []byte) string {
	for i, c := range b {
		if c == 0 {
			return string(b[:i])
		}
	}
	return string(b)
}
