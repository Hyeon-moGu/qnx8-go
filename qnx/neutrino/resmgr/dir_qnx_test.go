// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package resmgr_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/resmgr"
)

// memTree is a directory tree in memory, served by memHandler. Each open
// of a file reads the contents as they were at the open. What an open
// writes replaces the contents when it is closed. mu protects every node.
type memTree struct {
	mu      sync.Mutex
	root    *memNode
	opens   atomic.Int64                   // File opens (directories included)
	closes  atomic.Int64                   // File.Close calls
	onWrite func(name string, data []byte) // called with the contents an open wrote, at Close
}

type memNode struct {
	name string
	dir  bool
	data []byte
	kids []*memNode
}

func newMemTree() *memTree { return &memTree{root: &memNode{dir: true}} }

// add creates the file or directory at path (slash-separated, below the
// root) with its parents, and returns it.
func (t *memTree) add(path string, dir bool, data string) *memNode {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := t.root
	parts := strings.Split(path, "/")
	for i, name := range parts {
		var k *memNode
		for _, c := range n.kids {
			if c.name == name {
				k = c
			}
		}
		if k == nil {
			k = &memNode{name: name, dir: dir || i < len(parts)-1}
			n.kids = append(n.kids, k)
		}
		n = k
	}
	n.data = []byte(data)
	return n
}

// remove removes path and reports whether it was there.
func (t *memTree) remove(path string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := t.root
	parts := strings.Split(path, "/")
	for i, name := range parts {
		for j, c := range n.kids {
			if c.name == name {
				if i == len(parts)-1 {
					n.kids = slices.Delete(n.kids, j, j+1)
					return true
				}
				n = c
				break
			}
		}
	}
	return false
}

func (t *memTree) handler(n *memNode) resmgr.Handler {
	if n.dir {
		return memDir{memHandler{t, n}}
	}
	return memHandler{t, n}
}

type memHandler struct {
	t *memTree
	n *memNode
}

func (h memHandler) Stat(ctx context.Context) (resmgr.Info, error) {
	h.t.mu.Lock()
	defer h.t.mu.Unlock()
	info := resmgr.Info{Mode: 0644, Size: int64(len(h.n.data))}
	if h.n.dir {
		info.Mode = os.ModeDir | 0755
	}
	return info, nil
}

func (h memHandler) Open(ctx context.Context, req *resmgr.OpenRequest) (resmgr.File, error) {
	h.t.opens.Add(1)
	h.t.mu.Lock()
	defer h.t.mu.Unlock()
	f := &memFile{h: h, data: slices.Clone(h.n.data)}
	if req.Write && req.Flags&os.O_TRUNC != 0 {
		f.data, f.dirty = nil, true
	}
	return f, nil
}

type memFile struct {
	h     memHandler
	data  []byte
	dirty bool
}

func (f *memFile) Read(ctx context.Context, p []byte, off int64) (int, error) {
	if off >= int64(len(f.data)) {
		return 0, io.EOF
	}
	return copy(p, f.data[off:]), nil
}

func (f *memFile) Write(ctx context.Context, p []byte, off int64) (int, error) {
	if end := off + int64(len(p)); end > int64(len(f.data)) {
		f.data = append(f.data, make([]byte, end-int64(len(f.data)))...)
	}
	copy(f.data[off:], p)
	f.dirty = true
	return len(p), nil
}

func (f *memFile) Close() error {
	f.h.t.closes.Add(1)
	if f.dirty && !f.h.n.dir {
		if f.h.t.onWrite != nil {
			f.h.t.onWrite(f.h.n.name, f.data)
		}
		f.h.t.mu.Lock()
		f.h.n.data = f.data
		f.h.t.mu.Unlock()
	}
	return nil
}

type memDir struct{ memHandler }

func (d memDir) find(name string) (int, *memNode) {
	for i, k := range d.n.kids {
		if k.name == name {
			return i, k
		}
	}
	return -1, nil
}

func (d memDir) Lookup(ctx context.Context, name string) (resmgr.Handler, error) {
	d.t.mu.Lock()
	defer d.t.mu.Unlock()
	if _, k := d.find(name); k != nil {
		return d.t.handler(k), nil
	}
	return nil, os.ErrNotExist
}

