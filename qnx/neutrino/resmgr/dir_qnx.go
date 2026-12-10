// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package resmgr

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"strings"
	"syscall"
	"unsafe"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino"
	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/internal/nto"
)

// The connect message (_IO_CONNECT) names a path relative to the linked
// one. The path is "" for the link itself and "sub/name" below a
// directory. doc.go describes what QNX 8.0's programs send, as the C
// framework's resource manager sees it (qnx/tests/neutrino/dirfacts.c).

// A node is a resolved path.
type node struct {
	h   Handler
	rel string // the path below the link, "" for the link itself
	ino uint64 // the inode the Server derives for it
}

// splitPath splits a connect message's path into its components and
// drops empty ones and ".". A ".." removes the component before it. This
// is rare because the C library resolves ".." before it sends a path.
func splitPath(p string) []string {
	var comps []string
	for _, c := range strings.Split(p, "/") {
		switch c {
		case "", ".":
		case "..":
			if len(comps) > 0 {
				comps = comps[:len(comps)-1]
			}
		default:
			comps = append(comps, c)
		}
	}
	return comps
}

// walk resolves comps below l with Lookup.
func (s *Server) walk(ctx context.Context, l *link, comps []string) (node, error) {
	n := node{h: l.h}
	for _, name := range comps {
		d, ok := n.h.(DirHandler)
		if !ok {
			return node{}, syscall.ENOTDIR
		}
		h, err := d.Lookup(ctx, name)
		if err != nil {
			return node{}, err
		}
		if h == nil {
			return node{}, syscall.ENOENT
		}
		n.h = h
		if n.rel == "" {
			n.rel = name
		} else {
			n.rel += "/" + name
		}
	}
	n.ino = l.inode(n.rel)
	return n, nil
}

func isNotExist(err error) bool {
	return errors.Is(err, syscall.ENOENT) || errors.Is(err, os.ErrNotExist)
}

