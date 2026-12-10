// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

// Memdir is a QNX resource manager written in Go. It serves a directory
// tree held in memory, by default at /dev/memdir:
//
//	/dev/memdir/x        "hello\n"
//	/dev/memdir/sub/     a directory
//	/dev/memdir/sub/y    "nested\n"
//
// This is the tree that qnx/tests/neutrino/dirfacts.c serves with the C
// resource-manager framework, so that the two can be compared. The
// programs of the target work on it:
//
//   - ls, ls -l, cd, cat, find and stat
//   - echo > NEW to create a file, rm, mkdir, rmdir and mv
//   - touch, chmod and chown, whose changes it keeps
//
// Reads and writes go to the contents of the file at once, as in the C
// server. A write on a descriptor with O_APPEND, as in echo >> FILE, lands
// at the end.
//
// Usage:
//
//	memdir [-path PATH] [-link PATH2] [-serve N] [-trace]
//
// -link serves the directory sub at a second path too, on the same
// channel. -serve sets the number of goroutines that receive (default 1).
// With -trace every message the server receives is logged to standard
// error. SIGTERM or SIGINT removes the path and ends the program.
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/resmgr"
)

// tree is the whole file tree. mu protects every node in it.
type tree struct {
	mu   sync.Mutex
	root *node
}

type node struct {
	dir      bool
	perm     os.FileMode
	uid, gid int
	data     []byte
	kids     []*node // in the order of creation, as a C server keeps them
	name     string
	mtime    time.Time
}

// handler serves one node. For a directory it is a resmgr.DirHandler.
type handler struct {
	t *tree
	n *node
}

func (t *tree) handler(n *node) resmgr.Handler {
	if n.dir {
		return dirHandler{handler{t, n}}
	}
	return handler{t, n}
}

func (h handler) Stat(ctx context.Context) (resmgr.Info, error) {
	h.t.mu.Lock()
	defer h.t.mu.Unlock()
	info := resmgr.Info{Mode: h.n.perm, Size: int64(len(h.n.data)), ModTime: h.n.mtime, UID: h.n.uid, GID: h.n.gid}
	if h.n.dir {
		// Count the links as a file system does. They are "." and the
		// entry in the parent, and the ".." of every subdirectory.
		info.Mode |= os.ModeDir
		info.Nlink = 2
		for _, k := range h.n.kids {
			if k.dir {
				info.Nlink++
			}
		}
	}
	return info, nil
}

// SetAttr keeps what chmod, chown and utime set (resmgr.AttrSetter), as
// the C framework's defaults keep it in their attribute structure.
func (h handler) SetAttr(ctx context.Context, a resmgr.Attr) error {
	h.t.mu.Lock()
	defer h.t.mu.Unlock()
	if a.Set&resmgr.AttrMode != 0 {
		h.n.perm = a.Mode.Perm()
	}
	if a.Set&resmgr.AttrOwner != 0 {
		if a.UID != -1 {
			h.n.uid = a.UID
		}
		if a.GID != -1 {
			h.n.gid = a.GID
		}
	}
	if a.Set&resmgr.AttrTimes != 0 && !a.Mtime.IsZero() {
		h.n.mtime = a.Mtime
	}
	return nil
}

func (h handler) Open(ctx context.Context, req *resmgr.OpenRequest) (resmgr.File, error) {
	if h.n.dir {
		return nil, nil // a directory open needs no File, because the Server lists it
	}
	h.t.mu.Lock()
	defer h.t.mu.Unlock()
	if req.Flags&os.O_TRUNC != 0 && req.Write {
		h.n.data = nil
		h.n.mtime = time.Now()
	}
	return file{h}, nil
}

// file is one open of a file. It reads and writes the contents of the
// node. Stat reports their length, which is where the Server puts a write
// on a descriptor with O_APPEND.
type file struct{ h handler }

func (f file) Read(ctx context.Context, p []byte, off int64) (int, error) {
	f.h.t.mu.Lock()
	defer f.h.t.mu.Unlock()
	if off >= int64(len(f.h.n.data)) {
		return 0, nil
	}
	return copy(p, f.h.n.data[off:]), nil
}

func (f file) Write(ctx context.Context, p []byte, off int64) (int, error) {
	f.h.t.mu.Lock()
	defer f.h.t.mu.Unlock()
	n := f.h.n
	if end := off + int64(len(p)); end > int64(len(n.data)) {
		n.data = append(n.data, make([]byte, end-int64(len(n.data)))...)
	}
	copy(n.data[off:], p)
	n.mtime = time.Now()
	return len(p), nil
}