func (d memDir) ReadDir(ctx context.Context) ([]resmgr.DirEntry, error) {
	d.t.mu.Lock()
	defer d.t.mu.Unlock()
	ents := make([]resmgr.DirEntry, len(d.n.kids))
	for i, k := range d.n.kids {
		ents[i].Name = k.name
	}
	return ents, nil
}

func (d memDir) Create(ctx context.Context, name string, perm os.FileMode) (resmgr.Handler, error) {
	d.t.mu.Lock()
	defer d.t.mu.Unlock()
	if _, k := d.find(name); k != nil {
		return nil, os.ErrExist
	}
	k := &memNode{name: name}
	d.n.kids = append(d.n.kids, k)
	return d.t.handler(k), nil
}

func (d memDir) Mkdir(ctx context.Context, name string, perm os.FileMode) error {
	d.t.mu.Lock()
	defer d.t.mu.Unlock()
	if _, k := d.find(name); k != nil {
		return os.ErrExist
	}
	d.n.kids = append(d.n.kids, &memNode{name: name, dir: true})
	return nil
}

func (d memDir) Remove(ctx context.Context, name string) error {
	d.t.mu.Lock()
	defer d.t.mu.Unlock()
	i, k := d.find(name)
	switch {
	case k == nil:
		return os.ErrNotExist
	case k.dir && len(k.kids) > 0:
		return syscall.ENOTEMPTY
	}
	d.n.kids = slices.Delete(d.n.kids, i, i+1)
	return nil
}

func (d memDir) Rename(ctx context.Context, oldName, newName string) error {
	d.t.mu.Lock()
	defer d.t.mu.Unlock()
	_, k := d.find(oldName)
	if k == nil {
		return os.ErrNotExist
	}
	if j, old := d.find(newName); old != nil && old != k {
		d.n.kids = slices.Delete(d.n.kids, j, j+1)
	}
	k.name = newName
	return nil
}

// serveTree registers tr at /dev/nto2-NAME-PID and serves it with n
// goroutines until the test ends. At the end it checks that every File
// was closed.
func serveTree(t *testing.T, name string, tr *memTree, n int, tr2 *tracer) (*resmgr.Server, string) {
	t.Helper()
	path := fmt.Sprintf("/dev/nto2-%s-%d", name, os.Getpid())
	var opts *resmgr.Options
	if tr2 != nil {
		opts = &resmgr.Options{Trace: tr2.add}
	}
	srv, err := resmgr.Register(path, tr.handler(tr.root), opts)
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, n)
	for range n {
		go func() { served <- srv.Serve() }()
	}
	t.Cleanup(func() {
		// Every open has been closed by the clients, or is closed by the
		// disconnect pulse of their process.
		deadline := time.Now().Add(5 * time.Second)
		for tr.opens.Load() != tr.closes.Load() && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if o, c := tr.opens.Load(), tr.closes.Load(); o != c {
			t.Errorf("%d opens, %d closes before Close", o, c)
		}
		if err := srv.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
		for range n {
			if err := <-served; err != nil {
				t.Errorf("Serve: %v", err)
			}
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s still exists after Close: %v", path, err)
		}
	})
	return srv, path
}