func (s *Server) connect(m *neutrino.Message, msg []byte) {
	rcvid := m.RcvID
	var c nto.IoConnect
	hdr := int(unsafe.Offsetof(c.Path))
	if !decode(msg, &c, uintptr(hdr)) {
		rcvid.Error(syscall.EINVAL)
		return
	}
	pathLen := int(c.Path_len)
	if hdr+pathLen > len(msg) {
		// The receive buffer holds a path of up to 2000 bytes, more than
		// PATH_MAX (1024).
		rcvid.Error(syscall.ENAMETOOLONG)
		return
	}
	path := cstr(msg[hdr : hdr+pathLen])
	s.mu.Lock()
	l := s.links[c.Handle]
	s.mu.Unlock()
	if l == nil {
		// A path removed (unlink, Close) after the client resolved it.
		s.tracef("connect subtype=%d handle=%d path=%q: ENOENT (no such link)", c.Subtype, c.Handle, path)
		rcvid.Error(syscall.ENOENT)
		return
	}
	if !l.dir && path != "" {
		// A file has nothing below it.
		s.tracef("connect subtype=%d path=%q: ENOENT", c.Subtype, path)
		rcvid.Error(syscall.ENOENT)
		return
	}
	comps := splitPath(path)
	at := (hdr + pathLen + 7) &^ 7 // where the extra part starts (facts.c, "combine")
	inPath := ""
	if path != "" {
		inPath = " path=" + quote(path)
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
		s.tracef("connect open%s ioflag=%#x (read=%v write=%v) mode=%#o", inPath, c.Ioflag, req.Read, req.Write, c.Mode)
		key := bindKey{m.Info.SCOID, m.Info.COID}
		pid := m.Info.PID
		eflag, mode, ioflag := c.Eflag, c.Mode, c.Ioflag
		s.start(rcvid, func(ctx context.Context) reply { return s.open(ctx, l, comps, req, ioflag, eflag, mode, key, pid) })
	case nto.IO_CONNECT_COMBINE, nto.IO_CONNECT_COMBINE_CLOSE:
		if c.Extra_len == 0 && c.Subtype == nto.IO_CONNECT_COMBINE_CLOSE {
			// An open that is closed immediately, with no I/O message, is
			// an access check. access(2) sends it with the bits it asks
			// for and with O_REALIDS, and eaccess(2) without O_REALIDS.
			// chdir sends it after its stat.
			s.tracef("connect combine-close%s (access check) ioflag=%#x", inPath, c.Ioflag)
			ioflag, scoid := c.Ioflag, m.Info.SCOID
			s.start(rcvid, func(ctx context.Context) reply {
				n, err := s.walk(ctx, l, comps)
				if err != nil {
					return fail(errnoOf(err))
				}
				if want := wants(ioflag); s.checks && want != 0 {
					cl, err := clientOf(scoid, ioflag&nto.O_REALIDS != 0)
					if err != nil {
						return fail(errnoOf(err))
					}
					if e := cl.check(ctx, n.h, want); e != 0 {
						return fail(e)
					}
				}
				return reply{}
			})
			return
		}
		// The I/O message follows the path at the next 8-byte boundary
		// and is extra_len bytes long (facts.c, "combine").
		if at+int(c.Extra_len) > len(msg) || c.Extra_len < 2 {
			rcvid.Error(syscall.EINVAL)
			return
		}
		sub := msg[at : at+int(c.Extra_len)]
		t := *(*uint16)(unsafe.Pointer(&sub[0]))
		if c.Subtype == nto.IO_CONNECT_COMBINE_CLOSE &&
			(t == nto.IO_CHMOD || t == nto.IO_CHOWN || t == nto.IO_UTIME || t == nto.IO_UTIME64) {
			// chmod, chown or utime of a path (dirfacts.c).
			s.setAttr(m, sub, func(ctx context.Context) (Handler, uint64, error) {
				n, err := s.walk(ctx, l, comps)
				return n.h, n.ino, err
			}, inPath)
			return
		}
		if c.Subtype == nto.IO_CONNECT_COMBINE_CLOSE && t == nto.IO_PATHCONF {
			// pathconf(2) of a path.
			r := s.pathconf(sub)
			s.start(rcvid, func(ctx context.Context) reply {
				if _, err := s.walk(ctx, l, comps); err != nil {
					return fail(errnoOf(err))
				}
				return r
			})
			return
		}
		if c.Subtype != nto.IO_CONNECT_COMBINE_CLOSE || t != nto.IO_STAT {
			s.tracef("connect combine subtype=%d%s with message %#x: ENOSYS", c.Subtype, inPath, t)
			rcvid.Error(syscall.ENOSYS)
			return
		}
		var st nto.IoStat
		decode(sub, &st, size(&st))
		s.tracef("connect combine-close%s + stat format=%d", inPath, st.Zero)
		s.start(rcvid, func(ctx context.Context) reply {
			n, err := s.walk(ctx, l, comps)
			if err != nil {
				return fail(errnoOf(err))
			}
			return s.stat(ctx, n.h, n.ino, st.Zero)
		})
	case nto.IO_CONNECT_UNLINK:
		rmdir := c.Mode&nto.S_IFMT == nto.S_IFDIR // rmdir sends S_IFDIR, unlink S_IFLNK (dirfacts.c)
		scoid := m.Info.SCOID
		s.start(rcvid, func(ctx context.Context) reply {
			r := s.remove(ctx, l, comps, rmdir, scoid)
			s.tracef("connect unlink%s rmdir=%v: %s", inPath, rmdir, r.describe())
			return r
		})
	case nto.IO_CONNECT_MKNOD:
		mode, scoid := c.Mode, m.Info.SCOID
		s.start(rcvid, func(ctx context.Context) reply {
			r := s.mkdir(ctx, l, comps, mode, scoid)
			s.tracef("connect mknod%s mode=%#o: %s", inPath, mode, r.describe())
			return r
		})
	case nto.IO_CONNECT_RENAME:
		// The source follows the path like a combined message, as a
		// NUL-terminated path below the same link (dirfacts.c, mv).
		if c.Extra_type != nto.IO_CONNECT_EXTRA_RENAME || at+int(c.Extra_len) > len(msg) {
			s.tracef("connect rename%s extra_type=%d: EINVAL", inPath, c.Extra_type)
			rcvid.Error(syscall.EINVAL)
			return
		}
		from := cstr(msg[at : at+int(c.Extra_len)])
		scoid := m.Info.SCOID
		s.start(rcvid, func(ctx context.Context) reply {
			r := s.rename(ctx, l, splitPath(from), comps, scoid)
			s.tracef("connect rename%s from %s: %s", inPath, quote(from), r.describe())
			return r
		})
	default:
		// readlink, link and mount get ENOSYS. The C framework answers
		// the same when its server sets no handler for them.
		s.tracef("connect subtype=%d%s: ENOSYS", c.Subtype, inPath)
		rcvid.Error(syscall.ENOSYS)
	}
}

