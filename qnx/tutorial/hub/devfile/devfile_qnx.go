// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

// Package devfile puts the sensor hub into the QNX path name space with a
// resource manager written in Go (package resmgr):
//
//	cat /dev/hub/sensors           every reading, one line each
//	cat /dev/hub/temp              the value of one sensor
//	echo 21.5 > /dev/hub/setpoint  sets the value of a sensor, creating it
//	echo out=3 > /dev/hub/sensors  sets or creates sensors from NAME=VALUE lines
//	rm /dev/hub/out                removes a sensor
//	ls -l /dev/hub                 the sensors, with the time of their last update
//
// /dev/hub is one directory served by one resmgr.Server on one channel.
// Its entries are the sensors of the hub at the moment a program lists or
// opens them. So the file of a sensor appears when the sensor is created
// through any interface, and disappears when it is removed. Two goroutines
// receive on the channel, like the threads of a C server's pool.
//
// Registering a path needs root. The path disappears when the process
// ends, however it ends.
package devfile

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/resmgr"
	"github.com/Hyeon-moGu/qnx8-go/qnx/tutorial/hub"
)

// ListName is the name of the file that lists all sensors. A sensor of
// that name gets no file.
const ListName = "sensors"

// receivers is the number of goroutines that receive on the channel.
const receivers = 2

// Serve registers dir as a directory of the sensors in s and serves it
// until ctx is cancelled. Then it removes the directory and returns.
//
// The process may open these paths itself, with package os for example.
// That needs a toolchain whose network poller does not hold its P while
// it asks the server about I/O notification. The clients of the server
// are normally other processes.
func Serve(ctx context.Context, dir string, s hub.Sensors) (err error) {
	srv, err := resmgr.Register(dir, dirHandler{s}, nil)
	if err != nil {
		return err
	}
	log.Printf("devfile: serving %s, %d receiving goroutines", dir, receivers)
	served := make(chan error, receivers)
	for range receivers {
		go func() { served <- srv.Serve() }()
	}
	running := receivers
	select {
	case err = <-served: // Serve returns before Close only after a failure
		err = fmt.Errorf("%s: %w", dir, err)
		running--
	case <-ctx.Done():
	}
	// Close removes the path and ends every Serve, which then returns nil.
	err = errors.Join(err, srv.Close())
	for range running {
		err = errors.Join(err, <-served)
	}
	log.Printf("devfile: removed %s", dir)
	return err
}

// dirHandler serves /dev/hub itself. It is a resmgr.DirHandler whose
// entries are the sensors, and it creates and removes them.
type dirHandler struct{ s hub.Sensors }

func (d dirHandler) Stat(ctx context.Context) (resmgr.Info, error) {
	return resmgr.Info{Mode: os.ModeDir | 0755, ModTime: time.Now()}, nil
}

// Open is called when a program opens the directory to list it. The
// Server lists it with ReadDir, so no File is needed.
func (d dirHandler) Open(ctx context.Context, req *resmgr.OpenRequest) (resmgr.File, error) {
	return nil, nil
}

func (d dirHandler) Lookup(ctx context.Context, name string) (resmgr.Handler, error) {
	if name == ListName {
		return listHandler{d.s}, nil
	}
	if _, ok := d.s.Get(name); !ok {
		return nil, syscall.ENOENT
	}
	return sensorHandler{d.s, name}, nil
}

// ReadDir lists the sensors as they are now. resmgr calls it once for each
// pass of a program over the directory, so a listing is consistent even
// while sensors come and go.
func (d dirHandler) ReadDir(ctx context.Context) ([]resmgr.DirEntry, error) {
	names, _ := d.s.Names()
	ents := []resmgr.DirEntry{{Name: ListName}}
	for _, n := range names {
		if n != ListName {
			ents = append(ents, resmgr.DirEntry{Name: n})
		}
	}
	return ents, nil
}

// Create is called for an open with O_CREAT of a name that is not there.
// The command "echo 3 > /dev/hub/new" makes such an open. The sensor is
// created by the write that follows.
func (d dirHandler) Create(ctx context.Context, name string, perm os.FileMode) (resmgr.Handler, error) {
	if !hub.ValidName(name) || name == ListName {
		return nil, syscall.EINVAL
	}
	return sensorHandler{d.s, name}, nil
}

// Remove is called for rm /dev/hub/NAME.
func (d dirHandler) Remove(ctx context.Context, name string) error {
	if name == ListName {
		return syscall.EPERM
	}
	if !d.s.Remove(name) {
		return syscall.ENOENT
	}
	return nil
}

// sensorHandler serves /dev/hub/NAME, which holds the value as one line
// of text.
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

// set handles a write, whose text is a number.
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

// listHandler serves /dev/hub/sensors, which has one line per sensor.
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

// set handles a write, whose text is NAME=VALUE.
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

// format prints a value the way the other interfaces do. It prints the
// shortest text that reads back as the same number, so 21.5 and not
// 21.500000.
func format(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }

// file is one open of a sensor file or of the list. resmgr calls its
// methods one at a time, so it needs no lock.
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

// Write takes whole lines. Every write(2) is one or more lines, because
// echo and printf write a line in one call. A line that is not understood
// fails the write with EINVAL, so "echo high > /dev/hub/temp" reports an
// error.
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