// TestDir uses a directory tree through package os from the serving
// process. Package os does not register regular files and directories
// with the runtime's poller, so the poller never sends to the server
// (see selfopen_qnx_test.go).
func TestDir(t *testing.T) {
	tr := newMemTree()
	tr.add("x", false, "hello\n")
	tr.add("sub/y", false, "nested\n")
	tr.add("sub/deeper/z", false, "deep\n")
	trace := new(tracer)
	_, dir := serveTree(t, "dir", tr, 1, trace)
	defer func() {
		if t.Failed() {
			t.Logf("the server saw: %q", trace.take())
		}
	}()

	names := func(p string) []string {
		t.Helper()
		ents, err := os.ReadDir(p)
		if err != nil {
			t.Fatalf("ReadDir(%s): %v", p, err)
		}
		var l []string
		for _, e := range ents {
			l = append(l, e.Name()+map[bool]string{true: "/"}[e.IsDir()])
		}
		return l
	}
	if got := names(dir); !slices.Equal(got, []string{"sub/", "x"}) {
		t.Errorf("ReadDir = %v", got)
	}
	if got := names(dir + "/sub/deeper"); !slices.Equal(got, []string{"z"}) {
		t.Errorf("ReadDir(sub/deeper) = %v", got)
	}
	for p, want := range map[string]string{"x": "hello\n", "sub/y": "nested\n", "sub/deeper/z": "deep\n"} {
		if b, err := os.ReadFile(dir + "/" + p); err != nil || string(b) != want {
			t.Errorf("ReadFile(%s) = %q, %v", p, b, err)
		}
	}
	fi, err := os.Stat(dir + "/sub")
	if err != nil || !fi.IsDir() || fi.Mode().Perm() != 0755 {
		t.Errorf("Stat(sub) = %v, %v", fi, err)
	}
	fx, err1 := os.Stat(dir + "/x")
	fx2, err2 := os.Stat(dir + "/x")
	fy, err3 := os.Stat(dir + "/sub/y")
	if err1 != nil || err2 != nil || err3 != nil || !os.SameFile(fx, fx2) || os.SameFile(fx, fy) {
		t.Errorf("inodes: x %v and %v the same file, x and sub/y not: %v %v %v", fx, fx2, err1, err2, err3)
	}

	// Errors. scripts/neutrino-check.sh checks the EISDIR of read(2) on a
	// directory from C, with dirfacts -raw. The Go port reopens a
	// directory as an O_DIRECTORY descriptor, so a Go program's read of
	// one never reaches the server.
	for _, c := range []struct {
		err  error
		want syscall.Errno
		what string
	}{
		{func() error { _, err := os.Open(dir + "/nothing"); return err }(), syscall.ENOENT, "open of a missing name"},
		{func() error { _, err := os.Open(dir + "/x/below"); return err }(), syscall.ENOTDIR, "open below a file"},
		{func() error { _, err := os.OpenFile(dir+"/sub", os.O_WRONLY, 0); return err }(), syscall.EISDIR, "open of a directory for writing"},
		{os.Remove(dir + "/sub/deeper"), syscall.ENOTEMPTY, "rmdir of a directory with entries"},
		{os.Mkdir(dir+"/x", 0755), syscall.EEXIST, "mkdir of an existing name"},
		{os.Rename(dir+"/x", dir+"/sub/x"), syscall.EXDEV, "rename between directories"},
	} {
		if !errors.Is(c.err, c.want) {
			t.Errorf("%s: %v, want %v", c.what, c.err, c.want)
		}
	}
	if err := syscall.Unlink(dir + "/sub"); err != syscall.EPERM {
		t.Errorf("unlink of a directory: %v, want EPERM", err)
	}
	if err := syscall.Rmdir(dir + "/x"); err != syscall.ENOTDIR {
		t.Errorf("rmdir of a file: %v, want ENOTDIR", err)
	}

	// Create and write a file, rename it, make a directory, and remove
	// both.
	if err := os.WriteFile(dir+"/sub/new", []byte("made\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(dir + "/sub/new"); err != nil || string(b) != "made\n" {
		t.Errorf("ReadFile(new) = %q, %v", b, err)
	}
	if _, err := os.OpenFile(dir+"/sub/new", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644); !errors.Is(err, syscall.EEXIST) {
		t.Errorf("O_EXCL create of an existing name: %v", err)
	}
	if err := os.Rename(dir+"/sub/new", dir+"/sub/renamed"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir+"/made", 0755); err != nil {
		t.Fatal(err)
	}
	if got := names(dir + "/sub"); !slices.Equal(got, []string{"deeper/", "renamed", "y"}) {
		t.Errorf("ReadDir(sub) after create and rename = %v", got)
	}
	if err := os.Remove(dir + "/sub/renamed"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dir + "/made"); err != nil {
		t.Fatal(err)
	}
	if got := names(dir); !slices.Equal(got, []string{"sub/", "x"}) {
		t.Errorf("ReadDir after remove = %v", got)
	}
	// An open file stays usable after its name is removed, like an
	// unlinked file.
	f, err := os.Open(dir + "/sub/y")
	if err != nil {
		t.Fatal(err)
	}
	if !tr.remove("sub/y") {
		t.Fatal("sub/y not removed")
	}
	if b, err := io.ReadAll(f); err != nil || string(b) != "nested\n" {
		t.Errorf("read after removal = %q, %v", b, err)
	}
	f.Close()
	if _, err := os.Stat(dir + "/sub/y"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Stat of a removed name: %v", err)
	}
}

// TestDirListing checks the listing rule. One pass over an open directory
// returns the entries of a snapshot taken at its first read. Each entry
// comes once, even when entries are added and removed meanwhile. A rewind
// starts a new pass.
func TestDirListing(t *testing.T) {
	tr := newMemTree()
	for i := range 40 {
		tr.add(fmt.Sprintf("f%02d", i), false, "")
	}
	_, dir := serveTree(t, "list", tr, 2, nil)
	f, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	first, err := f.Readdirnames(5) // one read, which takes the snapshot
	if err != nil || len(first) != 5 {
		t.Fatalf("Readdirnames(5) = %v, %v", first, err)
	}
	// Remove ten entries, among them some not listed yet, and add ten.
	for i := 0; i < 40; i += 4 {
		tr.remove(fmt.Sprintf("f%02d", i))
	}
	for i := range 10 {
		tr.add(fmt.Sprintf("g%02d", i), false, "")
	}
	rest, err := f.Readdirnames(-1)
	if err != nil {
		t.Fatal(err)
	}
	all := append(first, rest...)
	slices.Sort(all)
	var want []string
	for i := range 40 {
		want = append(want, fmt.Sprintf("f%02d", i))
	}
	if !slices.Equal(all, want) {
		t.Errorf("one pass while entries changed: %d names %v, want the 40 of the snapshot", len(all), all)
	}
	// After a rewind, the next pass sees the changes.
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	again, err := f.Readdirnames(-1)
	if err != nil {
		t.Fatal(err)
	}
	if len(again) != 40 || !slices.Contains(again, "g09") || slices.Contains(again, "f00") {
		t.Errorf("after rewind: %d names %v, want 30 f and 10 g", len(again), again)
	}
}

// TestDirTools runs the target's shell tools on a directory tree.
func TestDirTools(t *testing.T) {
	tr := newMemTree()
	tr.add("x", false, "hello\n")
	tr.add("sub/y", false, "nested\n")
	_, dir := serveTree(t, "tools", tr, 1, nil)
	run := func(want int, cmd string) string {
		t.Helper()
		out, err := exec.Command("sh", "-c", cmd).CombinedOutput()
		rc := 0
		if err != nil {
			var ee *exec.ExitError
			if !errors.As(err, &ee) {
				t.Fatalf("%s: %v", cmd, err)
			}
			rc = ee.ExitCode()
		}
		if rc != want {
			t.Errorf("%s: exit status %d, want %d\n%s", cmd, rc, want, out)
		}
		return string(out)
	}
	if out := run(0, "ls -a "+dir); out != ".\n..\nsub\nx\n" {
		t.Errorf("ls -a: %q", out)
	}
	out := run(0, "ls -l "+dir)
	if !strings.Contains(out, "drwxr-xr-x ") || !strings.HasSuffix(out, " sub\n-rw-r--r--  1 root root 6 "+out[strings.LastIndex(out, " 6 ")+3:]) {
		t.Errorf("ls -l: %q", out)
	}
	if out := run(0, "find "+dir); out != fmt.Sprintf("%s\n%s/x\n%s/sub\n%s/sub/y\n", dir, dir, dir, dir) {
		t.Errorf("find: %q", out)
	}
	if out := run(0, "cd "+dir+"/sub && pwd && cat y"); out != dir+"/sub\nnested\n" {
		t.Errorf("cd, pwd, cat: %q", out)
	}
	run(1, "cd "+dir+"/x")
	run(0, "echo made > "+dir+"/sub/new && mkdir "+dir+"/sub/d && echo in > "+dir+"/sub/d/z")
	if out := run(0, "find "+dir+"/sub"); out != fmt.Sprintf("%s/sub\n%s/sub/y\n%s/sub/new\n%s/sub/d\n%s/sub/d/z\n", dir, dir, dir, dir, dir) {
		t.Errorf("find after creating: %q", out)
	}
	run(0, "mv "+dir+"/sub/new "+dir+"/sub/old && rm "+dir+"/sub/d/z && rmdir "+dir+"/sub/d")
	if out := run(0, "ls "+dir+"/sub && cat "+dir+"/sub/old"); out != "old\ny\nmade\n" {
		t.Errorf("after mv, rm, rmdir: %q", out)
	}
	run(1, "cat "+dir+"/nothing")
	if out := run(0, "stat -c '%F %s %h' "+dir+" "+dir+"/x 2>&1 || stat "+dir+"/x"); !strings.Contains(out, "directory") && !strings.Contains(out, "regular") {
		t.Logf("stat: %q", out)
	}
}

// TestLinks serves a file, a directory and a second file on one channel,
// with one receiving goroutine. It removes one of the paths while the
// others stay.
func TestLinks(t *testing.T) {
	tr := new(tracer)
	srv, err := resmgr.NewServer(&resmgr.Options{Trace: tr.add})
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error)
	go func() { served <- srv.Serve() }()
	base := fmt.Sprintf("/dev/nto2-links-%d", os.Getpid())
	h1 := &testHandler{data: []byte("one\n")}
	h2 := &testHandler{data: []byte("two\n")}
	tree := newMemTree()
	tree.add("a/b", false, "below\n")
	un1, err := srv.Link(base+"-one", h1)
	if err != nil {
		t.Fatal(err)
	}
	un2, err := srv.Link(base+"-two", h2)
	if err != nil {
		t.Fatal(err)
	}
	_, err = srv.Link(base+"-dir", tree.handler(tree.root))
	if err != nil {
		t.Fatal(err)
	}
	if srv.Path() != base+"-one" {
		t.Errorf("Path = %q", srv.Path())
	}
	read := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			return err.Error()
		}
		return string(b)
	}
	if a, b, c := read(base+"-one"), read(base+"-two"), read(base+"-dir/a/b"); a != "one\n" || b != "two\n" || c != "below\n" {
		t.Errorf("reads through the three paths: %q %q %q", a, b, c)
	}
	f, err := os.Open(base + "-two")
	if err != nil {
		t.Fatal(err)
	}
	if err := un2(); err != nil {
		t.Fatal(err)
	}
	if err := un2(); err != nil {
		t.Errorf("second unlink: %v", err)
	}
	if _, err := os.Stat(base + "-two"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Stat after unlink: %v", err)
	}
	if b, err := io.ReadAll(f); err != nil || string(b) != "two\n" {
		t.Errorf("read of a file opened before its path was removed: %q, %v", b, err)
	}
	f.Close()
	if a := read(base + "-one"); a != "one\n" {
		t.Errorf("the other path after unlink: %q", a)
	}
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-served; err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"-one", "-two", "-dir"} {
		if _, err := os.Stat(base + p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s after Close: %v", p, err)
		}
	}
	if err := un1(); err != nil {
		t.Errorf("unlink after Close: %v", err)
	}
	if _, err := srv.Link(base+"-late", h1); err == nil {
		t.Errorf("Link after Close succeeded")
	}
	waitCloses(t, h1, h1.opens.Load())
	waitCloses(t, h2, h2.opens.Load())
}

