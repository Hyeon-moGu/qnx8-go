// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

// Gostats is a QNX resource manager written in Go. It publishes the state
// of the Go runtime it runs in as a file, by default /dev/gostats:
//
//	# cat /dev/gostats
//	goroutines: 4
//	heap in use: 409600 bytes
//	gc cycles: 0
//	uptime: 2.5s
//	GOMAXPROCS: 3
//
// Writing a command to the file acts on the runtime:
//
//	echo gc > /dev/gostats     runs runtime.GC()
//	echo quit > /dev/gostats   removes the file and exits
//
// Each open sees a snapshot taken when it was opened, so a reader such as
// cat gets one consistent text however it splits its reads. Gostats also
// exits cleanly, removing the file, on SIGTERM or SIGINT.
//
// Usage:
//
//	gostats [-path PATH] [-trace]
//
// With -trace every message the server receives is logged to standard
// error, which shows what each program sends.
package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/resmgr"
)

type stats struct {
	start time.Time
	quit  chan struct{}
}

func (s *stats) text() []byte {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	var b bytes.Buffer
	fmt.Fprintf(&b, "goroutines: %d\n", runtime.NumGoroutine())
	fmt.Fprintf(&b, "heap in use: %d bytes\n", ms.HeapInuse)
	fmt.Fprintf(&b, "gc cycles: %d\n", ms.NumGC)
	fmt.Fprintf(&b, "uptime: %v\n", time.Since(s.start).Round(time.Millisecond))
	fmt.Fprintf(&b, "GOMAXPROCS: %d\n", runtime.GOMAXPROCS(0))
	return b.Bytes()
}

func (s *stats) Open(ctx context.Context, req *resmgr.OpenRequest) (resmgr.File, error) {
	return &file{s: s, snap: s.text()}, nil
}

func (s *stats) Stat(ctx context.Context) (resmgr.Info, error) {
	return resmgr.Info{Mode: 0644, Size: int64(len(s.text())), ModTime: time.Now()}, nil
}

type file struct {
	s    *stats
	snap []byte
}

func (f *file) Read(ctx context.Context, p []byte, off int64) (int, error) {
	if off >= int64(len(f.snap)) {
		return 0, nil
	}
	return copy(p, f.snap[off:]), nil
}

func (f *file) Write(ctx context.Context, p []byte, off int64) (int, error) {
	switch cmd := strings.TrimSpace(string(p)); cmd {
	case "gc":
		runtime.GC()
		log.Printf("runtime.GC() done")
	case "quit":
		log.Printf("quit requested")
		select {
		case f.s.quit <- struct{}{}:
		default:
		}
	default:
		return 0, syscall.EINVAL
	}
	return len(p), nil
}

func (f *file) Close() error { return nil }

func main() {
	path := flag.String("path", "/dev/gostats", "path to register")
	trace := flag.Bool("trace", false, "log every message received")
	flag.Parse()
	log.SetFlags(0)
	log.SetPrefix("gostats: ")

	s := &stats{start: time.Now(), quit: make(chan struct{}, 1)}
	var opts resmgr.Options
	if *trace {
		opts.Trace = func(line string) { log.Print("rx ", line) }
	}
	srv, err := resmgr.Register(*path, s, &opts)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("serving %s (pid %d)", *path, os.Getpid())
	served := make(chan error, 1)
	go func() { served <- srv.Serve() }()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	select {
	case got := <-sig:
		log.Printf("%v received", got)
	case <-s.quit:
	case err := <-served:
		log.Fatalf("Serve: %v", err)
	}
	if err := srv.Close(); err != nil {
		log.Fatal(err)
	}
	if err := <-served; err != nil {
		log.Fatal(err)
	}
	log.Printf("removed %s, exiting", *path)
}
