// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package resmgr

import (
	"context"
	"encoding/binary"
	"math"
	"os"
	"slices"
	"sync"
	"syscall"
	"unsafe"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino"
	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/internal/nto"
)

// The Server checks a client's permission where the defaults of the C
// framework check it, with the same rules. doc.go lists them. rmfacts.c
// in qnx/tests/neutrino shows the answers of a C server (TestAccess).

// The permission bits a request needs, in the owner position of a mode.
const (
	permR = 0400
	permW = 0200
	permX = 0100
)

// wants returns the permission bits that the access bits of an ioflag
// ask for (_IO_FLAG_RD, _IO_FLAG_WR and _IO_FLAG_EX).
func wants(ioflag uint32) uint32 {
	var w uint32
	if ioflag&nto.IO_FLAG_RD != 0 {
		w |= permR
	}
	if ioflag&nto.IO_FLAG_WR != 0 {
		w |= permW
	}
	if ioflag&nto.IO_FLAG_EX != 0 {
		w |= permX
	}
	return w
}

// A client is the process that sent a request, as the checks see it.
type client struct {
	scoid neutrino.ServerConnectionID
	uid   int // the effective user ID, or the real one for access(2)
	gid   int
	cred  neutrino.Cred
	flags uint32
}

// newClient returns the client of the server connection scoid, which ci
// describes. With realIDs, the checks use its real user and group IDs
// instead of the effective ones, as access(2) asks with O_REALIDS.
func newClient(scoid neutrino.ServerConnectionID, ci neutrino.ClientInfo, realIDs bool) *client {
	c := &client{scoid: scoid, uid: ci.Cred.EUID, gid: ci.Cred.EGID, cred: ci.Cred, flags: ci.Flags}
	if realIDs {
		c.uid, c.gid = ci.Cred.RUID, ci.Cred.RGID
	}
	return c
}

// clientOf is newClient for a client whose information it gets first.
func clientOf(scoid neutrino.ServerConnectionID, realIDs bool) (*client, error) {
	ci, err := scoid.ClientInfo()
	if err != nil {
		return nil, err
	}
	return newClient(scoid, ci, realIDs), nil
}

// mayModify checks that the client of scoid may create, remove or rename
// entries of the directory d. That needs write permission on d, which is
// what _iofunc_create of the C framework checks for a new file. A QNX
// file system answers the same for the other changes (TestDirAccess).
func (s *Server) mayModify(ctx context.Context, d Handler, scoid neutrino.ServerConnectionID) syscall.Errno {
	if !s.checks {
		return 0
	}
	c, err := clientOf(scoid, false)
	if err != nil {
		return errnoOf(err)
	}
	return c.check(ctx, d, permW)
}

// inGroup reports whether gid is the client's group or one of its
// supplementary groups.
func (c *client) inGroup(gid int) bool {
	return c.gid == gid || slices.Contains(c.cred.Groups, gid)
}

// owns reports whether the client may change the attributes of a file
// with info as its owner. Root may.
func (c *client) owns(info Info) bool {
	return c.uid == 0 || c.uid == info.UID
}

// permit checks that the client may access a file or directory with info
// in the ways of want, a combination of permR, permW and permX. It applies
// the rules of iofunc_check_access:
//
//   - A client that failed an ability check of the kernel
//     (_NTO_CI_UNABLE) gets EACCES.
//   - Root passes. Exec is the exception: on a file without any x bit,
//     root gets EACCES too.
//   - Anyone else gets the owner bits of the mode if the file is theirs,
//     else the group bits if the file's group is their group or one of
//     their supplementary groups, else the other bits. If a bit is
//     missing, the result is EACCES. If only exec is missing, the
//     ability iofunc/exec grants it.
func (c *client) permit(info Info, isDir bool, want uint32) syscall.Errno {
	if c.flags&nto.NTO_CI_UNABLE != 0 {
		return syscall.EACCES
	}
	mode := uint32(info.Mode.Perm())
	if c.uid == 0 {
		if want&permX != 0 && !isDir && mode&0111 == 0 {
			return syscall.EACCES
		}
		return 0
	}
	var have uint32
	switch {
	case c.uid == info.UID:
		have = mode & 0700
	case c.inGroup(info.GID):
		have = (mode << 3) & 0700
	default:
		have = (mode << 6) & 0700
	}
	switch {
	case have&want == want:
		return 0
	case (have|permX)&want == want && abilityExec.heldBy(c.scoid):
		return 0
	}
	return syscall.EACCES
}

// check applies permit to the Handler h. If want is only permR and permit
// refuses, the ability iofunc/read grants the access, as _iofunc_open
// allows it.
func (c *client) check(ctx context.Context, h Handler, want uint32) syscall.Errno {
	if want == 0 {
		return 0
	}
	info, err := h.Stat(ctx)
	if err != nil {
		return errnoOf(err)
	}
	_, isDir := h.(DirHandler)
	isDir = isDir || info.Mode&os.ModeDir != 0
	e := c.permit(info, isDir, want)
	if e != 0 && want == permR && abilityRead.heldBy(c.scoid) {
		return 0
	}
	return e
}