// orderHandler records how many requests run at the same time, per file
// and in total.
type orderHandler struct {
	active, maxActive atomic.Int32 // requests in progress, any file
	maxPerFile        atomic.Int32
	opens, closes     atomic.Int32
}

func (h *orderHandler) Open(ctx context.Context, req *resmgr.OpenRequest) (resmgr.File, error) {
	h.opens.Add(1)
	return &orderFile{h: h}, nil
}

func (h *orderHandler) Stat(ctx context.Context) (resmgr.Info, error) {
	return resmgr.Info{Mode: 0644, Size: 1 << 20}, nil
}

type orderFile struct {
	h      *orderHandler
	active atomic.Int32
}

func (f *orderFile) enter() func() {
	if n := f.active.Add(1); n > f.h.maxPerFile.Load() {
		f.h.maxPerFile.Store(n)
	}
	n := f.h.active.Add(1)
	for m := f.h.maxActive.Load(); n > m && !f.h.maxActive.CompareAndSwap(m, n); m = f.h.maxActive.Load() {
	}
	return func() { f.active.Add(-1); f.h.active.Add(-1) }
}

func (f *orderFile) Read(ctx context.Context, p []byte, off int64) (int, error) {
	defer f.enter()()
	time.Sleep(time.Millisecond)
	for i := range p {
		p[i] = byte(off + int64(i))
	}
	return len(p), nil
}