func quote(s string) string { return `"` + s + `"` }

// errnoNames are the names the trace uses for the errors connect
// messages get.
var errnoNames = map[syscall.Errno]string{
	syscall.EACCES: "EACCES", syscall.EBADF: "EBADF", syscall.EEXIST: "EEXIST", syscall.EINTR: "EINTR",
	syscall.EINVAL: "EINVAL", syscall.EIO: "EIO", syscall.EISDIR: "EISDIR", syscall.ENOENT: "ENOENT",
	syscall.ENOSYS: "ENOSYS", syscall.ENOTDIR: "ENOTDIR", syscall.ENOTEMPTY: "ENOTEMPTY",
	syscall.EPERM: "EPERM", syscall.EROFS: "EROFS", syscall.EXDEV: "EXDEV",
}

func (r reply) describe() string {
	if r.errno == 0 {
		return "ok"
	}
	if n, ok := errnoNames[r.errno]; ok {
		return n
	}
	return r.errno.Error()
}

// open serves _IO_CONNECT_OPEN. ioflag is that of the message.
func (s *Server) open(ctx context.Context, l *link, comps []string, req *OpenRequest, ioflag uint32, eflag uint8, mode uint32, key bindKey, pid int) reply {
	ci, err := req.Client.SCOID.ClientInfo()
	if err != nil {
		return fail(errnoOf(err))
	}
	req.Cred = ci.Cred
	cl := newClient(req.Client.SCOID, ci, ioflag&nto.O_REALIDS != 0)
	n, err := s.walk(ctx, l, comps)
	if err != nil {
		if !isNotExist(err) || req.Flags&nto.O_CREAT == 0 || len(comps) == 0 {
			return fail(errnoOf(err))
		}
		// O_CREAT of a name that does not exist.
		parent, perr := s.walk(ctx, l, comps[:len(comps)-1])
		if perr != nil {
			return fail(errnoOf(perr))
		}
		cr, ok := parent.h.(Creator)
		if !ok {
			return fail(syscall.ENOENT)
		}
		// A new name needs write permission on its directory, and nothing
		// on the new file, as in _iofunc_create of the C framework.
		if s.checks {
			if e := cl.check(ctx, parent.h, permW); e != 0 {
				return fail(e)
			}
		}
		name := comps[len(comps)-1]
		h, err := cr.Create(ctx, name, os.FileMode(mode).Perm())
		if err != nil {
			return fail(errnoOf(err))
		}
		if h == nil {
			return fail(syscall.EIO)
		}
		n = node{h: h, rel: joinRel(parent.rel, name)}
		n.ino = l.inode(n.rel)
	} else if req.Flags&nto.O_CREAT != 0 && req.Flags&nto.O_EXCL != 0 {
		return fail(syscall.EEXIST)
	} else if s.checks {
		// The access the open asks for, as in _iofunc_open. An open
		// for none, as stat(2) makes, needs no permission.
		if e := cl.check(ctx, n.h, wants(ioflag)); e != 0 {
			return fail(e)
		}
	}
	o := &openFile{h: n.h, ino: n.ino, read: req.Read, write: req.Write, refs: 1}
	o.flags.Store(int32(req.Flags))
	if d, ok := n.h.(DirHandler); ok {
		if req.Write {
			return fail(syscall.EISDIR)
		}
		parentIno := n.ino // the link's parent is not ours, like the ".." of a mount point
		if len(comps) > 0 {
			parentIno = l.inode(parentRel(n.rel))
		}
		o.dir = &dirList{h: d, l: l, rel: n.rel, self: n.ino, parent: parentIno}
	} else if req.Flags&nto.O_DIRECTORY != 0 || eflag&nto.IO_CONNECT_EFLAG_DIR != 0 {
		return fail(syscall.ENOTDIR)
	}
	f, err := n.h.Open(ctx, req)
	if err != nil {
		return fail(errnoOf(err))
	}
	if f == nil && o.dir == nil {
		return fail(syscall.EIO)
	}
	o.f = f
	if _, ok := f.(Pollable); ok {
		o.done = make(chan struct{})
		o.kick = make(chan struct{}, 1)
	}
	s.bind(key, pid, o)
	return reply{undo: func() { s.unbind(key, o) }}
}

