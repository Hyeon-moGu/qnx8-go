// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

// Command goclient checks that goroutines waiting in the Go runtime's
// network poller for a descriptor whose server process dies return with an
// error instead of waiting for good. It is the Go counterpart of
// cclient.c, which shows what the system gives a waiting C program. There
// a blocking read() gets ESRCH immediately, and every later call on the
// descriptor gets EBADF.
//
// Usage:
//
//	goclient SERVER...              the check, against each SERVER
//	goclient -stress D SERVER...    the stress test, for the duration D
//
// SERVER is a server of this directory, one of these:
//
//   - sd-cserver, built from cserver.c with QNX's C framework
//   - sd-goserver, built from goserver with package resmgr
//
// goclient runs it as SERVER PATH [OPTION], where PATH is
// /dev/nto2-sdeath-<pid>-<n>. It waits until PATH exists, and later kills
// the server with SIGKILL and reaps it. Files are opened with os.OpenFile,
// which puts them into the poller. Run goclient as root, because the
// servers register a path.
//
// The check prints one line per case and server with "ok", "FAIL" or
// "skip". It exits with status 1 if a case failed. The cases are:
//
//	read      a Read without a deadline, blocked when the server is killed,
//	          returns an error within 2 s of the kill
//	deadline  a Read with a deadline 10 s after the kill does the same,
//	          rather than return at its deadline
//	write     a Write blocked on a full path (server option limit=16)
//	          returns an error within 2 s of the kill
//	close     each of these files can then be closed (Close returns nil or
//	          EBADF) and its descriptor is free afterwards
//	armfirst  with GOMAXPROCS 1, the last Read on a file timed out while its
//	          input arm was in place. A Read after the server died arms
//	          before it reads. internal/poll waits first while every P is
//	          busy. The Read returns the system's error EBADF within 2 s,
//	          not ErrNotPollable.
//	armstall  a Read whose arm is in progress when the server dies returns
//	          EBADF within 2 s of the kill. The server option stallnotify
//	          leaves arms without a reply. Only cserver.c has it, and the
//	          case is skipped for a server that refuses the option.
//
// The stress test repeats these steps for the duration D, alternating the
// servers:
//
//  1. Start a server.
//  2. Open its path from 6 goroutines. Half of them read without a
//     deadline. The other half read with deadlines that expire every 20 to
//     200 ms and are set again.
//  3. Kill the server at a random moment 0 to 300 ms after its path
//     appeared.
//  4. Check that every reader returns within 2 s of the kill with EBADF or
//     ESRCH and closes its file.
//
// Meanwhile other goroutines exchange data over pipes and TCP connections
// that they open and close all the time. The numbers of dead descriptors
// are then reused while death pulses may be in flight. These goroutines
// must see no error and must keep making progress. At the end the numbers
// of goroutines and of open descriptors must be those of the start.
//
// The stress test prints a failure line for each problem, then a summary
// line. It exits with status 1 on a failure.
//
// Build it in qnx/tests/serverdeath with this command:
//
//	GOOS=qnx CGO_ENABLED=0 go build ./goclient
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	within = 2 * time.Second // a waiter must return this soon after the kill
	giveUp = 5 * time.Second // and is reported as still blocked after this
)

var failed atomic.Bool

func report(status, server, name, format string, args ...any) {
	if status == "FAIL" {
		failed.Store(true)
	}
	fmt.Printf("%-4s %s %s: %s\n", status, server, name, fmt.Sprintf(format, args...))
}

// describe formats an error with its errno, or the sentinel it matches.
func describe(err error) string {
	if err == nil {
		return "no error"
	}
	s := err.Error()
	var errno syscall.Errno
	switch {
	case errors.As(err, &errno):
		s += fmt.Sprintf(" [errno %d]", int(errno))
	case errors.Is(err, os.ErrDeadlineExceeded):
		s += " [os.ErrDeadlineExceeded]"
	case errors.Is(err, os.ErrClosed):
		s += " [os.ErrClosed]"
	}
	return s
}

// systemError reports whether err is what the system reports for a
// descriptor whose server has gone. That is EBADF, or ESRCH for a call in
// progress when it went.
func systemError(err error) bool {
	return errors.Is(err, syscall.EBADF) || errors.Is(err, syscall.ESRCH)
}

