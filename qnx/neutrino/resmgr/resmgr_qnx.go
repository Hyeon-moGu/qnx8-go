// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package resmgr

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino"
	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/internal/nto"
)

// Info is what stat(2) and ls -l report for a path.
type Info struct {
	// Mode holds the permission bits and the file type. The file is a
	// character device if os.ModeCharDevice is set, a directory if
	// os.ModeDir is set, and a regular file otherwise. A DirHandler is
	// always reported as a directory.
	Mode    os.FileMode
	Size    int64
	ModTime time.Time
	// UID and GID are the owner and the group. The Server checks the
	// permission of clients against them and the permission bits of Mode
	// ("Permissions" in the package documentation).
	UID int
	GID int
	// Ino is the file serial number, st_ino in stat and d_ino in
	// directory listings. If it is 0, the Server derives one from the path
	// name. The derived number is the same in every stat of the path and
	// in every listing of its directory, unless DirEntry.Ino says
	// otherwise.
	Ino uint64
	// Nlink is the number of links (st_nlink). A value of 0 means 1 for a
	// file and 2 for a directory.
	Nlink int
}

// OpenRequest describes an open(2) of the path.
type OpenRequest struct {
	Read  bool // opened for reading (_IO_FLAG_RD in the connect message's ioflag)
	Write bool // opened for writing (_IO_FLAG_WR)
	// Flags are the other open(2) flags, such as O_APPEND, O_CREAT and
	// O_TRUNC. Outside the access bits, ioflag carries the O_ values of
	// fcntl.h (sys/iomsg.h).
	Flags  int
	Client neutrino.MsgInfo // the process that opens
	// Cred holds the user and group IDs of the process that opens, as
	// ConnectClientInfo reports them. The Server has checked them against
	// the Info of the path already, unless Options.NoAccessCheck is set.
	Cred neutrino.Cred
}

// A Handler serves a path. Open is called for every open of the path and
// returns the File that serves it. An error from Open, such as a
// syscall.Errno or os.ErrPermission, fails the open with that error. Stat
// reports the path's Info for stat and fstat. Both may be called
// concurrently.
type Handler interface {
	Open(ctx context.Context, req *OpenRequest) (File, error)
	Stat(ctx context.Context) (Info, error)
}

// A File serves one open of the path, and every descriptor dup'ed from
// it. The Server tracks the file offset. Read and Write get the offset at
// which the client reads or writes. For a plain read(2), that is the
// current offset, which then advances by the count returned. For
// pread(2), it is the given offset. At the end of the data, Read returns
// 0 with nil or io.EOF. Calls on one File are never concurrent.
//
// On a descriptor with O_APPEND, set at open or with fcntl(F_SETFL), a
// write(2) of more than 0 bytes gets the Size that the Handler's Stat
// reports at that time as its offset, and the current offset then follows
// it. Stat must therefore count what was written before. A pwrite(2) gets
// the given offset with or without O_APPEND. The C framework does the
// same in iofunc_write_verify (TestAppend).
type File interface {
	Read(ctx context.Context, p []byte, off int64) (int, error)
	Write(ctx context.Context, p []byte, off int64) (int, error)
	Close() error
}

// A DirHandler is a Handler that serves a directory. Lookup resolves the
// names below its path, one component at a time. opendir and readdir list
// the directory with ReadDir.
//
// Lookup returns the Handler of the entry name, or an error. The name is a
// single path component, never "." or "..". If there is no such entry,
// the error is os.ErrNotExist or syscall.ENOENT. The Handler that Lookup
// returns may itself be a DirHandler. ReadDir returns the entries without
// "." and "..", which the Server adds.
//
// Open is called for every open of the directory itself. That includes
// opendir and the open that ls and find make before they list the
// directory. Open may return a nil File. A directory cannot be opened for
// writing (EISDIR), and a read(2) of it fails with EISDIR. A QNX file
// system answers the same way. Only the _IO_XTYPE_READDIR reads that
// readdir makes return the entries.
//
// Listings are consistent per pass. The Server calls ReadDir once when a
// descriptor of the directory is first read after an open or a rewind,
// that is a rewinddir or an lseek to 0. It then returns the entries of
// that snapshot, each once, until the end. Entries created or removed
// meanwhile show in the next pass. POSIX leaves this rule open for
// readdir.
//
// The methods may be called concurrently, with each other and with the
// methods of the other Handlers and Files.
type DirHandler interface {
	Handler
	Lookup(ctx context.Context, name string) (Handler, error)
	ReadDir(ctx context.Context) ([]DirEntry, error)
}