func (f file) Close() error { return nil }

type dirHandler struct{ handler }

func (d dirHandler) find(name string) (int, *node) {
	for i, k := range d.n.kids {
		if k.name == name {
			return i, k
		}
	}
	return -1, nil
}

func (d dirHandler) Lookup(ctx context.Context, name string) (resmgr.Handler, error) {
	d.t.mu.Lock()
	defer d.t.mu.Unlock()
	if _, k := d.find(name); k != nil {
		return d.t.handler(k), nil
	}
	return nil, os.ErrNotExist
}

func (d dirHandler) ReadDir(ctx context.Context) ([]resmgr.DirEntry, error) {
	d.t.mu.Lock()
	defer d.t.mu.Unlock()
	ents := make([]resmgr.DirEntry, len(d.n.kids))
	for i, k := range d.n.kids {
		ents[i].Name = k.name
	}
	return ents, nil
}

func (d dirHandler) add(name string, dir bool, perm os.FileMode) (*node, error) {
	if _, k := d.find(name); k != nil {
		return nil, os.ErrExist
	}
	n := &node{name: name, dir: dir, perm: perm, mtime: time.Now()}
	d.n.kids = append(d.n.kids, n)
	d.n.mtime = n.mtime
	return n, nil
}

func (d dirHandler) Create(ctx context.Context, name string, perm os.FileMode) (resmgr.Handler, error) {
	d.t.mu.Lock()
	defer d.t.mu.Unlock()
	n, err := d.add(name, false, perm)
	if err != nil {
		return nil, err
	}
	return d.t.handler(n), nil
}

func (d dirHandler) Mkdir(ctx context.Context, name string, perm os.FileMode) error {
	d.t.mu.Lock()
	defer d.t.mu.Unlock()
	_, err := d.add(name, true, perm)
	return err
}

func (d dirHandler) Remove(ctx context.Context, name string) error {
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
	d.n.mtime = time.Now()
	return nil
}

func (d dirHandler) Rename(ctx context.Context, oldName, newName string) error {
	d.t.mu.Lock()
	defer d.t.mu.Unlock()
	i, k := d.find(oldName)
	if k == nil {
		return os.ErrNotExist
	}
	if oldName == newName {
		return nil
	}
	if j, old := d.find(newName); old != nil {
		if old.dir != k.dir || old.dir && len(old.kids) > 0 {
			return syscall.EEXIST
		}
		d.n.kids = slices.Delete(d.n.kids, j, j+1)
		if j < i {
			i--
		}
	}
	k.name = newName
	d.n.mtime = time.Now()
	return nil
}

func main() {
	path := flag.String("path", "/dev/memdir", "path to register")
	serve := flag.Int("serve", 1, "number of goroutines that receive")
	also := flag.String("link", "", "a second path, served on the same channel, for the directory sub")
	trace := flag.Bool("trace", false, "log every message received")
	flag.Parse()
	log.SetFlags(0)
	log.SetPrefix("memdir: ")

	now := time.Now()
	t := &tree{root: &node{dir: true, perm: 0755, mtime: now}}
	root := dirHandler{handler{t, t.root}}
	x, _ := root.add("x", false, 0644)
	x.data = []byte("hello\n")
	sub, _ := root.add("sub", true, 0755)
	y, _ := dirHandler{handler{t, sub}}.add("y", false, 0644)
	y.data = []byte("nested\n")

	var opts resmgr.Options
	if *trace {
		opts.Trace = func(line string) { log.Print("rx ", line) }
	}
	srv, err := resmgr.Register(*path, root, &opts)
	if err != nil {
		log.Fatal(err)
	}
	if *also != "" {
		// Serve the directory sub at a second path on the same channel.
		if _, err := srv.Link(*also, dirHandler{handler{t, sub}}); err != nil {
			log.Fatal(err)
		}
		log.Printf("serving %s too, on the same channel", *also)
	}
	log.Printf("serving %s (pid %d, %d receiving goroutines)", *path, os.Getpid(), *serve)
	served := make(chan error, *serve)
	for range *serve {
		go func() { served <- srv.Serve() }()
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	select {
	case got := <-sig:
		log.Printf("%v received", got)
	case err := <-served:
		log.Fatalf("Serve: %v", err)
	}
	if err := srv.Close(); err != nil {
		log.Fatal(err)
	}
	for range *serve {
		if err := <-served; err != nil {
			log.Fatal(err)
		}
	}
	log.Printf("removed %s, exiting", *path)
}
