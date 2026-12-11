// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package slog2

import (
	"errors"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/internal/nto"
)

// Severity is the severity of a message, from Shutdown, the most severe,
// to Debug2 (SLOG2_SHUTDOWN to SLOG2_DEBUG2 in sys/slog2.h).
type Severity uint8

const (
	Shutdown Severity = nto.SLOG2_SHUTDOWN
	Critical Severity = nto.SLOG2_CRITICAL
	Error    Severity = nto.SLOG2_ERROR
	Warning  Severity = nto.SLOG2_WARNING
	Notice   Severity = nto.SLOG2_NOTICE
	Info     Severity = nto.SLOG2_INFO
	Debug1   Severity = nto.SLOG2_DEBUG1
	Debug2   Severity = nto.SLOG2_DEBUG2
)

var severityNames = [...]string{"SHUTDOWN", "CRITICAL", "ERROR", "WARNING", "NOTICE", "INFO", "DEBUG1", "DEBUG2"}

// String returns the name of the severity without the prefix SLOG2_, as
// in INFO.
func (s Severity) String() string {
	if int(s) < len(severityNames) {
		return severityNames[s]
	}
	return "Severity(" + strconv.Itoa(int(s)) + ")"
}

// MaxBuffers is the number of buffers a buffer set may have at most
// (SLOG2_MAX_BUFFERS).
const MaxBuffers = nto.SLOG2_MAX_BUFFERS

// BufferConfig describes one buffer of a buffer set.
type BufferConfig struct {
	Name  string // the name of the buffer, which slog2info shows on each line
	Pages int    // the size of the buffer in 4 KB pages
}

// ErrClosed is returned by the methods of a BufferSet and of its buffers
// after Close.
var ErrClosed = errors.New("slog2: buffer set closed")

// A BufferSet is a registered slog2 buffer set. Its methods and those of
// its buffers are safe for concurrent use.
type BufferSet struct {
	// mu is held for reading by every call that uses a handle, and for
	// writing by Close, after which the handles are invalid.
	mu        sync.RWMutex
	closed    bool
	verbosity atomic.Uint32
	buffers   []*Buffer
	// cfg and the strings it points to stay referenced for as long as the
	// buffer set exists. The header does not say whether slog2 keeps the
	// pointers.
	cfg *nto.Slog2BufferSetConfig
}

// A Buffer is one buffer of a BufferSet.
type Buffer struct {
	set    *BufferSet
	handle uintptr // slog2_buffer_t
}

// registry is held while a buffer set is registered and while the last
// open one is closed. open counts the buffer sets registered and not
// closed.
var (
	registry sync.Mutex
	open     int
)

func errnoErr(op string, e syscall.Errno) error {
	return os.NewSyscallError(op, e)
}

// Register registers a buffer set (slog2_register). name is the name of
// the buffer set, which slog2info shows on every line and selects with
// -b. The buffer set keeps messages of severity verbosity and more severe
// ones. It has the buffers given, 1 to MaxBuffers.
//
// slogger2 replaces some characters of the names with '_': '-', ' ' and
// '/' in the name of the set, ' ' in the name of a buffer. slog2info shows
// and selects the names in that form, and the shared memory object of the
// set is /dev/shmem/slogger2/NAME.PID with that NAME (TestNames).
//
// A name or a buffer name that contains a NUL byte, a number of buffers
// outside 1 to MaxBuffers, a size outside 1 to math.MaxInt32 pages and a
// verbosity above Debug2 fail with EINVAL. Errors wrap a syscall.Errno.
func Register(name string, verbosity Severity, buffers ...BufferConfig) (*BufferSet, error) {
	if len(buffers) < 1 || len(buffers) > MaxBuffers || verbosity > Debug2 {
		return nil, errnoErr("slog2_register", syscall.EINVAL)
	}
	cfg := new(nto.Slog2BufferSetConfig)
	cfg.Num_buffers = int32(len(buffers))
	cfg.Verbosity_level = uint8(verbosity)
	p, err := nto.CString(name)
	if err != nil {
		return nil, errnoErr("slog2_register", syscall.EINVAL)
	}
	cfg.Buffer_set_name = (*int8)(unsafe.Pointer(p))
	for i, b := range buffers {
		p, err := nto.CString(b.Name)
		if err != nil || b.Pages < 1 || b.Pages > math.MaxInt32 {
			return nil, errnoErr("slog2_register", syscall.EINVAL)
		}
		cfg.Buffer_config[i].Buffer_name = (*int8)(unsafe.Pointer(p))
		cfg.Buffer_config[i].Num_pages = int32(b.Pages)
	}
	var handles [MaxBuffers]uintptr
	registry.Lock()
	defer registry.Unlock()
	if e := nto.Slog2Register(cfg, &handles[0], 0); e != 0 {
		return nil, errnoErr("slog2_register", e)
	}
	open++
	s := &BufferSet{cfg: cfg}
	s.verbosity.Store(uint32(verbosity))
	for i := range buffers {
		s.buffers = append(s.buffers, &Buffer{set: s, handle: handles[i]})
	}
	return s, nil
}

