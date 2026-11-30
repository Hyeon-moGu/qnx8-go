// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

// Package devfile puts the sensor hub into the QNX path name space with a
// resource manager written in Go (package resmgr):
//
//	cat /dev/hub/sensors           every reading, one line each
//	cat /dev/hub/temp              the value of one sensor
//	echo 21.5 > /dev/hub/setpoint  sets the value of an existing sensor
//	echo out=3 > /dev/hub/sensors  sets (and creates) sensors, NAME=VALUE lines
//	ls -l /dev/hub                 the sensors, with the time of their last update
//
// A resmgr.Server serves exactly one path name, a file: it cannot be a
// directory and opens of names below it fail with ENOENT. So /dev/hub is
// not served by this package: Serve registers one path per sensor,
// /dev/hub/NAME, plus /dev/hub/sensors, and the process manager, which
// keeps the path name space, shows /dev/hub as a directory holding them.
// Each registered path has its own channel and a goroutine receiving on
// it, which holds an OS thread while it waits. Sensors are never removed
// from the hub, so their paths stay until Serve returns.
//
// Registering paths needs root. The paths disappear when the process
// ends, however it ends.
package devfile

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/resmgr"
	"github.com/Hyeon-moGu/qnx8-go/qnx/tutorial/hub"
)

// ListName is the name of the file that lists all sensors. A sensor of
// that name gets no file of its own.
const ListName = "sensors"

// Serve registers dir/sensors and dir/NAME for every sensor in s, and for
// every sensor created later, until ctx is cancelled; then it removes
// them all and returns.
//
// The process must not open these paths itself (with package os, for
// example): its clients are other processes. resmgr registers the paths
// so that the server's own opens reach it, but at GOMAXPROCS=1 such an
// open can deadlock with the server in the current Go tree.
func Serve(ctx context.Context, dir string, s hub.Sensors) (err error) {
	servers := make(map[string]*resmgr.Server)
	failed := make(chan error, 1) // a resmgr.Server that stopped by itself
	var wg sync.WaitGroup
	defer func() {
		// Remove every path, also when Serve returns an error, and wait
		// for the receiving goroutines to finish.
		for _, srv := range servers {
			err = errors.Join(err, srv.Close())
		}
		wg.Wait()
		if len(servers) > 0 {
			log.Printf("devfile: removed %d paths in %s", len(servers), dir)
		}
	}()
	register := func(name string, h resmgr.Handler) error {
		srv, err := resmgr.Register(dir+"/"+name, h, nil)
		if err != nil {
			return err
		}
		servers[name] = srv
		wg.Go(func() {
			// Serve returns nil after Close; anything else is a failure.
			if err := srv.Serve(); err != nil {
				select {
				case failed <- fmt.Errorf("%s: %w", srv.Path(), err):
				default: // one failure is enough to report
				}
			}
		})
		return nil
	}

	if err := register(ListName, listHandler{s}); err != nil {
		return err
	}
	log.Printf("devfile: serving %s/%s", dir, ListName)
	for {
		names, added := s.Names()
		for _, name := range names {
			if _, ok := servers[name]; ok || name == ListName {
				continue
			}
			if err := register(name, sensorHandler{s, name}); err != nil {
				return err
			}
			log.Printf("devfile: serving %s/%s", dir, name)
		}
		select {
		case <-added: // a new sensor: register it
		case err := <-failed:
			return err
		case <-ctx.Done():
			return nil
		}
	}
}

// sensorHandler serves /dev/hub/NAME: the value as text, one line.
type sensorHandler struct {
	s    hub.Sensors
	name string
}

func (h sensorHandler) Open(ctx context.Context, req *resmgr.OpenRequest) (resmgr.File, error) {
	f := &file{set: h.set}
	if req.Read {
		r, ok := h.s.Get(h.name)
		if !ok {
			return nil, syscall.ENOENT
		}
		// Each open reads a snapshot taken now, so that cat sees one
		// consistent value however it splits its reads.
		f.data = []byte(format(r.Value) + "\n")
	}
	return f, nil
}

func (h sensorHandler) Stat(ctx context.Context) (resmgr.Info, error) {
	r, ok := h.s.Get(h.name)
	if !ok {
		return resmgr.Info{}, syscall.ENOENT
	}
	return resmgr.Info{Mode: 0644, Size: int64(len(format(r.Value)) + 1), ModTime: r.Time}, nil
}

// set handles a write: the text is a number.
func (h sensorHandler) set(line string) error {
	v, err := strconv.ParseFloat(line, 64)
	if err != nil {
		return syscall.EINVAL
	}
	if _, err := h.s.Set(h.name, v); err != nil {
		return syscall.EINVAL
	}
	return nil
}

// listHandler serves /dev/hub/sensors: one line per sensor.
type listHandler struct{ s hub.Sensors }

func (h listHandler) Open(ctx context.Context, req *resmgr.OpenRequest) (resmgr.File, error) {
	f := &file{set: h.set}
	if req.Read {
		f.data = h.text()
	}
	return f, nil
}

func (h listHandler) Stat(ctx context.Context) (resmgr.Info, error) {
	return resmgr.Info{Mode: 0644, Size: int64(len(h.text())), ModTime: time.Now()}, nil
}

func (h listHandler) text() []byte {
	var b bytes.Buffer
	for _, r := range h.s.All() {
		fmt.Fprintf(&b, "%-15s %12s %8d  %s\n", r.Name, format(r.Value), r.Updates,
			r.Time.UTC().Format("2006-01-02T15:04:05.000Z"))
	}
	return b.Bytes()
}

// set handles a write: the text is NAME=VALUE.
func (h listHandler) set(line string) error {
	name, value, ok := strings.Cut(line, "=")
	if !ok {
		return syscall.EINVAL
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil {
		return syscall.EINVAL
	}
	if _, err := h.s.Set(strings.TrimSpace(name), v); err != nil {
		return syscall.EINVAL
	}
	return nil
}

// format prints a value the way the other interfaces do: the shortest
// text that reads back as the same number (21.5, not 21.500000).
func format(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }

// file is one open of a sensor file or of the list. resmgr calls its
// methods one at a time, so it needs no lock of its own.
type file struct {
	data []byte                  // what reads return, fixed at open
	set  func(line string) error // what a written line does
}

func (f *file) Read(ctx context.Context, p []byte, off int64) (int, error) {
	if off >= int64(len(f.data)) {
		return 0, nil // end of file
	}
	return copy(p, f.data[off:]), nil
}

// Write takes whole lines: every write(2) is one or more lines (echo and
// printf write a line at once). A line that is not understood fails the
// write with EINVAL, so "echo high > /dev/hub/temp" reports an error.
func (f *file) Write(ctx context.Context, p []byte, off int64) (int, error) {
	for line := range strings.Lines(string(p)) {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		if err := f.set(line); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

func (f *file) Close() error { return nil }