// A server is a running server process.
type server struct {
	name     string // base name of the binary
	path     string
	cmd      *exec.Cmd
	out      bytes.Buffer // its output
	done     chan error   // cmd.Wait's result
	killedAt time.Time
}

var serial atomic.Int32

// errOption is returned by startServer when the server refused an option.
var errOption = errors.New("server refused the option")

// startServer starts bin with a new path and the options, and waits until
// the path exists.
func startServer(bin string, opts ...string) (*server, error) {
	s := &server{
		name: filepath.Base(bin),
		path: fmt.Sprintf("/dev/nto2-sdeath-%d-%d", os.Getpid(), serial.Add(1)),
		done: make(chan error, 1),
	}
	s.cmd = exec.Command(bin, append([]string{s.path}, opts...)...)
	s.cmd.Stdout, s.cmd.Stderr = &s.out, &s.out
	if err := s.cmd.Start(); err != nil {
		return nil, err
	}
	go func() { s.done <- s.cmd.Wait() }()
	t0 := time.Now()
	for {
		if _, err := os.Stat(s.path); err == nil {
			return s, nil
		}
		select {
		case err := <-s.done:
			if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 2 && len(opts) > 0 {
				return nil, errOption
			}
			return nil, fmt.Errorf("%s exited before %s appeared (%v): %q", s.name, s.path, err, s.out.String())
		case <-time.After(5 * time.Millisecond):
		}
		if time.Since(t0) > 10*time.Second {
			s.kill()
			return nil, fmt.Errorf("%s did not appear in 10 s", s.path)
		}
	}
}

// kill kills the server with SIGKILL and waits until it is reaped.
func (s *server) kill() {
	s.killedAt = time.Now()
	s.cmd.Process.Kill()
	<-s.done
}

// openPolled opens path and checks that the file is in the poller.
// SetDeadline fails with os.ErrNoDeadline otherwise. It returns the
// file and its descriptor number. The number is taken with Control, which
// leaves the file non-blocking, unlike Fd.
func openPolled(path string, flag int) (*os.File, int, error) {
	f, err := os.OpenFile(path, flag, 0)
	if err != nil {
		return nil, -1, err
	}
	if err := f.SetDeadline(time.Time{}); err != nil {
		f.Close()
		return nil, -1, fmt.Errorf("%s is not in the poller: %v", path, err)
	}
	fd := -1
	if rc, err := f.SyscallConn(); err == nil {
		rc.Control(func(s uintptr) { fd = int(s) })
	}
	return f, fd, nil
}

// A ret is what a blocked call returned, and when.
type ret struct {
	err error
	at  time.Time
}

// await waits for the result of a call blocked when s was killed and
// reports it as case name. The case passes with an error within 2 s of the
// kill that matches want if want is not nil.
func await(s *server, name string, c <-chan ret, want func(error) bool, wantText string) {
	select {
	case r := <-c:
		d := r.at.Sub(s.killedAt)
		switch {
		case r.err == nil:
			report("FAIL", s.name, name, "returned no error, %d ms after the kill", d.Milliseconds())
		case errors.Is(r.err, os.ErrDeadlineExceeded):
			report("FAIL", s.name, name, "returned at its deadline, %d ms after the kill: %s", d.Milliseconds(), describe(r.err))
		case d > within:
			report("FAIL", s.name, name, "returned %d ms after the kill, later than %v: %s", d.Milliseconds(), within, describe(r.err))
		case want != nil && !want(r.err):
			report("FAIL", s.name, name, "returned %s %d ms after the kill, want %s", describe(r.err), d.Milliseconds(), wantText)
		default:
			report("ok", s.name, name, "returned %s %d ms after the kill", describe(r.err), d.Milliseconds())
		}
	case <-time.After(time.Until(s.killedAt.Add(giveUp))):
		report("FAIL", s.name, name, "still blocked %v after the kill", giveUp)
	}
}

// freed reports whether descriptor fd is free within a second. A reader
// still blocked in the poller holds the descriptor until Close has woken
// it.
func freed(fd int) bool {
	for t0 := time.Now(); time.Since(t0) < time.Second; time.Sleep(10 * time.Millisecond) {
		if !fdOpen(fd) {
			return true
		}
	}
	return false
}

