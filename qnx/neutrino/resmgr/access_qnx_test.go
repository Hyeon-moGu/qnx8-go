// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package resmgr_test

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/resmgr"
)

var rmFacts = flag.String("rmfacts", "", "path of qnx/tests/neutrino/rmfacts built for this target. Tests that compare the Go server with a C framework server or a QNX file system run it as the client.")

// needRMFacts skips the test without the -rmfacts flag, and when the test
// does not run as root. rmfacts takes other user IDs in its children.
func needRMFacts(t *testing.T) {
	t.Helper()
	if *rmFacts == "" {
		t.Skip("no -rmfacts program")
	}
	if os.Geteuid() != 0 {
		t.Skip("not root")
	}
}

// rmfacts runs the rmfacts program with args and returns its output.
func rmfacts(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command(*rmFacts, args...).CombinedOutput()
	if err != nil {
		t.Errorf("rmfacts %s: %v", strings.Join(args, " "), err)
	}
	return string(out)
}

// diffLines lists the lines in which got and want differ.
func diffLines(got, want string) string {
	g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
	var b strings.Builder
	for i := range max(len(g), len(w)) {
		var gl, wl string
		if i < len(g) {
			gl = g[i]
		}
		if i < len(w) {
			wl = w[i]
		}
		if gl != wl {
			fmt.Fprintf(&b, "line %d: got %q, want %q\n", i+1, gl, wl)
		}
	}
	return b.String()
}

// permTree is a directory tree whose files and directories keep a mode,
// an owner and a group, which chmod and chown change. It records the
// effective user IDs that its opens see in OpenRequest.Cred.
type permTree struct {
	mu    sync.Mutex
	euids map[int]bool
}

type permNode struct {
	t        *permTree
	mode     os.FileMode
	uid, gid int
	data     *liveFile            // the contents of a file
	ents     map[string]*permNode // the entries of a directory, nil for a file
}

// newPermTree returns a tree and its root: a directory of mode 0755 that
// holds the file x, of mode 0644 with "hello\n" in it. Root owns both.
func newPermTree() (*permTree, resmgr.Handler) {
	t := &permTree{euids: make(map[int]bool)}
	root := &permNode{t: t, mode: os.ModeDir | 0755, ents: make(map[string]*permNode)}
	root.ents["x"] = &permNode{t: t, mode: 0644, data: &liveFile{data: []byte("hello\n")}}
	return t, root.handler()
}

// opened reports whether an open saw the effective user ID euid.
func (t *permTree) opened(euid int) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.euids[euid]
}

func (n *permNode) handler() resmgr.Handler {
	if n.ents != nil {
		return permDir{n}
	}
	return permFile{n}
}

func (n *permNode) record(req *resmgr.OpenRequest) {
	n.t.mu.Lock()
	n.t.euids[req.Cred.EUID] = true
	n.t.mu.Unlock()
}

func (n *permNode) Stat(ctx context.Context) (resmgr.Info, error) {
	n.t.mu.Lock()
	defer n.t.mu.Unlock()
	info := resmgr.Info{Mode: n.mode, UID: n.uid, GID: n.gid}
	if n.data != nil {
		info.Size = int64(len(n.data.contents()))
	}
	return info, nil
}

func (n *permNode) SetAttr(ctx context.Context, a resmgr.Attr) error {
	n.t.mu.Lock()
	defer n.t.mu.Unlock()
	switch a.Set {
	case resmgr.AttrMode:
		n.mode = n.mode&os.ModeDir | a.Mode
	case resmgr.AttrOwner:
		if a.UID != -1 {
			n.uid = a.UID
		}
		if a.GID != -1 {
			n.gid = a.GID
		}
	}
	return nil
}

type permFile struct{ *permNode }

func (f permFile) Open(ctx context.Context, req *resmgr.OpenRequest) (resmgr.File, error) {
	f.record(req)
	return f.data.Open(ctx, req)
}

type permDir struct{ *permNode }

func (d permDir) Open(ctx context.Context, req *resmgr.OpenRequest) (resmgr.File, error) {
	d.record(req)
	return nil, nil
}

func (d permDir) Lookup(ctx context.Context, name string) (resmgr.Handler, error) {
	d.t.mu.Lock()
	defer d.t.mu.Unlock()
	e, ok := d.ents[name]
	if !ok {
		return nil, os.ErrNotExist
	}
	return e.handler(), nil
}

func (d permDir) ReadDir(ctx context.Context) ([]resmgr.DirEntry, error) {
	d.t.mu.Lock()
	defer d.t.mu.Unlock()
	var ents []resmgr.DirEntry
	for name := range d.ents {
		ents = append(ents, resmgr.DirEntry{Name: name})
	}
	slices.SortFunc(ents, func(a, b resmgr.DirEntry) int { return strings.Compare(a.Name, b.Name) })
	return ents, nil
}

// Create makes a file owned by root. The tree does not learn who creates
// it.
func (d permDir) Create(ctx context.Context, name string, perm os.FileMode) (resmgr.Handler, error) {
	d.t.mu.Lock()
	defer d.t.mu.Unlock()
	e := &permNode{t: d.t, mode: perm, data: &liveFile{}}
	d.ents[name] = e
	return e.handler(), nil
}