// mayChange checks that the client may make the change a to a file with
// info. The rules are those of the C framework's defaults:
//
//   - chmod: the owner and root may, others get EPERM.
//   - utime to the present time: the owner, root and those who may write
//     the file may, others get EACCES. utime to given times: the owner
//     and root may, others get EPERM.
//   - chown: the owner may keep the owner and set the group to their own
//     group or one of their supplementary groups. Any other change needs
//     the ability iofunc/chown, which root holds. Without it the client
//     gets EACCES.
//
// The C framework also lets a client that does not own the file set its
// group to one of the client's groups. The Server requires the owner for
// that too, as POSIX does.
func (c *client) mayChange(a Attr, now bool, info Info, isDir bool) syscall.Errno {
	if a.Set != AttrOwner && c.flags&nto.NTO_CI_UNABLE != 0 {
		return syscall.EACCES
	}
	switch a.Set {
	case AttrMode:
		if !c.owns(info) {
			return syscall.EPERM
		}
	case AttrTimes:
		switch {
		case c.owns(info):
		case !now:
			return syscall.EPERM
		default:
			return c.permit(info, isDir, permW)
		}
	case AttrOwner:
		uid, gid := a.UID, a.GID
		if uid == -1 {
			uid = info.UID
		}
		if gid == -1 {
			gid = info.GID
		}
		if c.uid != info.UID || uid != info.UID || !c.inGroup(gid) {
			if !abilityChown.heldBy(c.scoid) {
				return syscall.EACCES
			}
		}
	}
	return 0
}

// An ability is one of the abilities that the C framework checks with
// iofunc_ability_check (sys/iofunc.h, IOFUNC_ABILITY_*).
type ability struct {
	name string
	once sync.Once
	id   int32
	err  syscall.Errno
}

var (
	abilityChown = &ability{name: "iofunc/chown"}
	abilityRead  = &ability{name: "iofunc/read"}
	abilityExec  = &ability{name: "iofunc/exec"}
	abilityDup   = &ability{name: "iofunc/dup"}
)

// heldBy reports whether the client of scoid holds the ability. Like
// iofunc_ability_check, it asks ConnectClientInfoAble for the range 0 to
// INT_MAX, and the ability is held if the kernel answers with flags 1.
func (a *ability) heldBy(scoid neutrino.ServerConnectionID) bool {
	a.once.Do(func() {
		p, err := nto.CString(a.name)
		if err != nil {
			a.err = syscall.EINVAL
			return
		}
		a.id, a.err = nto.ProcmgrAbilityLookup(p)
	})
	if a.err != 0 {
		return false
	}
	able := nto.ClientAble{Ability: uint32(a.id), Hi: math.MaxInt32}
	if nto.ConnectClientInfoAble(int32(scoid), &able, 1) != 0 {
		return false
	}
	return able.Flags == 1
}

// mayDup decides whether the sender of the _IO_DUP message m may take the
// open that d names. The C framework decides it in the same steps, in its
// dup handler:
//
//  1. A process may dup its own opens. The shell's redirections, dup and
//     dup2 send such messages.
//  2. The loader of a process made by fork or posix_spawn may take the
//     opens of the parent. Its connection has _NTO_CI_LOADER.
//  3. A process may take an open that its owner passed to it with
//     dupfd_register and dupfd. The kernel confirms the handle in the
//     message with ConnectDupFd(_NTO_DUPFD_VERIFY), and the handle is then
//     used up.
//  4. A process with the ability iofunc/dup may take any open. Root holds
//     it.
//
// Anyone else gets EACCES.
func mayDup(m *neutrino.Message, d *nto.IoDup) syscall.Errno {
	if int(d.Info.Pid) == m.Info.PID && neutrino.NodeID(d.Info.Nd) == m.Info.Node {
		return 0
	}
	var ci nto.ClientInfo
	if e := nto.ConnectClientInfo(int32(m.Info.SCOID), unsafe.Pointer(&ci), 0); e != 0 {
		return e
	}
	if ci.Flags&nto.NTO_CI_LOADER != 0 {
		return 0
	}
	if d.Handle != 0 {
		dst := int64(m.Info.PID)
		handle := d.Handle
		info := d.Info
		if nto.ConnectDupFd(nto.NTO_DUPFD_VERIFY, &dst, &handle, nil, &info) == 0 {
			return 0
		}
	}
	if abilityDup.heldBy(m.Info.SCOID) {
		return 0
	}
	return syscall.EACCES
}

// pathconfValues are the answers of the C framework's iofunc_pathconf for
// a server whose attributes have no mount structure. That is the case of
// a server made with the framework's defaults (TestCalls). Other names
// get EINVAL. A value of -1 is an answer without an error: no limit.
var pathconfValues = map[int16]int{
	nto.PC_LINK_MAX:           nto.LINK_MAX,
	nto.PC_NO_TRUNC:           1,
	nto.PC_CHOWN_RESTRICTED:   1,
	nto.PC_ASYNC_IO:           1,
	nto.PC_PRIO_IO:            1,
	nto.PC_SYNC_IO:            0,
	nto.PC_SYMLOOP_MAX:        nto.SYMLOOP_MAX,
	nto.PC_LINK_DIR:           0,
	nto.PC_ALLOC_SIZE_MIN:     -1,
	nto.PC_REC_INCR_XFER_SIZE: -1,
	nto.PC_REC_MAX_XFER_SIZE:  -1,
	nto.PC_REC_MIN_XFER_SIZE:  -1,
	nto.PC_REC_XFER_ALIGN:     -1,
}

// pathconf returns the answer to the _IO_PATHCONF message msg. fpathconf
// and pathconf of the C library take the value from the reply data, as a
// long. They return -1 without an error when the value is -1.
func (s *Server) pathconf(msg []byte) reply {
	var p nto.IoPathconf
	if !decode(msg, &p, size(&p)) {
		return fail(syscall.EINVAL)
	}
	v, ok := pathconfValues[p.Name]
	s.tracef("pathconf name=%d: %d (known: %v)", p.Name, v, ok)
	if !ok {
		return fail(syscall.EINVAL)
	}
	return reply{data: binary.NativeEndian.AppendUint64(nil, uint64(int64(v)))}
}
