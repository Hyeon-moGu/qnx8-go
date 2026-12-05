// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

// Command goserver is the Go counterpart of cserver.c: a resource manager
// written with package resmgr (qnx/neutrino/resmgr) that serves a
// character device whose readers wait, for the server-death reproducers
// (cclient.c and goclient start it and kill it with SIGKILL while their
// clients wait).
//
// The path holds a count of bytes. A write adds to it, a read takes from
// it. The File is a resmgr.Pollable, so the Server makes a reader on a
// blocking open wait while the count is 0 (it gets no reply until data
// arrives), answers EAGAIN on a non-blocking one, and serves I/O
// notification (poll, select, ionotify, and the Go runtime's poller).
//
// Usage: goserver PATH [limit=N]   serves PATH until it is killed; prints
// one line when the path is registered. With limit=N the count never
// exceeds N: a write takes what fits, and a write when the count is N
// waits (EAGAIN on a non-blocking open) until a read makes room; without
// it output is always ready. Run as root (pathmgr_link needs it).
// Build (in qnx/tests/serverdeath): GOOS=qnx CGO_ENABLED=0 go build ./goserver
package main

import (
	"context"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/resmgr"
)

// counter is the served data: a number of bytes to read.
type counter struct {
	mu      sync.Mutex
	n       int
	limit   int
	changed chan struct{} // closed and replaced when n changes
}

func (c *counter) Open(ctx context.Context, req *resmgr.OpenRequest) (resmgr.File, error) {
	return &file{c: c}, nil
}

func (c *counter) Stat(ctx context.Context) (resmgr.Info, error) {
	return resmgr.Info{Mode: os.ModeCharDevice | 0666}, nil
}

// file is one open of the path.
type file struct{ c *counter }

func (f *file) Poll() (resmgr.Events, <-chan struct{}) {
	f.c.mu.Lock()
	defer f.c.mu.Unlock()
	var ev resmgr.Events
	if f.c.n > 0 {
		ev |= resmgr.Readable
	}
	if f.c.n < f.c.limit {
		ev |= resmgr.Writable
	}
	return ev, f.c.changed
}

func (f *file) Read(ctx context.Context, p []byte, off int64) (int, error) {
	f.c.mu.Lock()
	defer f.c.mu.Unlock()
	if f.c.n == 0 {
		return 0, resmgr.ErrWouldBlock
	}
	n := min(len(p), f.c.n, 64)
	for i := range n {
		p[i] = 'x'
	}
	f.c.n -= n
	close(f.c.changed)
	f.c.changed = make(chan struct{})
	return n, nil
}

func (f *file) Write(ctx context.Context, p []byte, off int64) (int, error) {
	f.c.mu.Lock()
	defer f.c.mu.Unlock()
	if len(p) > 0 && f.c.n >= f.c.limit {
		return 0, resmgr.ErrWouldBlock
	}
	n := min(len(p), f.c.limit-f.c.n)
	f.c.n += n
	close(f.c.changed)
	f.c.changed = make(chan struct{})
	return n, nil
}

func (f *file) Close() error { return nil }

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: goserver PATH [limit=N]")
		os.Exit(2)
	}
	path := os.Args[1]
	c := &counter{limit: math.MaxInt, changed: make(chan struct{})}
	for _, a := range os.Args[2:] {
		v, ok := strings.CutPrefix(a, "limit=")
		n, err := strconv.Atoi(v)
		if !ok || err != nil || n < 0 {
			fmt.Fprintln(os.Stderr, "goserver: unknown option", a)
			os.Exit(2)
		}
		c.limit = n
	}
	srv, err := resmgr.Register(path, c, nil)
	if err != nil {
		fmt.Println("goserver:", err)
		os.Exit(1)
	}
	fmt.Printf("goserver: serving %s, pid %d\n", path, os.Getpid())
	if err := srv.Serve(); err != nil {
		fmt.Println("goserver: serve:", err)
		os.Exit(1)
	}
}