func joinRel(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

func parentRel(rel string) string {
	if i := strings.LastIndexByte(rel, '/'); i >= 0 {
		return rel[:i]
	}
	return ""
}

// entry resolves the parent directory of comps and the last component's
// name.
func (s *Server) entry(ctx context.Context, l *link, comps []string) (DirHandler, string, error) {
	if len(comps) == 0 {
		// The path is the link itself, and its directory is not ours.
		return nil, "", syscall.ENOSYS
	}
	parent, err := s.walk(ctx, l, comps[:len(comps)-1])
	if err != nil {
		return nil, "", err
	}
	d, ok := parent.h.(DirHandler)
	if !ok {
		return nil, "", syscall.ENOTDIR
	}
	return d, comps[len(comps)-1], nil
}

// remove serves unlink(2) and rmdir(2) for the client of scoid.
func (s *Server) remove(ctx context.Context, l *link, comps []string, rmdir bool, scoid neutrino.ServerConnectionID) reply {
	d, name, err := s.entry(ctx, l, comps)
	if err != nil {
		return fail(errnoOf(err))
	}
	rm, ok := d.(Remover)
	if !ok {
		return fail(syscall.ENOSYS)
	}
	if e := s.mayModify(ctx, d, scoid); e != 0 {
		return fail(e)
	}
	h, err := d.Lookup(ctx, name)
	if err == nil && h == nil {
		err = syscall.ENOENT
	}
	if err != nil {
		return fail(errnoOf(err))
	}
	_, isDir := h.(DirHandler)
	switch {
	case rmdir && !isDir:
		return fail(syscall.ENOTDIR)
	case !rmdir && isDir:
		return fail(syscall.EPERM)
	}
	if err := rm.Remove(ctx, name); err != nil {
		return fail(errnoOf(err))
	}
	return reply{}
}

// mkdir serves mknod(2) with S_IFDIR, which mkdir(2) sends, for the
// client of scoid.
func (s *Server) mkdir(ctx context.Context, l *link, comps []string, mode uint32, scoid neutrino.ServerConnectionID) reply {
	if mode&nto.S_IFMT != nto.S_IFDIR {
		return fail(syscall.ENOSYS)
	}
	d, name, err := s.entry(ctx, l, comps)
	if err != nil {
		return fail(errnoOf(err))
	}
	mk, ok := d.(DirMaker)
	if !ok {
		return fail(syscall.ENOSYS)
	}
	if e := s.mayModify(ctx, d, scoid); e != 0 {
		return fail(e)
	}
	if h, err := d.Lookup(ctx, name); err == nil && h != nil {
		return fail(syscall.EEXIST)
	}
	if err := mk.Mkdir(ctx, name, os.FileMode(mode).Perm()); err != nil {
		return fail(errnoOf(err))
	}
	return reply{}
}

// rename serves rename(2) within one directory for the client of scoid.
func (s *Server) rename(ctx context.Context, l *link, from, to []string, scoid neutrino.ServerConnectionID) reply {
	d, newName, err := s.entry(ctx, l, to)
	if err != nil {
		return fail(errnoOf(err))
	}
	if len(from) == 0 || strings.Join(from[:len(from)-1], "/") != strings.Join(to[:len(to)-1], "/") {
		return fail(syscall.EXDEV)
	}
	rn, ok := d.(Renamer)
	if !ok {
		return fail(syscall.ENOSYS)
	}
	if e := s.mayModify(ctx, d, scoid); e != 0 {
		return fail(e)
	}
	oldName := from[len(from)-1]
	if h, err := d.Lookup(ctx, oldName); err != nil || h == nil {
		return fail(syscall.ENOENT)
	}
	if err := rn.Rename(ctx, oldName, newName); err != nil {
		return fail(errnoOf(err))
	}
	return reply{}
}

// dirList is the listing state of an open directory. openFile.mu
// protects it.
type dirList struct {
	h      DirHandler
	l      *link
	rel    string
	self   uint64     // the inode of "."
	parent uint64     // the inode of ".."
	ents   []DirEntry // the snapshot of this pass, nil before the first read
	pos    int        // the index of the next entry in ents
}

// direntSize is the size of the record for a name. The record is a
// struct dirent with the name and its NUL, rounded up to 8 bytes. A qnx6
// file system and the C framework's examples make records the same way
// (dirfacts.c).
func direntSize(name string) int {
	return (nto.DIRENT_NAME_OFF + len(name) + 1 + 7) &^ 7
}

// validName reports whether a name from ReadDir can be listed.
func validName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\x00")
}