// A DirEntry is one entry of a directory listing.
type DirEntry struct {
	Name string
	// Ino is the file serial number (d_ino). If it is 0, the listing
	// shows the number that the Server derives from the path. stat also
	// reports that number when Info.Ino is 0.
	Ino uint64
}

// A Creator is a DirHandler that can create entries. An open with O_CREAT
// of a name that Lookup does not find calls Create, and then Open on the
// Handler it returns. perm holds the permission bits the client asked
// for. Without a Creator, such an open fails with ENOENT. The Server
// first checks that the client may write the directory, and so it does
// before it calls Remove, Mkdir and Rename ("Permissions" in the package
// documentation).
type Creator interface {
	Create(ctx context.Context, name string, perm os.FileMode) (Handler, error)
}

// A Remover is a DirHandler whose entries can be removed with unlink(2)
// and rmdir(2). The Server first checks that the entry exists. An rmdir
// of an entry that is not a directory gets ENOTDIR. An unlink of a
// directory gets EPERM, which is what a QNX file system answers. Without
// a Remover, both get ENOSYS, as from a C resource manager with the
// defaults of the framework. The C library then asks the next server for
// the path, so the caller usually sees ENOENT.
type Remover interface {
	Remove(ctx context.Context, name string) error
}

// A DirMaker is a DirHandler in which mkdir(2) creates directories.
// Without one, mkdir gets ENOSYS (the C framework's default answer).
type DirMaker interface {
	Mkdir(ctx context.Context, name string, perm os.FileMode) error
}

// A Renamer is a DirHandler in which rename(2) renames an entry within
// the directory. newName may exist and is then replaced. A rename between
// two directories gets EXDEV, and mv then copies. A rename in a directory
// without a Renamer gets ENOSYS, the default answer of the C framework.
type Renamer interface {
	Rename(ctx context.Context, oldName, newName string) error
}

// A Devctler is a File that answers devctl(2) commands. The Server itself
// answers DCMD_ALL_GETFLAGS and DCMD_ALL_SETFLAGS, which fcntl(2) sends.
// Every other command calls Devctl. Without a Devctler, the client gets
// ENOTTY, as from a server with the C framework's defaults (TestCalls).
//
// cmd is the command as the client gave it, with its direction bits
// (DEVDIR_TO and DEVDIR_FROM of devctl.h) and its size. data holds as many
// bytes as the client named in the nbytes argument, but no more than its
// buffers hold. If cmd has DEVDIR_TO, data starts with what the client
// sent. Otherwise it holds zeros. If cmd has DEVDIR_FROM, data goes back
// to the client when Devctl returns, so Devctl answers by changing data.
// The int result is the client's dev_info. An error fails the devctl with
// its errno, such as syscall.ENOTTY for a command the File does not know.
type Devctler interface {
	Devctl(ctx context.Context, cmd uint32, data []byte) (int, error)
}

// Options are optional settings of Register and NewServer.
type Options struct {
	// Trace, if not nil, is called with a one-line description of every
	// message and pulse the Server receives, and of the answer to most of
	// them. It may be called from several goroutines at the same time.
	Trace func(string)

	// NoAccessCheck turns off the permission checks of the Server (see
	// "Permissions" in the package documentation). The Handlers then
	// decide alone, with OpenRequest.Cred or with
	// neutrino.ServerConnectionID.ClientInfo. The check of _IO_DUP stays.
	NoAccessCheck bool

	// InheritPriority makes the Server handle each request at the
	// priority of the client thread that sent it, as a C resource manager
	// does by default. The channel is then made without
	// neutrino.ChannelFixedPriority. Each Serve goroutine locks itself to
	// its thread and handles the requests it receives itself, instead of
	// on a new goroutine (see "Priorities" in the package documentation).
	InheritPriority bool
}