// Buffer returns buffer i of the set, in the order given to Register.
func (s *BufferSet) Buffer(i int) *Buffer {
	return s.buffers[i]
}

// Verbosity returns the verbosity of the buffer set.
func (s *BufferSet) Verbosity() Severity {
	return Severity(s.verbosity.Load())
}

// SetVerbosity sets the verbosity of the buffer set
// (slog2_set_verbosity). From then on the set keeps messages of severity
// v and more severe ones.
func (s *BufferSet) SetVerbosity(v Severity) error {
	if v > Debug2 {
		return errnoErr("slog2_set_verbosity", syscall.EINVAL)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return ErrClosed
	}
	if e := nto.Slog2SetVerbosity(s.buffers[0].handle, uint8(v)); e != 0 {
		return errnoErr("slog2_set_verbosity", e)
	}
	s.verbosity.Store(uint32(v))
	return nil
}

// Close closes the buffer set. Later calls on it and its buffers return
// ErrClosed. The messages stay in the buffers for slog2info.
//
// slog2 has no call that releases one buffer set. When Close closes the
// last open buffer set of the package, it calls slog2_reset, which
// releases everything slog2 holds in the process. That includes buffer
// sets that C code of the process registered itself, so a program with
// such code keeps a BufferSet open. A buffer set registered after the
// reset gets a further shared memory object, NAME.PID..0, which slog2info
// shows as the name of the set (TestClose).
func (s *BufferSet) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	s.closed = true
	s.mu.Unlock()
	registry.Lock()
	defer registry.Unlock()
	open--
	if open > 0 {
		return nil
	}
	// No buffer set is open, so no call uses a handle now, and none can
	// start before registry is released.
	if e := nto.Slog2Reset(); e != 0 {
		return errnoErr("slog2_reset", e)
	}
	return nil
}

// bufPool holds the buffers in which messages are made NUL-terminated.
var bufPool = sync.Pool{New: func() any { b := make([]byte, 0, 1024); return &b }}

func getBuf() *[]byte { return bufPool.Get().(*[]byte) }

func putBuf(b *[]byte) {
	if cap(*b) <= 64<<10 {
		*b = (*b)[:0]
		bufPool.Put(b)
	}
}

// Log writes msg to the buffer with severity sev and code (slog2c). The
// code is a number for the program to choose, which slog2info shows on
// the line. A message less severe than the verbosity of the buffer set is
// dropped without an error. A msg that contains a NUL byte fails with
// EINVAL. Errors wrap a syscall.Errno.
//
// A message keeps at most 511 bytes of text. Of a longer msg, slog2c keeps
// the first 508 bytes followed by "..." and reports success
// (TestLongMessage). A msg may span lines.
func (b *Buffer) Log(sev Severity, code uint16, msg string) error {
	if strings.IndexByte(msg, 0) >= 0 {
		return errnoErr("slog2c", syscall.EINVAL)
	}
	bp := getBuf()
	*bp = append(append((*bp)[:0], msg...), 0)
	err := b.write(sev, code, *bp)
	putBuf(bp)
	return err
}

// write writes the NUL-terminated message cmsg.
func (b *Buffer) write(sev Severity, code uint16, cmsg []byte) error {
	s := b.set
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return ErrClosed
	}
	if uint32(sev) > s.verbosity.Load() {
		return nil // slog2c would drop it
	}
	if e := nto.Slog2c(b.handle, code, uint8(sev), &cmsg[0]); e != 0 {
		return errnoErr("slog2c", e)
	}
	return nil
}