// closeFiles closes the files and checks that their descriptors are free
// afterwards.
func closeFiles(name string, fs []*os.File, fds []int) {
	var notes []string
	ok := true
	for i, f := range fs {
		err := f.Close()
		if err != nil && !errors.Is(err, syscall.EBADF) {
			ok = false
		}
		free := freed(fds[i])
		if !free {
			ok = false
		}
		notes = append(notes, fmt.Sprintf("fd %d: Close %s, then %s", fds[i], describe(err), map[bool]string{true: "free", false: "STILL OPEN"}[free]))
	}
	status := "ok"
	if !ok {
		status = "FAIL"
	}
	report(status, name, "close", "%s", strings.Join(notes, "; "))
}

// check runs the cases against the server binary bin.
func check(bin string) {
	name := filepath.Base(bin)
	setup := func(err error) bool {
		if err != nil {
			report("FAIL", name, "setup", "%v", err)
			return false
		}
		return true
	}

	// The cases read, deadline, write and close use one server for the
	// readers and one with a limit for the writer. Both are killed
	// together.
	rs, err := startServer(bin)
	if !setup(err) {
		return
	}
	ws, err := startServer(bin, "limit=16")
	if !setup(err) {
		rs.kill()
		return
	}
	f1, fd1, err1 := openPolled(rs.path, os.O_RDONLY)
	f2, fd2, err2 := openPolled(rs.path, os.O_RDONLY)
	f3, fd3, err3 := openPolled(ws.path, os.O_WRONLY)
	if err := errors.Join(err1, err2, err3); err != nil {
		setup(err)
		rs.kill()
		ws.kill()
		return
	}
	if n, err := f3.Write(make([]byte, 16)); n != 16 || err != nil {
		setup(fmt.Errorf("filling %s: wrote %d, %v", ws.path, n, err))
		rs.kill()
		ws.kill()
		return
	}
	c1, c2, c3 := make(chan ret, 1), make(chan ret, 1), make(chan ret, 1)
	go func() {
		_, err := f1.Read(make([]byte, 16))
		c1 <- ret{err, time.Now()}
	}()
	f2.SetReadDeadline(time.Now().Add(time.Second + 10*time.Second))
	go func() {
		_, err := f2.Read(make([]byte, 16))
		c2 <- ret{err, time.Now()}
	}()
	go func() {
		_, err := f3.Write([]byte{1})
		c3 <- ret{err, time.Now()}
	}()
	time.Sleep(time.Second)
	for _, c := range []struct {
		name string
		c    chan ret
	}{{"read", c1}, {"deadline", c2}, {"write", c3}} {
		select {
		case r := <-c.c:
			setup(fmt.Errorf("%s returned before the kill: %s", c.name, describe(r.err)))
			c.c <- r
		default:
		}
	}
	rs.kill()
	ws.kill()
	await(rs, "read", c1, nil, "")
	await(rs, "deadline", c2, nil, "")
	await(ws, "write", c3, nil, "")
	closeFiles(name, []*os.File{f1, f2, f3}, []int{fd1, fd2, fd3})

	// armfirst.
	func() {
		defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
		s, err := startServer(bin)
		if !setup(err) {
			return
		}
		f, fd, err := openPolled(s.path, os.O_RDONLY)
		if !setup(err) {
			s.kill()
			return
		}
		f.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		if _, err := f.Read(make([]byte, 16)); !errors.Is(err, os.ErrDeadlineExceeded) {
			setup(fmt.Errorf("armfirst: the first Read returned %s, want a timeout", describe(err)))
		}
		s.kill()
		time.Sleep(300 * time.Millisecond)
		f.SetReadDeadline(time.Now().Add(giveUp))
		t0 := time.Now()
		_, err = f.Read(make([]byte, 16))
		d := time.Since(t0)
		switch {
		case !errors.Is(err, syscall.EBADF):
			report("FAIL", name, "armfirst", "the Read 300 ms after the kill returned %s after %d ms, want EBADF", describe(err), d.Milliseconds())
		case d > within:
			report("FAIL", name, "armfirst", "the Read 300 ms after the kill returned %s after %d ms, later than %v", describe(err), d.Milliseconds(), within)
		default:
			report("ok", name, "armfirst", "the Read 300 ms after the kill returned %s after %d ms", describe(err), d.Milliseconds())
		}
		if err := f.Close(); err != nil && !errors.Is(err, syscall.EBADF) || !freed(fd) {
			report("FAIL", name, "armfirst", "close: %s, descriptor %d free afterwards: %v", describe(err), fd, !fdOpen(fd))
		}
	}()

	// armstall.
	s, err := startServer(bin, "stallnotify")
	if err == errOption {
		report("skip", name, "armstall", "the server has no option stallnotify")
		return
	}
	if !setup(err) {
		return
	}
	f, fd, err := openPolled(s.path, os.O_RDONLY)
	if !setup(err) {
		s.kill()
		return
	}
	c := make(chan ret, 1)
	go func() {
		_, err := f.Read(make([]byte, 16))
		c <- ret{err, time.Now()}
	}()
	time.Sleep(time.Second)
	select {
	case r := <-c:
		setup(fmt.Errorf("armstall: Read returned before the kill: %s", describe(r.err)))
		c <- r
	default:
	}
	s.kill()
	await(s, "armstall", c, func(err error) bool { return errors.Is(err, syscall.EBADF) }, "EBADF")
	if err := f.Close(); err != nil && !errors.Is(err, syscall.EBADF) || !freed(fd) {
		report("FAIL", name, "armstall", "close: %s, descriptor %d free afterwards: %v", describe(err), fd, !fdOpen(fd))
	}
}