func (d permDir) Mkdir(ctx context.Context, name string, perm os.FileMode) error {
	d.t.mu.Lock()
	defer d.t.mu.Unlock()
	if _, ok := d.ents[name]; ok {
		return os.ErrExist
	}
	d.ents[name] = &permNode{t: d.t, mode: os.ModeDir | perm, ents: make(map[string]*permNode)}
	return nil
}

func (d permDir) Remove(ctx context.Context, name string) error {
	d.t.mu.Lock()
	defer d.t.mu.Unlock()
	e, ok := d.ents[name]
	if !ok {
		return os.ErrNotExist
	}
	if len(e.ents) > 0 {
		return syscall.ENOTEMPTY
	}
	delete(d.ents, name)
	return nil
}

func (d permDir) Rename(ctx context.Context, oldName, newName string) error {
	d.t.mu.Lock()
	defer d.t.mu.Unlock()
	e, ok := d.ents[oldName]
	if !ok {
		return os.ErrNotExist
	}
	delete(d.ents, oldName)
	d.ents[newName] = e
	return nil
}

// accessWant is what rmfacts access prints for a server that checks
// permissions as the Server does.
const accessWant = `root: chmod(x, 0644): ok, chown(x, 0, 0): ok
uid 1000 gid 1000 groups none:
  open(x, O_RDONLY): ok
  open(x, O_WRONLY): EACCES
  open(x, O_RDWR): EACCES
  access(x, F_OK): ok
  access(x, R_OK): ok
  access(x, W_OK): EACCES
  access(x, X_OK): EACCES
  access(DIR, X_OK): ok
  stat(x): ok
  chmod(x, 0666): EPERM
  chown(x, 1000, 1000): EACCES
  chown(x, -1, 1001): EACCES
  utime(x, NULL): EACCES
  utime(x, times): EPERM
uid 0 gid 0 groups none:
  open(x, O_RDWR): ok
  access(x, W_OK): ok
  access(x, X_OK): EACCES
  access(DIR, X_OK): ok
root: chmod(x, 0600): ok, chown(x, 0, 0): ok
uid 1000 gid 1000 groups none:
  open(x, O_RDONLY): EACCES
  access(x, F_OK): ok
  access(x, R_OK): EACCES
  stat(x): ok
uid 0 (real 1000) gid 0 groups none:
  access(x, R_OK): ok
  access(x, W_OK): EACCES
  eaccess(x, R_OK): ok
  open(x, O_RDONLY): ok
uid 1000 (real 0) gid 1000 groups none:
  access(x, R_OK): ok
  access(x, W_OK): ok
  eaccess(x, R_OK): EACCES
  open(x, O_RDONLY): EACCES
root: chmod(x, 0600): ok, chown(x, 1000, 0): ok
uid 1000 gid 1000 groups 1001:
  open(x, O_RDWR): ok
  access(x, W_OK): ok
  utime(x, times): ok
  utime(x, NULL): ok
  chown(x, 1000, 1000): ok
  chown(x, -1, 1001): ok
  chown(x, -1, 1002): EACCES
  chown(x, 1002, -1): EACCES
  chmod(x, 0640): ok
root: chmod(x, 0640): ok, chown(x, 0, 1001): ok
uid 1000 gid 1001 groups none:
  open(x, O_RDONLY): ok
  open(x, O_WRONLY): EACCES
  utime(x, NULL): EACCES
uid 1000 gid 1000 groups 1001:
  open(x, O_RDONLY): ok
uid 1000 gid 1000 groups none:
  open(x, O_RDONLY): EACCES
root: chmod(x, 0646): ok, chown(x, 0, 0): ok
uid 1002 gid 1002 groups none:
  open(x, O_RDONLY): ok
  open(x, O_WRONLY): ok
  utime(x, NULL): ok
  utime(x, times): EPERM
root: chmod(x, 0644): ok, chown(x, 0, 0): ok
uid 1000 gid 1000 groups none:
  chown(x, -1, 1000): EACCES
root: chmod(x, 0644): ok, chown(x, 0, 0): ok
`

// The one answer in which a C framework server differs: it lets a client
// that does not own x give x its own group.
const (
	accessGoOnly = "  chown(x, -1, 1000): EACCES\n"
	accessCOnly  = "  chown(x, -1, 1000): ok\n"
)