// A Server answers the messages of the paths linked to its channel. One
// Server may serve any number of paths (Register, Link), each a file or a
// directory tree.
type Server struct {
	trace   func(string)
	checks  bool // the permission checks are on (not Options.NoAccessCheck)
	inherit bool // Options.InheritPriority
	ch      *neutrino.Channel
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}

	mu         sync.Mutex
	closed     bool
	links      map[uint32]*link // by the handle given to pathmgr_link
	nextHandle uint32
	first      *link // the path of Register, for Path
	binds      map[bindKey]binding
	reqs       map[neutrino.ReceiveID]context.CancelFunc
	// early holds the unblock pulses that arrived before their request
	// was registered in reqs, with the scoid of the client (see pulse).
	early map[neutrino.ReceiveID]neutrino.ServerConnectionID
	wg    sync.WaitGroup

	closeOnce sync.Once
	closeErr  error
}

// A link is one path linked to the Server's channel. The fields are set
// before the link is published in Server.links and not changed after,
// except id, which Server.mu protects.
type link struct {
	path   string
	h      Handler
	dir    bool // h is a DirHandler, registered with PATHMGR_FLAG_DIR
	handle uint32
	id     int32 // the link ID from pathmgr_link, or -1 before it and after removal
}

// A bindKey identifies a client's connection by the scoid and coid of its
// messages.
type bindKey struct {
	scoid neutrino.ServerConnectionID
	coid  neutrino.ConnectionID
}

type binding struct {
	o   *openFile
	pid int // the process that holds the connection
}

// openFile is one open of a path (an OCB in QNX terms).
type openFile struct {
	h   Handler // the path's Handler, for fstat and SEEK_END
	ino uint64  // the inode the Server derives for the path

	// The O_ flags of the open. fcntl may change O_NONBLOCK and O_APPEND.
	// They are not under mu, because fcntl is answered while a request
	// waits.
	flags atomic.Int32

	mu     sync.Mutex // serializes the requests on it and protects the fields below
	f      File       // nil for a directory whose Open returned nil
	dir    *dirList   // the listing state of an open directory, else nil
	read   bool
	write  bool
	offset int64
	closed bool
	refs   int // bindings that refer to it, protected by Server.mu

	// For a Pollable f (poll_qnx.go), done is closed when the file is
	// closed, and kick wakes its watcher. Both are set before the file is
	// bound and do not change. armMu protects arms and watching.
	done     chan struct{}
	kick     chan struct{}
	armMu    sync.Mutex
	arms     map[armKey]arm
	watching bool
}

// maxIO bounds the buffer of a single read request.
const maxIO = 1 << 20