// background is the unrelated I/O of the stress test.
type background struct {
	stop     chan struct{}
	wg       sync.WaitGroup
	pipes    atomic.Int64 // pipe transfers
	conns    atomic.Int64 // TCP connections opened, used and closed
	trips    atomic.Int64 // round trips on the long-lived connection
	nerr     atomic.Int64
	mu       sync.Mutex
	firstErr []string
}

func (b *background) fail(format string, args ...any) {
	if b.nerr.Add(1) <= 5 {
		b.mu.Lock()
		b.firstErr = append(b.firstErr, fmt.Sprintf(format, args...))
		b.mu.Unlock()
	}
}

func (b *background) stopped() bool {
	select {
	case <-b.stop:
		return true
	default:
		return false
	}
}

// pipeLoop sends 4 KiB through a new pipe, again and again.
func (b *background) pipeLoop() {
	defer b.wg.Done()
	chunk := bytes.Repeat([]byte("p"), 256)
	for !b.stopped() {
		r, w, err := os.Pipe()
		if err != nil {
			b.fail("pipe: %v", err)
			return
		}
		werr := make(chan error, 1)
		go func() {
			var err error
			for i := 0; i < 16 && err == nil; i++ {
				_, err = w.Write(chunk)
			}
			if cerr := w.Close(); err == nil {
				err = cerr
			}
			werr <- err
		}()
		n, err := io.Copy(io.Discard, r)
		if err != nil || n != 16*256 {
			b.fail("pipe read: %d bytes, %v", n, err)
		}
		if err := <-werr; err != nil {
			b.fail("pipe write: %v", err)
		}
		if err := r.Close(); err != nil {
			b.fail("pipe close: %v", err)
		}
		b.pipes.Add(1)
	}
}

// connLoop opens a TCP connection, makes 8 round trips on it and closes
// it, again and again.
func (b *background) connLoop(l net.Listener) {
	defer b.wg.Done()
	msg := bytes.Repeat([]byte("c"), 32)
	buf := make([]byte, 32)
	for !b.stopped() {
		c, err := net.Dial("tcp", l.Addr().String())
		if err != nil {
			b.fail("dial: %v", err)
			return
		}
		s, err := l.Accept()
		if err != nil {
			b.fail("accept: %v", err)
			c.Close()
			return
		}
		for i := 0; i < 8; i++ {
			if _, err := c.Write(msg); err != nil {
				b.fail("conn write: %v", err)
				break
			}
			if _, err := io.ReadFull(s, buf); err != nil {
				b.fail("conn read: %v", err)
				break
			}
			if _, err := s.Write(buf); err != nil {
				b.fail("conn write back: %v", err)
				break
			}
			if _, err := io.ReadFull(c, buf); err != nil || !bytes.Equal(buf, msg) {
				b.fail("conn read back: %q, %v", buf, err)
				break
			}
		}
		if err := c.Close(); err != nil {
			b.fail("conn close: %v", err)
		}
		if err := s.Close(); err != nil {
			b.fail("conn close: %v", err)
		}
		b.conns.Add(1)
	}
}