// readDir answers a read of an open directory. A read of type
// _IO_XTYPE_READDIR returns the next struct dirent records that fit in n
// bytes, and 0 at the end. On an open file, _IO_XTYPE_READDIR gets
// ENOTDIR. On a directory, other reads get EISDIR.
func (s *Server) readDir(ctx context.Context, o *openFile, xtype uint32, n int) reply {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed || !o.read {
		return fail(syscall.EBADF)
	}
	d := o.dir
	switch {
	case d == nil:
		return fail(syscall.ENOTDIR)
	case xtype != nto.IO_XTYPE_READDIR:
		return fail(syscall.EISDIR)
	}
	if d.ents == nil {
		list, err := d.h.ReadDir(ctx)
		if err != nil {
			return fail(errnoOf(err))
		}
		ents := make([]DirEntry, 0, len(list)+2)
		ents = append(ents, DirEntry{".", d.self}, DirEntry{"..", d.parent})
		for _, e := range list {
			if !validName(e.Name) {
				continue
			}
			if e.Ino == 0 {
				e.Ino = d.l.inode(joinRel(d.rel, e.Name))
			}
			ents = append(ents, e)
		}
		d.ents = ents
	}
	var b []byte
	for d.pos < len(d.ents) {
		e := d.ents[d.pos]
		size := direntSize(e.Name)
		if len(b)+size > n {
			break
		}
		var rec nto.Dirent
		rec.Ino = e.Ino
		rec.Offset = int64(d.pos + 1) // where the next entry starts, for seekdir
		rec.Reclen = int16(size)
		rec.Namelen = int16(len(e.Name))
		at := len(b)
		b = append(b, make([]byte, size)...)
		copy(b[at:], asBytes(&rec)[:nto.DIRENT_NAME_OFF])
		copy(b[at+nto.DIRENT_NAME_OFF:], e.Name)
		d.pos++
	}
	if len(b) == 0 && d.pos < len(d.ents) {
		return fail(syscall.EINVAL) // n cannot hold the next entry
	}
	return reply{status: len(b), data: b}
}

// seek answers lseek on an open directory. SEEK_SET moves to an offset
// that a record gave (seekdir). SEEK_SET to 0 (rewinddir) starts a new
// pass with a new snapshot. SEEK_CUR with 0 (telldir) returns the
// position.
func (d *dirList) seek(whence int, off int64) reply {
	switch {
	case whence == nto.SEEK_SET && off == 0:
		d.ents, d.pos = nil, 0
	case whence == nto.SEEK_SET && off > 0 && d.ents != nil && off <= int64(len(d.ents)):
		d.pos = int(off)
	case whence == nto.SEEK_CUR && off == 0:
	default:
		return fail(syscall.EINVAL)
	}
	var res [8]byte
	binary.NativeEndian.PutUint64(res[:], uint64(d.pos))
	return reply{data: res[:]}
}