// NewServer creates a Server with no paths, on a new channel made with
// neutrino.ServerFlags. Link adds the paths. Clients that open a path
// block until Serve runs. The channel has neutrino.ChannelFixedPriority,
// unless Options.InheritPriority is set (see "Priorities" in the package
// documentation).
func NewServer(opts *Options) (*Server, error) {
	flags := neutrino.ServerFlags
	if opts != nil && opts.InheritPriority {
		flags &^= neutrino.ChannelFixedPriority
	}
	ch, err := neutrino.NewChannel(flags)
	if err != nil {
		return nil, err
	}
	// Serve may run on several goroutines, so a client's state must be
	// dropped before its scoid can be reused (see
	// neutrino.Channel.SetManualDetach).
	ch.SetManualDetach(true)
	s := &Server{
		ch:     ch,
		done:   make(chan struct{}),
		links:  make(map[uint32]*link),
		binds:  make(map[bindKey]binding),
		reqs:   make(map[neutrino.ReceiveID]context.CancelFunc),
		early:  make(map[neutrino.ReceiveID]neutrino.ServerConnectionID),
		checks: true,
	}
	if opts != nil {
		s.trace = opts.Trace
		s.checks = !opts.NoAccessCheck
		s.inherit = opts.InheritPriority
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	return s, nil
}

// Register registers path, for example "/dev/example", for h on a new
// Server. It is NewServer followed by Link.
func Register(path string, h Handler, opts *Options) (*Server, error) {
	s, err := NewServer(opts)
	if err != nil {
		return nil, err
	}
	if _, err := s.Link(path, h); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// Link registers path for h on the Server's channel with this call:
//
//	pathmgr_link(path, ND_LOCAL_NODE, 0, chid, handle, _FTYPE_ANY, flags)
//
// The handle numbers the paths of the Server. The process manager puts it
// into every connect message for the path (facts.c, "pathmgr-handle").
// The flags are PATHMGR_FLAG_SELF, plus PATHMGR_FLAG_DIR if h is a
// DirHandler, so that names below the path reach the Server too. Link
// returns a function that removes the path, and Close removes every path.
// Removing a path does not close the files opened through it.
func (s *Server) Link(path string, h Handler) (unlink func() error, err error) {
	p, err := nto.CString(path)
	if err != nil {
		return nil, err
	}
	_, isDir := h.(DirHandler)
	flags := uint32(nto.PATHMGR_FLAG_SELF)
	if isDir {
		flags |= nto.PATHMGR_FLAG_DIR
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, &os.PathError{Op: "link", Path: path, Err: os.ErrClosed}
	}
	l := &link{path: path, h: h, dir: isDir, handle: s.nextHandle, id: -1}
	s.nextHandle++
	// Published before pathmgr_link, because a client may connect as soon
	// as the path exists.
	s.links[l.handle] = l
	s.mu.Unlock()
	id, e := nto.PathmgrLink(p, nto.ND_LOCAL_NODE, 0, int32(s.ch.ID()), l.handle, nto.FTYPE_ANY, flags)
	s.mu.Lock()
	if e != 0 {
		delete(s.links, l.handle)
		s.mu.Unlock()
		return nil, &os.PathError{Op: "pathmgr_link", Path: path, Err: e}
	}
	if s.links[l.handle] != l {
		// Close ran meanwhile and dropped the link before its ID was known.
		s.mu.Unlock()
		nto.Close(id)
		return nil, &os.PathError{Op: "link", Path: path, Err: os.ErrClosed}
	}
	l.id = id
	if s.first == nil {
		s.first = l
	}
	s.mu.Unlock()
	return func() error { return s.unlink(l) }, nil
}

// unlink removes the path of l once. Later calls return nil.
func (s *Server) unlink(l *link) error {
	s.mu.Lock()
	if s.links[l.handle] != l {
		s.mu.Unlock()
		return nil
	}
	delete(s.links, l.handle)
	id := l.id
	l.id = -1
	s.mu.Unlock()
	if e := nto.Close(id); e != 0 {
		return &os.PathError{Op: "close link", Path: l.path, Err: e}
	}
	return nil
}

// Path returns the path given to Register, or the first one linked.
func (s *Server) Path() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.first == nil {
		return ""
	}
	return s.first.path
}

// Close removes every path. It then cancels the requests in progress and
// waits for their replies, while new requests get EBADF. Next it destroys
// the channel, which ends Serve and releases every client still waiting
// with ESRCH. Last, it closes the Files still open.
func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		defer close(s.done)
		s.mu.Lock()
		s.closed = true
		var ids []*link
		for h, l := range s.links {
			delete(s.links, h)
			if l.id >= 0 {
				ids = append(ids, &link{path: l.path, id: l.id})
				l.id = -1
			}
		}
		s.mu.Unlock()
		for _, l := range ids {
			if e := nto.Close(l.id); e != 0 && s.closeErr == nil {
				s.closeErr = &os.PathError{Op: "close link", Path: l.path, Err: e}
			}
		}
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
// Close has finished. It may be called on several goroutines at the same
// time, like the threads of a C server's pool. Each of them receives on
// the Server's channel, and each blocked receive holds an OS thread.
// However many goroutines receive, every request is handled on a separate
// goroutine, so one slow request does not hold up the others. More
// receiving goroutines only shorten the time a request waits to be
// received while the others are busy taking requests in.
//
// A Handler can rely on two things, with any number of Serve goroutines.
// The requests on one open file are handled one at a time. The open file
// is one File, shared by all descriptors that dup made from it. The
// requests that a client thread sends are handled in the order it sends
// them, because it waits for each reply. Nothing else is ordered. The
// methods of Handlers, DirHandlers and different Files run concurrently.
//
// With Options.InheritPriority, Serve locks its goroutine to the thread
// and handles every request it receives itself, at the priority the
// thread takes from the client. A request that waits then holds up that
// Serve goroutine. Before Serve returns, it gives the thread back the
// priority it had when Serve started.
func (s *Server) Serve() error {
	if s.inherit {
		runtime.LockOSThread()
		var p nto.SchedParam
		if _, e := nto.SchedGet(0, 0, &p); e == 0 {
			defer func() {
				// A thread whose priority cannot be restored stays locked.
				// It then ends with its goroutine.
				if nto.SchedSet(0, 0, nto.SCHED_NOCHANGE, &p) == 0 {
					runtime.UnlockOSThread()
				}
			}()
		}
	}
	// The buffer holds a connect message with a path longer than PATH_MAX.
	// Longer data, such as that of a large write, is read with MsgRead.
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
		if h := receiveHook.Load(); h != nil {
			(*h)(buf[:n])
		}
		s.dispatch(&m, buf[:n])
	}
}