// pingLoop makes round trips on one long-lived TCP connection with pauses
// of up to 3 ms, so that its reader is usually parked in the poller.
func (b *background) pingLoop(l net.Listener) {
	defer b.wg.Done()
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		b.fail("ping dial: %v", err)
		return
	}
	s, err := l.Accept()
	if err != nil {
		b.fail("ping accept: %v", err)
		c.Close()
		return
	}
	echoed := make(chan struct{})
	go func() {
		defer close(echoed)
		if _, err := io.Copy(s, s); err != nil {
			b.fail("ping echo: %v", err)
		}
		s.Close()
	}()
	msg := []byte("12345678")
	buf := make([]byte, 8)
	for !b.stopped() {
		time.Sleep(time.Duration(rand.IntN(3000)) * time.Microsecond)
		if _, err := c.Write(msg); err != nil {
			b.fail("ping write: %v", err)
			break
		}
		if _, err := io.ReadFull(c, buf); err != nil || !bytes.Equal(buf, msg) {
			b.fail("ping read: %q, %v", buf, err)
			break
		}
		b.trips.Add(1)
	}
	c.Close()
	<-echoed
}

// watch reports a background loop that made no progress for 5 s.
func (b *background) watch() {
	defer b.wg.Done()
	last := [3]int64{-1, -1, -1}
	since := time.Now()
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-b.stop:
			return
		case <-t.C:
		}
		now := [3]int64{b.pipes.Load(), b.conns.Load(), b.trips.Load()}
		if now[0] > last[0] && now[1] > last[1] && now[2] > last[2] {
			last, since = now, time.Now()
		} else if time.Since(since) > 5*time.Second {
			b.fail("no progress for 5 s: pipes %d, connections %d, round trips %d", now[0], now[1], now[2])
			last, since = now, time.Now()
		}
	}
}

// A readerResult is how a stress reader ended.
type readerResult struct {
	open bool // false if the open failed
	err  error
	at   time.Time
}

// reader opens path and reads until a Read fails with something other
// than a timeout. If deadlines is set, it sets a deadline 20 to 200 ms
// ahead before each Read. It then closes the file.
func reader(path string, deadlines bool, res chan<- readerResult) {
	f, err := os.OpenFile(path, os.O_RDONLY, 0)
	if err != nil {
		res <- readerResult{false, err, time.Now()}
		return
	}
	buf := make([]byte, 16)
	for {
		if deadlines {
			f.SetReadDeadline(time.Now().Add(time.Duration(20+rand.IntN(180)) * time.Millisecond))
		}
		_, err := f.Read(buf)
		if deadlines && errors.Is(err, os.ErrDeadlineExceeded) {
			continue
		}
		if err == nil {
			err = errors.New("read data that was never written")
		}
		at := time.Now()
		f.Close()
		res <- readerResult{true, err, at}
		return
	}
}