func (f *orderFile) Write(ctx context.Context, p []byte, off int64) (int, error) {
	defer f.enter()()
	time.Sleep(time.Millisecond)
	return len(p), nil
}

func (f *orderFile) Close() error {
	f.h.closes.Add(1)
	return nil
}

// TestServeConcurrent serves one path with four receiving goroutines and
// checks the guarantees of Serve. Requests on one open file never
// overlap, even when many threads share its descriptor. Requests on
// different files do overlap.
func TestServeConcurrent(t *testing.T) {
	h := &orderHandler{}
	path := fmt.Sprintf("/dev/nto2-order-%d", os.Getpid())
	srv, err := resmgr.Register(path, h, nil)
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 4)
	for range 4 {
		go func() { served <- srv.Serve() }()
	}
	defer func() {
		srv.Close()
		for range 4 {
			if err := <-served; err != nil {
				t.Error(err)
			}
		}
	}()
	shared, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var bad atomic.Int32
	for g := range 16 {
		wg.Go(func() {
			own, err := os.OpenFile(path, os.O_RDWR, 0)
			if err != nil {
				t.Error(err)
				return
			}
			defer own.Close()
			buf := make([]byte, 64)
			for i := range 50 {
				f := shared
				if i%2 == 1 {
					f = own
				}
				off := int64(g*1000 + i)
				if n, err := f.ReadAt(buf, off); n != len(buf) || err != nil || buf[0] != byte(off) || buf[63] != byte(off+63) {
					bad.Add(1)
				}
				if _, err := f.WriteAt(buf[:8], off); err != nil {
					bad.Add(1)
				}
			}
		})
	}
	wg.Wait()
	shared.Close()
	t.Logf("16 goroutines, a shared descriptor and one each, 4 receiving goroutines: at most %d requests at once in all, %d on one file",
		h.maxActive.Load(), h.maxPerFile.Load())
	if bad.Load() != 0 {
		t.Errorf("%d reads or writes failed or returned wrong data", bad.Load())
	}
	if h.maxPerFile.Load() != 1 {
		t.Errorf("%d requests ran at once on one open file", h.maxPerFile.Load())
	}
	if h.maxActive.Load() < 2 {
		t.Errorf("requests on different files never ran at once")
	}
	waitClosesOrder(t, h)
}

func waitClosesOrder(t *testing.T, h *orderHandler) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for h.closes.Load() != h.opens.Load() {
		if time.Now().After(deadline) {
			t.Fatalf("%d opens, %d closes", h.opens.Load(), h.closes.Load())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func init() {
	// The client processes of TestDirStress.
	if os.Getenv("NTO2_STRESS_CLIENT") != "" {
		os.Exit(stressClient(os.Getenv("NTO2_STRESS_CLIENT")))
	}
}

// stressContent is what a stress file holds. It is a header that names
// the file and the version, followed by a body that depends on both.
func stressContent(name string, version int) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "%s %d\n", name, version)
	for i := range 20 + version%50 {
		fmt.Fprintf(&b, "%s.%d.%d|", name, version, i)
	}
	b.WriteString("\n")
	return b.Bytes()
}

// checkContent reports whether data is a version of name's content.
func checkContent(name string, data []byte) bool {
	var n string
	var v int
	if _, err := fmt.Sscanf(string(data), "%s %d\n", &n, &v); err != nil || n != name {
		return false
	}
	return bytes.Equal(data, stressContent(name, v))
}
