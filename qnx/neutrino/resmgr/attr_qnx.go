// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package resmgr

import (
	"context"
	"fmt"
	"os"
	"syscall"
	"time"
	"unsafe"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino"
	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/internal/nto"
)

// An AttrMask says which fields of an Attr a change sets.
type AttrMask uint8

const (
	AttrMode  AttrMask = 1 << iota // chmod(2): Attr.Mode
	AttrOwner                      // chown(2): Attr.UID and Attr.GID
	AttrTimes                      // utime(2), utimensat(2), touch: Attr.Atime and Attr.Mtime
)

// Attr is a change of a path's attributes, as chmod(2), chown(2) and
// utime(2) make it: only the fields that Set names are meaningful.
type Attr struct {
	Set  AttrMask
	Mode os.FileMode // the new permission bits (os.ModePerm)
	// The new owner; -1 leaves one of them as it is, as with chown(2).
	UID, GID int
	// The new times; a zero Time leaves that time as it is
	// (utimensat's UTIME_OMIT). utime(path, NULL) and touch set both to
	// the present time.
	Atime, Mtime time.Time
}

// An AttrSetter is a Handler that keeps what chmod, chown and utime set,
// and reports it in later stats (Info). Without one, the Server accepts
// the three calls and changes nothing, so that the programs that make
// them as a matter of course (touch, cp -p, mv between directories, which
// copies) work; the C framework's defaults accept them too, and keep the
// change in the attribute structure (qnx/tests/neutrino/dirfacts.c, run
// as root). The Server does not check the client's permission; an
// AttrSetter may refuse a change with an error (os.ErrPermission,
// syscall.EPERM, ...).
type AttrSetter interface {
	SetAttr(ctx context.Context, a Attr) error
}

// decodeAttr reads a _IO_CHMOD, _IO_CHOWN, _IO_UTIME or _IO_UTIME64
// message.
func decodeAttr(msg []byte, now time.Time) (Attr, string, bool) {
	var a Attr
	switch *(*uint16)(unsafe.Pointer(&msg[0])) {
	case nto.IO_CHMOD:
		var c nto.IoChmod
		if !decode(msg, &c, size(&c)) {
			return a, "", false
		}
		a.Set, a.Mode = AttrMode, os.FileMode(c.Mode).Perm()
		return a, fmt.Sprintf("chmod mode=%#o", c.Mode), true
	case nto.IO_CHOWN:
		var c nto.IoChown
		if !decode(msg, &c, size(&c)) {
			return a, "", false
		}
		a.Set, a.UID, a.GID = AttrOwner, int(c.Uid), int(c.Gid)
		return a, fmt.Sprintf("chown uid=%d gid=%d", c.Uid, c.Gid), true
	case nto.IO_UTIME, nto.IO_UTIME64:
		// futimens sends _IO_UTIME in the 40-byte form of _io_utime64
		// (dirfacts.c), whose fields overlap those of _io_utime (iomsg.h):
		// the length tells them apart. utime and utimensat of a path send
		// the 16-byte form, with 32-bit seconds.
		var u64 nto.IoUtime64
		if len(msg) < int(size(&u64)) {
			var u nto.IoUtime
			if !decode(msg, &u, size(&u)) {
				return a, "", false
			}
			a.Set = AttrTimes
			if u.Cur_flag != 0 {
				a.Atime, a.Mtime = now, now
			} else {
				a.Atime, a.Mtime = time.Unix(int64(u.Times.X_actime), 0), time.Unix(int64(u.Times.X_modtime), 0)
			}
			return a, fmt.Sprintf("utime now=%v", u.Cur_flag != 0), true
		}
		var u nto.IoUtime64
		if !decode(msg, &u, size(&u)) {
			return a, "", false
		}
		a.Set = AttrTimes
		a.Atime = utime64(u.Atime_s, u.Atime_ns, now)
		a.Mtime = utime64(u.Mtime_s, u.Mtime_ns, now)
		return a, "utime64", true
	}
	return a, "", false
}

// utime64 converts a time of _IO_UTIME64, with utimensat's special
// nanosecond values.
func utime64(s, ns int64, now time.Time) time.Time {
	switch ns {
	case nto.UTIME_NOW:
		return now
	case nto.UTIME_OMIT:
		return time.Time{}
	}
	return time.Unix(s, ns)
}

// setAttr answers a chmod, chown or utime message (msg, through a
// descriptor or combined with a connect message) for the path that
// resolve finds: the Handler keeps the change if it is an AttrSetter;
// otherwise it is accepted and nothing changes.
func (s *Server) setAttr(rcvid neutrino.ReceiveID, msg []byte, resolve func(ctx context.Context) (Handler, uint64, error), inPath string) {
	a, what, ok := decodeAttr(msg, time.Now())
	if !ok {
		rcvid.Error(syscall.EINVAL)
		return
	}
	s.start(rcvid, func(ctx context.Context) reply {
		h, _, err := resolve(ctx)
		if err != nil {
			s.tracef("%s%s: %s", what, inPath, errName(err))
			return fail(errnoOf(err))
		}
		as, keeps := h.(AttrSetter)
		if !keeps {
			s.tracef("%s%s: ok (accepted, not kept)", what, inPath)
			return reply{}
		}
		if err := as.SetAttr(ctx, a); err != nil {
			s.tracef("%s%s: %s", what, inPath, errName(err))
			return fail(errnoOf(err))
		}
		s.tracef("%s%s: ok", what, inPath)
		return reply{}
	})
}