func stress(d time.Duration, bins []string) {
	const nreaders = 6
	g0, fds0 := runtime.NumGoroutine(), openFDs()
	l1, err1 := net.Listen("tcp", "127.0.0.1:0")
	l2, err2 := net.Listen("tcp", "127.0.0.1:0")
	if err := errors.Join(err1, err2); err != nil {
		report("FAIL", "stress", "setup", "listen: %v", err)
		return
	}
	b := &background{stop: make(chan struct{})}
	b.wg.Add(5)
	go b.pipeLoop()
	go b.pipeLoop()
	go b.connLoop(l1)
	go b.pingLoop(l2)
	go b.watch()

	var (
		rounds    = map[string]int{}
		readers   int
		opened    int
		lat       []time.Duration
		kinds     = map[string]int{}
		abandoned bool
	)
	end := time.Now().Add(d)
	for round := 1; time.Now().Before(end) && !abandoned; round++ {
		bin := bins[(round-1)%len(bins)]
		s, err := startServer(bin)
		if err != nil {
			report("FAIL", "stress", "setup", "round %d: %v", round, err)
			break
		}
		rounds[s.name]++
		res := make(chan readerResult, nreaders)
		for i := 0; i < nreaders; i++ {
			go reader(s.path, i%2 == 1, res)
		}
		time.Sleep(time.Duration(rand.IntN(300)) * time.Millisecond)
		s.kill()
		timeout := time.After(giveUp)
		for got := 0; got < nreaders; got++ {
			var r readerResult
			select {
			case r = <-res:
			case <-timeout:
				report("FAIL", "stress", s.name, "round %d: %d of %d readers still blocked %v after the kill", round, nreaders-got, nreaders, giveUp)
				abandoned = true
			}
			if abandoned {
				break
			}
			readers++
			dt := r.at.Sub(s.killedAt)
			switch {
			case dt < 0 && !r.open:
				report("FAIL", "stress", s.name, "round %d: open failed before the kill: %s", round, describe(r.err))
			case dt < 0:
				report("FAIL", "stress", s.name, "round %d: a reader returned before the kill: %s", round, describe(r.err))
			case !r.open:
				kinds["open failed after the kill"]++
			default:
				opened++
				lat = append(lat, dt)
				var errno syscall.Errno
				if errors.As(r.err, &errno) {
					kinds[errnoName(errno)]++
				} else {
					kinds[r.err.Error()]++
				}
				if dt > within {
					report("FAIL", "stress", s.name, "round %d: a reader returned %d ms after the kill: %s", round, dt.Milliseconds(), describe(r.err))
				}
				if !systemError(r.err) {
					report("FAIL", "stress", s.name, "round %d: a reader returned %s, want EBADF or ESRCH", round, describe(r.err))
				}
			}
		}
	}
	close(b.stop)
	b.wg.Wait()
	l1.Close()
	l2.Close()

	if abandoned {
		fmt.Println("stress: abandoned; goroutines and descriptors not counted")
		return
	}
	g1 := runtime.NumGoroutine()
	for t0 := time.Now(); g1 != g0 && time.Since(t0) < 2*time.Second; g1 = runtime.NumGoroutine() {
		time.Sleep(10 * time.Millisecond)
	}
	fds1 := openFDs()
	for _, e := range b.firstErr {
		report("FAIL", "stress", "background", "%s", e)
	}
	if n := b.nerr.Load(); n > int64(len(b.firstErr)) {
		report("FAIL", "stress", "background", "and %d more errors", n-int64(len(b.firstErr)))
	}
	if g1 != g0 {
		report("FAIL", "stress", "goroutines", "%d at the start, %d at the end", g0, g1)
	}
	if !slices.Equal(fds0, fds1) {
		report("FAIL", "stress", "descriptors", "open at the start %v, at the end %v", fds0, fds1)
	}
	slices.Sort(lat)
	var med, max time.Duration
	if len(lat) > 0 {
		med, max = lat[len(lat)/2], lat[len(lat)-1]
	}
	var rs, ks []string
	for _, k := range slices.Sorted(maps.Keys(rounds)) {
		rs = append(rs, fmt.Sprintf("%d %s", rounds[k], k))
	}
	for _, k := range slices.Sorted(maps.Keys(kinds)) {
		ks = append(ks, fmt.Sprintf("%s %d", k, kinds[k]))
	}
	status := "ok"
	if failed.Load() {
		status = "FAIL"
	}
	fmt.Printf("stress: %v, %s rounds; %d readers, %d of them opened the path and returned after the kill in median %.1f ms, at most %.1f ms (%s); background: %d pipe transfers, %d TCP connections, %d round trips, %d errors; goroutines %d at the start, %d at the end; descriptors open %d at the start, %d at the end: %s\n",
		d, strings.Join(rs, " and "), readers, opened, ms(med), ms(max), strings.Join(ks, ", "),
		b.pipes.Load(), b.conns.Load(), b.trips.Load(), b.nerr.Load(), g0, g1, len(fds0), len(fds1), status)
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func errnoName(e syscall.Errno) string {
	switch e {
	case syscall.EBADF:
		return "EBADF"
	case syscall.ESRCH:
		return "ESRCH"
	}
	return fmt.Sprintf("errno %d (%v)", int(e), e)
}

func main() {
	d := flag.Duration("stress", 0, "run the stress test for this long instead of the check")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: goclient [-stress D] SERVER...")
		os.Exit(2)
	}
	flag.Parse()
	if flag.NArg() == 0 {
		flag.Usage()
	}
	fmt.Printf("# goclient (%s, qnx/%s, GOMAXPROCS %d)\n", runtime.Version(), runtime.GOARCH, runtime.GOMAXPROCS(0))
	if *d > 0 {
		stress(*d, flag.Args())
	} else {
		for _, bin := range flag.Args() {
			check(bin)
		}
	}
	if failed.Load() {
		os.Exit(1)
	}
}