// receiveHook, if set, is called by Serve with each message between its
// receive and its dispatch. Tests use it to hold a request there.
var receiveHook atomic.Pointer[func(msg []byte)]

func (s *Server) tracef(format string, args ...any) {
	if s.trace != nil {
		s.trace(fmt.Sprintf(format, args...))
	}
}

func (s *Server) pulse(p neutrino.Pulse) {
	switch p.Code {
	case neutrino.PulseDisconnect:
		// The client process has no connection to the Server left,
		// because it closed them or it ended. Its state is dropped before
		// the scoid is detached (see "Clients that go away" in package
		// neutrino).
		s.tracef("pulse disconnect scoid=%#x", p.SCOID)
		s.mu.Lock()
		var opens []*openFile
		dropped := make(map[bindKey]*openFile)
		for k, b := range s.binds {
			if k.scoid == p.SCOID {
				delete(s.binds, k)
				dropped[k] = b.o
				if b.o.refs--; b.o.refs == 0 {
					opens = append(opens, b.o)
				}
			}
		}
		for id, scoid := range s.early {
			if scoid == p.SCOID {
				delete(s.early, id)
			}
		}
		closed := s.closed
		for k, o := range dropped {
			// Its arms hold rcvids of the client, so drop them while the
			// scoid is still allocated.
			o.disarm(k, 0)
		}
		if !closed {
			// A request may still hold the file. Close it on a separate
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
		p.SCOID.Detach()
		if closed {
			for _, o := range opens {
				s.closeFile(o)
			}
		}
	case neutrino.PulseUnblock:
		// A client waiting for a reply was interrupted. It stays blocked
		// until it is answered, so cancel its request to make the answer
		// come soon. The pulse may be older than the reply to that
		// request, and the rcvid may already be that of the client's next
		// request. Only a message whose client still asks to be unblocked
		// (_NTO_MI_UNBLOCK_REQ) is cancelled.
		//
		// With several Serve goroutines the pulse may also be early. The
		// goroutine that received the request may not have registered it
		// yet (TestUnblockRace). The pulse is then kept in early, and
		// start cancels the request when it registers.
		rcvid := neutrino.ReceiveID(p.Value)
		var info neutrino.MsgInfo
		asks := rcvid.Info(&info) == nil && info.UnblockRequested()
		var cancel context.CancelFunc
		kept := false
		if asks {
			s.mu.Lock()
			cancel = s.reqs[rcvid]
			if cancel == nil && !s.closed {
				s.early[rcvid] = info.SCOID
				kept = true
			}
			s.mu.Unlock()
		}
		s.tracef("pulse unblock rcvid=%#x (request in progress: %v, kept for a request not yet registered: %v)", rcvid, cancel != nil, kept)
		if cancel != nil {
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
	if o.done != nil {
		close(o.done) // ends waiting reads and writes, and the watcher
	}
	if o.f == nil {
		return nil
	}
	return o.f.Close()
}

// bind makes o the open file of the client's connection key. It replaces
// the open file the key had, and closes that file if this was its last
// reference.
func (s *Server) bind(key bindKey, pid int, o *openFile) {
	s.mu.Lock()
	old, had := s.binds[key]
	s.binds[key] = binding{o, pid}
	var drop *openFile
	if had {
		old.o.disarm(key, 0)
		if old.o.refs--; old.o.refs == 0 {
			drop = old.o
		}
	}
	s.mu.Unlock()
	if drop != nil {
		s.closeFile(drop)
	}
}

// unbind undoes bind(key, _, o) when the open's reply could not be sent.
// This happens when the client has gone, or has detached the connection
// while it waited.
func (s *Server) unbind(key bindKey, o *openFile) {
	s.mu.Lock()
	last := false
	if b, ok := s.binds[key]; ok && b.o == o {
		delete(s.binds, key)
		o.disarm(key, 0)
		o.refs--
		last = o.refs == 0
	}
	s.mu.Unlock()
	if last {
		s.closeFile(o)
	}
}

// start registers a request so that an unblock pulse can cancel it, and
// runs fn on a new goroutine. With Options.InheritPriority, it runs fn on
// the calling goroutine instead. The result of fn is the reply. start
// must be called from a receive loop.
func (s *Server) start(rcvid neutrino.ReceiveID, fn func(ctx context.Context) reply) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		rcvid.Error(syscall.EBADF)
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.reqs[rcvid] = cancel
	_, early := s.early[rcvid]
	delete(s.early, rcvid)
	s.wg.Add(1)
	s.mu.Unlock()
	if early {
		// An unblock pulse for this rcvid came before the request was
		// registered. It may also be left from a message that was
		// answered without start, so ask the kernel whether the client of
		// this message wants to be unblocked.
		var info neutrino.MsgInfo
		if rcvid.Info(&info) == nil && info.UnblockRequested() {
			s.tracef("request rcvid=%#x cancelled by its earlier unblock pulse", rcvid)
			cancel()
		}
	}
	run := func() {
		defer s.wg.Done()
		r := fn(ctx)
		s.mu.Lock()
		delete(s.reqs, rcvid)
		s.mu.Unlock()
		cancel()
		if err := r.send(rcvid); err != nil && r.undo != nil {
			r.undo()
		}
	}
	if s.inherit {
		run()
		return
	}
	go run()
}

// reply is the answer to a request, either an error or a status and data.
// If undo is not nil, it is called when the reply cannot be sent.
type reply struct {
	errno  syscall.Errno
	status int
	data   []byte
	undo   func()
}

func (r reply) send(rcvid neutrino.ReceiveID) error {
	if r.errno != 0 {
		return rcvid.Error(r.errno)
	}
	return rcvid.Reply(r.status, r.data)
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
// bytes long. It reports whether b was long enough.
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
			b.o.disarm(key, 0) // the descriptor's arms go with it, without an event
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
	case nto.IO_READ, nto.IO_WRITE, nto.IO_STAT, nto.IO_LSEEK, nto.IO_NOTIFY,
		nto.IO_CHMOD, nto.IO_CHOWN, nto.IO_UTIME, nto.IO_UTIME64, nto.IO_PATHCONF:
		s.mu.Lock()
		b, ok := s.binds[key]
		s.mu.Unlock()
		if !ok {
			s.tracef("message %#x on unknown coid=%#x: EBADF", t, m.Info.COID)
			rcvid.Error(syscall.EBADF)
			return
		}
		switch t {
		case nto.IO_NOTIFY:
			s.notify(m, msg, b.o, key)
		case nto.IO_CHMOD, nto.IO_CHOWN, nto.IO_UTIME, nto.IO_UTIME64:
			o := b.o
			s.setAttr(m, msg, func(ctx context.Context) (Handler, uint64, error) { return o.h, o.ino, nil }, "")
		case nto.IO_PATHCONF:
			s.pathconf(msg).send(m.RcvID)
		default:
			s.ioMsg(m, msg, t, b.o)
		}
	case nto.IO_DEVCTL:
		s.devctl(m, msg, key)
	default:
		s.tracef("message type %#x: ENOSYS", t)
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
	s.tracef("dup pid=%d coid=%#x onto pid=%d coid=%#x handle=%#x", d.Info.Pid, d.Info.Coid, m.Info.PID, m.Info.COID, d.Handle)
	s.mu.Lock()
	b, ok := s.binds[src]
	s.mu.Unlock()
	if !ok || b.pid != int(d.Info.Pid) {
		m.RcvID.Error(syscall.EBADF)
		return
	}
	// The sender must be entitled to the open (mayDup). The check makes
	// kernel calls, so it runs without the lock, and the binding is looked
	// up again after it.
	if e := mayDup(m, &d); e != 0 {
		s.tracef("dup pid=%d coid=%#x onto pid=%d: %s", d.Info.Pid, d.Info.Coid, m.Info.PID, errName(e))
		m.RcvID.Error(e)
		return
	}
	s.mu.Lock()
	if b, ok = s.binds[src]; !ok || b.pid != int(d.Info.Pid) {
		s.mu.Unlock()
		m.RcvID.Error(syscall.EBADF)
		return
	}
	var drop *openFile
	old, had := s.binds[dst]
	if had {
		old.o.disarm(dst, 0) // a descriptor dup'ed onto starts without arms
	}
	if had && old.o != b.o {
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
		n := min(int(r.Nbytes), maxIO)
		if o.dir != nil || xtype == nto.IO_XTYPE_READDIR {
			s.tracef("read nbytes=%d xtype=%d", r.Nbytes, xtype)
			s.start(m.RcvID, func(ctx context.Context) reply { return s.readDir(ctx, o, xtype, n) })
			return
		}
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
		s.tracef("read nbytes=%d xtype=%d", r.Nbytes, xtype)
		s.start(m.RcvID, func(ctx context.Context) reply {
			p := make([]byte, n)
			for {
				o.mu.Lock()
				if o.closed || !o.read {
					o.mu.Unlock()
					return fail(syscall.EBADF)
				}
				// For a Pollable file, the channel is taken before the
				// read, so a change after the read closes it.
				var ch <-chan struct{}
				pf, pollable := o.f.(Pollable)
				if pollable {
					_, ch = pf.Poll()
				}
				off := o.offset
				if pread {
					off = at
				}
				got, err := o.f.Read(ctx, p, off)
				if pollable && got == 0 && errors.Is(err, syscall.EAGAIN) {
					if e := o.waitLocked(ctx, ch); e != 0 {
						return fail(e)
					}
					continue
				}
				defer o.mu.Unlock()
				if err != nil && err != io.EOF && got == 0 {
					return fail(errnoOf(err))
				}
				if !pread {
					o.offset += int64(got)
				}
				return reply{status: got, data: p[:got]}
			}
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
			// The data follows the header in the client's message.
			// MsgRead copies it from there, however much of it fitted in
			// the receive buffer.
			p := make([]byte, n)
			if got, err := rcvid.Read(p, dataAt); err != nil || got != n {
				return fail(syscall.EFAULT)
			}
			for {
				o.mu.Lock()
				if o.closed || !o.write {
					o.mu.Unlock()
					return fail(syscall.EBADF)
				}
				var ch <-chan struct{}
				pf, pollable := o.f.(Pollable)
				if pollable {
					_, ch = pf.Poll()
				}
				off := o.offset
				switch {
				case pwrite:
					off = at
				case n > 0 && o.flags.Load()&nto.O_APPEND != 0:
					// With O_APPEND every write goes to the end of the
					// file. iofunc_write_verify of the C framework does
					// the same. It sets the offset of the open to the
					// size in the attributes for a write of more than 0
					// bytes that is not a pwrite.
					info, err := o.h.Stat(ctx)
					if err != nil {
						o.mu.Unlock()
						return fail(errnoOf(err))
					}
					off = info.Size
				}
				wrote, err := o.f.Write(ctx, p, off)
				if pollable && wrote == 0 && n > 0 && errors.Is(err, syscall.EAGAIN) {
					if e := o.waitLocked(ctx, ch); e != 0 {
						return fail(e)
					}
					continue
				}
				defer o.mu.Unlock()
				if err != nil && wrote == 0 {
					return fail(errnoOf(err))
				}
				if !pwrite {
					o.offset = off + int64(wrote)
				}
				return reply{status: wrote}
			}
		})
	case nto.IO_STAT:
		var st nto.IoStat
		decode(msg, &st, size(&st))
		s.tracef("stat format=%d", st.Zero)
		s.start(m.RcvID, func(ctx context.Context) reply { return s.stat(ctx, o.h, o.ino, st.Zero) })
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
			if o.dir != nil {
				return o.dir.seek(int(l.Whence), int64(l.Offset))
			}
			var base int64
			switch int(l.Whence) {
			case nto.SEEK_SET:
			case nto.SEEK_CUR:
				base = o.offset
			case nto.SEEK_END:
				info, err := o.h.Stat(ctx)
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
// struct stat on 64-bit QNX 8.0 (sys/stat.h). Other forms are refused.
// ino is the inode the Server derived for the path.
func (s *Server) stat(ctx context.Context, h Handler, ino uint64, format uint32) reply {
	if format != nto.STAT_FORM_T64_2008 && format != nto.STAT_FORM_UNSET {
		return fail(syscall.ENOTSUP)
	}
	info, err := h.Stat(ctx)
	if err != nil {
		return fail(errnoOf(err))
	}
	_, isDir := h.(DirHandler)
	isDir = isDir || info.Mode&os.ModeDir != 0
	var st nto.Stat
	st.Ino = ino
	if info.Ino != 0 {
		st.Ino = info.Ino
	}
	st.Size = info.Size
	st.Uid = int32(info.UID)
	st.Gid = int32(info.GID)
	st.Mode = uint32(info.Mode.Perm())
	switch {
	case isDir:
		st.Mode |= nto.S_IFDIR
	case info.Mode&os.ModeCharDevice != 0:
		st.Mode |= nto.S_IFCHR
	default:
		st.Mode |= nto.S_IFREG
	}
	st.Nlink = uint32(info.Nlink)
	if info.Nlink <= 0 {
		st.Nlink = 1
		if isDir {
			st.Nlink = 2
		}
	}
	// The preferred I/O size is one page. The size is counted in blocks of
	// 512 bytes, the traditional unit of st_blocks.
	st.Blksize = 4096
	st.Blocksize = 512
	st.Nblocks = int32((info.Size + 511) / 512)
	st.Blocks = uint64(st.Nblocks)
	sec := info.ModTime.Unix()
	st.Mtime, st.Atime, st.Ctime = sec, sec, sec
	st.X__old_st_mtime, st.X__old_st_atime, st.X__old_st_ctime = uint32(sec), uint32(sec), uint32(sec)
	return reply{data: asBytes(&st)}
}

// inode derives the inode of the path rel below l. It is the FNV-1a hash
// of the full path name, and never 0.
func (l *link) inode(rel string) uint64 {
	h := fnv.New64a()
	h.Write([]byte(l.path))
	if rel != "" {
		h.Write([]byte{'/'})
		h.Write([]byte(rel))
	}
	if v := h.Sum64(); v != 0 {
		return v
	}
	return 1
}

func cstr(b []byte) string {
	for i, c := range b {
		if c == 0 {
			return string(b[:i])
		}
	}
	return string(b)
}