// TestAccess runs rmfacts access against a Go server. Processes of other
// users open x, call access, chmod, chown and utime on it, while root
// changes its mode and owner between the steps. The answers must be
// accessWant. With -dirfacts, rmfacts also runs against the C framework
// server of dirfacts.c, whose answers must be the same except for one
// chown. With Options.NoAccessCheck, every call passes and the Handler
// sees the IDs of the client.
func TestAccess(t *testing.T) {
	needRMFacts(t)
	_, root := newPermTree()
	_, path := serveFile(t, "rmaccess", root, 1, nil)
	got := rmfacts(t, "access", path)
	t.Logf("Go server:\n%s", got)
	if d := diffLines(got, accessWant); d != "" {
		t.Errorf("rmfacts access on the Go server differs:\n%s", d)
	}

	if c := cServer(t, "caccess"); c != "" {
		cOut := rmfacts(t, "access", c)
		if d := diffLines(cOut, strings.Replace(accessWant, accessGoOnly, accessCOnly, 1)); d != "" {
			t.Errorf("rmfacts access on the C framework server differs:\n%s", d)
		} else {
			t.Logf("the C framework server gives the same answers, except %q", strings.TrimSpace(accessCOnly))
		}
	} else {
		t.Log("no -dirfacts program: not compared with the C framework server")
	}

	tree, root := newPermTree()
	_, path = serveFile(t, "rmnocheck", root, 1, &resmgr.Options{NoAccessCheck: true})
	got = rmfacts(t, "access", path)
	if strings.Contains(got, "EACCES") || strings.Contains(got, "EPERM") {
		t.Errorf("rmfacts access with NoAccessCheck: a call failed:\n%s", got)
	}
	for _, euid := range []int{0, 1000, 1002} {
		if !tree.opened(euid) {
			t.Errorf("with NoAccessCheck: no open had OpenRequest.Cred.EUID %d", euid)
		}
	}
}

// dirOpsWant is what rmfacts dirops prints for a directory of a QNX file
// system.
const dirOpsWant = `root: chmod(DIR, 0755): ok, chown(DIR, 0, 0): ok
root: chmod(x, 0644): ok, chown(x, 0, 0): ok
uid 1000 gid 1000 groups none:
  open(new, O_WRONLY|O_CREAT, 0644): EACCES
  mkdir(d, 0755): EACCES
  unlink(x): EACCES
root: chmod(DIR, 0777): ok, chown(DIR, 0, 0): ok
uid 1000 gid 1000 groups none:
  open(new, O_WRONLY|O_CREAT, 0644): ok
  mkdir(d, 0755): ok
  rename(new, new2): ok
  unlink(new2): ok
  rmdir(d): ok
root: chmod(DIR, 0755): ok, chown(DIR, 0, 0): ok
`

// TestDirAccess runs rmfacts dirops against a Go server and against a
// directory of the file system that holds the temporary directory. A user
// who may not write the directory cannot create, remove or rename its
// entries. The C framework checks write permission for a new file only,
// in _iofunc_create. The file system is the reference for the others.
func TestDirAccess(t *testing.T) {
	needRMFacts(t)
	_, root := newPermTree()
	_, path := serveFile(t, "rmdirops", root, 1, nil)
	got := rmfacts(t, "dirops", path)
	t.Logf("Go server:\n%s", got)
	if d := diffLines(got, dirOpsWant); d != "" {
		t.Errorf("rmfacts dirops on the Go server differs:\n%s", d)
	}

	dir, err := os.MkdirTemp("", "rmdirops")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "x"), []byte("hello\n"), 0644); err != nil {
		t.Fatal(err)
	}
	fs := rmfacts(t, "dirops", dir)
	if d := diffLines(fs, dirOpsWant); d != "" {
		t.Errorf("rmfacts dirops on %s differs:\n%s", dir, d)
	} else {
		t.Logf("a directory of the file system (%s) gives the same answers", dir)
	}
}

// dupWant is what rmfacts dup prints for a C framework server.
const dupWant = `root: open(FILE, O_RDWR): ok
  uid 1000: _IO_DUP naming the open of root: 0 accepted, 1 refused with EACCES, 0 other errors
  uid 0: _IO_DUP naming the open of root: 1 accepted, 0 refused with EACCES, 0 other errors
root: dupfd_register(child, fd): ok
  uid 1000: dupfd(handle): ok, read: 6 bytes
  uid 1000: dupfd of the same handle again: ENOENT
  uid 1000: fork, the child reads the descriptor: ok, 6 bytes
  uid 1000: posix_spawn of sh with the descriptor: ok, sh reads: 6
  uid 1000: sh -c 'cat < FILE': 6
`

// TestDupVerify runs rmfacts dup against a Go server. A process of
// another user that forges an _IO_DUP for an open of root gets EACCES,
// while root's own forged message passes. A handle from dupfd_register
// passes once. fork, posix_spawn and the shell pass descriptors as
// before. With -dirfacts, the C framework server must answer the same.
func TestDupVerify(t *testing.T) {
	needRMFacts(t)
	_, root := newPermTree()
	_, path := serveFile(t, "rmdup", root, 1, nil)
	got := rmfacts(t, "dup", path+"/x")
	t.Logf("Go server:\n%s", got)
	if d := diffLines(got, dupWant); d != "" {
		t.Errorf("rmfacts dup on the Go server differs:\n%s", d)
	}
	if c := cServer(t, "cdup"); c != "" {
		cOut := rmfacts(t, "dup", c+"/x")
		if d := diffLines(cOut, dupWant); d != "" {
			t.Errorf("rmfacts dup on the C framework server differs:\n%s", d)
		} else {
			t.Log("the C framework server gives the same answers")
		}
	} else {
		t.Log("no -dirfacts program: not compared with the C framework server")
	}
}
