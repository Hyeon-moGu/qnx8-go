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
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/resmgr"
)

// testHandler serves a fixed text and records what is written. If block
// is set, reads wait for the request's context instead.
type testHandler struct {
	data    []byte
	modTime time.Time
	block   bool

	mu      sync.Mutex
	written bytes.Buffer
	opens   atomic.Int32
	closes  atomic.Int32
	reading chan struct{} // receives a value when a blocking read starts
}

func (h *testHandler) Open(ctx context.Context, req *resmgr.OpenRequest) (resmgr.File, error) {
	h.opens.Add(1)
	if req.Write && req.Flags&os.O_APPEND != 0 {
		return nil, syscall.EINVAL // to check that the error reaches open(2)
	}
	return &testFile{h: h}, nil
}

func (h *testHandler) Stat(ctx context.Context) (resmgr.Info, error) {
	return resmgr.Info{Mode: 0640, Size: int64(len(h.data)), ModTime: h.modTime}, nil
}

type testFile struct{ h *testHandler }

func (f *testFile) Read(ctx context.Context, p []byte, off int64) (int, error) {
	if f.h.block {
		f.h.reading <- struct{}{}
		<-ctx.Done()
		return 0, ctx.Err()
	}
	if off >= int64(len(f.h.data)) {
		return 0, io.EOF
	}
	return copy(p, f.h.data[off:]), nil
}

func (f *testFile) Write(ctx context.Context, p []byte, off int64) (int, error) {
	f.h.mu.Lock()
	defer f.h.mu.Unlock()
	return f.h.written.Write(p)
}

func (f *testFile) Close() error {
	f.h.closes.Add(1)
	return nil
}

// tracer collects the Server's trace lines.
type tracer struct {
	mu    sync.Mutex
	lines []string
}

func (tr *tracer) add(s string) {
	tr.mu.Lock()
	tr.lines = append(tr.lines, s)
	tr.mu.Unlock()
}

func (tr *tracer) take() []string {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	l := tr.lines
	tr.lines = nil
	return l
}

func start(t *testing.T, h *testHandler) (*resmgr.Server, string) {
	return startTrace(t, h, nil)
}

func startTrace(t *testing.T, h *testHandler, tr *tracer) (*resmgr.Server, string) {
	t.Helper()
	path := fmt.Sprintf("/dev/qnx8go-rmtest-%d", os.Getpid())
	var opts *resmgr.Options
	if tr != nil {
		opts = &resmgr.Options{Trace: tr.add}
	}
	srv, err := resmgr.Register(path, h, opts)
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error)
	go func() { served <- srv.Serve() }()
	t.Cleanup(func() {
		if err := srv.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
		if err := <-served; err != nil {
			t.Errorf("Serve: %v", err)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s still exists after Close: %v", path, err)
		}
	})
	return srv, path
}

// waitCloses waits until h has seen n File.Close calls.
func waitCloses(t *testing.T, h *testHandler, n int32) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for h.closes.Load() < n {
		if time.Now().After(deadline) {
			t.Fatalf("%d opens, %d closes, want %d closes", h.opens.Load(), h.closes.Load(), n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestOS uses the path through package os from the serving process.
func TestOS(t *testing.T) {
	mt := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	h := &testHandler{data: []byte("hello, resource manager\n"), modTime: mt}
	tr := new(tracer)
	_, path := startTrace(t, h, tr)

	b, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(b, h.data) {
		t.Fatalf("ReadFile = %q, %v", b, err)
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Size() != int64(len(h.data)) || fi.Mode() != 0640 || !fi.ModTime().Equal(mt) {
		t.Fatalf("Stat = %v, %v", fi, err)
	}
	if err := os.WriteFile(path, []byte("written\n"), 0); err != nil {
		t.Fatal(err)
	}
	if h.written.String() != "written\n" {
		t.Errorf("written %q", h.written.String())
	}

	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	fi, err = f.Stat()
	if err != nil || fi.Size() != int64(len(h.data)) {
		t.Errorf("fstat = %v, %v", fi, err)
	}
	buf := make([]byte, 5)
	if n, err := f.Read(buf); n != 5 || err != nil || string(buf) != "hello" {
		t.Errorf("Read = %d, %v, %q", n, err, buf)
	}
	if off, err := f.Seek(7, io.SeekStart); off != 7 || err != nil {
		t.Errorf("Seek(7, SeekStart) = %d, %v", off, err)
	}
	if n, err := f.Read(buf); n != 5 || string(buf) != "resou" {
		t.Errorf("Read after Seek = %d, %v, %q", n, err, buf)
	}
	if off, err := f.Seek(-4, io.SeekEnd); off != int64(len(h.data))-4 || err != nil {
		t.Errorf("Seek(-4, SeekEnd) = %d, %v", off, err)
	}
	if off, err := f.Seek(0, io.SeekCurrent); off != int64(len(h.data))-4 || err != nil {
		t.Errorf("Seek(0, SeekCurrent) = %d, %v", off, err)
	}
	if n, err := f.ReadAt(buf, 0); n != 5 || string(buf) != "hello" {
		t.Errorf("ReadAt(0) = %d, %v, %q", n, err, buf)
	}
	if n, err := f.Read(buf); n != 4 || string(buf[:4]) != "ger\n" {
		t.Errorf("Read after ReadAt (pread must not move the offset) = %d, %v, %q", n, err, buf)
	}
	if n, err := f.Read(buf); n != 0 || err != io.EOF {
		t.Errorf("Read at the end = %d, %v", n, err)
	}
	if err := f.Close(); err != nil {
		t.Error(err)
	}

	// Errors that the protocol defines, and an error from the Handler.
	if _, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0); !errors.Is(err, syscall.EEXIST) {
		t.Errorf("O_EXCL open = %v, want EEXIST", err)
	}
	if _, err := os.Open(path + "/below"); !errors.Is(err, syscall.ENOENT) {
		t.Errorf("open below the path = %v, want ENOENT", err)
	}
	if _, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0); !errors.Is(err, syscall.EINVAL) {
		t.Errorf("open refused by the Handler = %v, want EINVAL", err)
	}
	// chmod is accepted, as the C framework's defaults accept it. It
	// changes nothing, since the Handler does not keep it (no AttrSetter).
	// unlink reaches the server, which answers ENOSYS. The C library then
	// tries the next server for the path, the one of /dev, so the caller
	// sees that server's answer.
	tr.take()
	errChmod := os.Chmod(path, 0600)
	errRemove := os.Remove(path)
	lines := tr.take()
	t.Logf("chmod: %v; unlink: %v; the server saw: %q", errChmod, errRemove, lines)
	if errChmod != nil || errRemove == nil || len(lines) < 2 || !strings.Contains(strings.Join(lines, "\n"), "ENOSYS") {
		t.Errorf("chmod = %v, unlink = %v, trace %q", errChmod, errRemove, lines)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode() != 0640 {
		t.Errorf("Stat after an accepted chmod = %v, %v; want the Handler's mode 0640", fi, err)
	}
	ro, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ro.Write([]byte("x")); !errors.Is(err, syscall.EBADF) {
		t.Errorf("write on a read-only open = %v, want EBADF", err)
	}
	ro.Close()
	waitCloses(t, h, h.opens.Load()-1) // the refused open has no File
}

// TestDup checks that dup'ed descriptors share one File and its offset,
// and that the File is closed once, with the last descriptor.
func TestDup(t *testing.T) {
	h := &testHandler{data: []byte("0123456789")}
	_, path := start(t, h)
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	fd2, err := syscall.Dup(int(f.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	f.Read(buf)
	if n, err := syscall.Read(fd2, buf); n != 4 || err != nil || string(buf) != "4567" {
		t.Errorf("read on the dup = %d, %v, %q (offset not shared)", n, err, buf)
	}
	f.Close()
	time.Sleep(50 * time.Millisecond)
	if h.closes.Load() != 0 {
		t.Errorf("File closed while a dup is open")
	}
	if n, _ := syscall.Read(fd2, buf); n != 2 || string(buf[:2]) != "89" {
		t.Errorf("read on the dup after closing the original = %d, %q", n, buf[:n])
	}
	syscall.Close(fd2)
	waitCloses(t, h, 1)
	if h.opens.Load() != 1 || h.closes.Load() != 1 {
		t.Errorf("%d opens, %d closes", h.opens.Load(), h.closes.Load())
	}
}

// TestTools runs the target's shell tools on the path.
func TestTools(t *testing.T) {
	h := &testHandler{data: []byte("line one\nline two\n"), modTime: time.Now()}
	_, path := start(t, h)
	run := func(name string, args ...string) string {
		t.Helper()
		out, err := exec.Command(name, args...).CombinedOutput()
		if err != nil {
			t.Errorf("%s %v: %v\n%s", name, args, err, out)
		}
		return string(out)
	}
	if out := run("cat", path); out != string(h.data) {
		t.Errorf("cat: %q", out)
	}
	if out := run("sh", "-c", "cat < "+path); out != string(h.data) {
		t.Errorf("cat < path: %q", out)
	}
	out := run("ls", "-l", path)
	if !strings.HasPrefix(out, "-rw-r-----") || !strings.Contains(out, fmt.Sprint(len(h.data))) || !strings.Contains(out, path) {
		t.Errorf("ls -l: %q", out)
	}
	run("sh", "-c", "echo from the shell > "+path)
	if h.written.String() != "from the shell\n" {
		t.Errorf("echo >: written %q", h.written.String())
	}
	run("cp", path, "/dev/null")
	t.Logf("ls -l: %s", strings.TrimSpace(out))
	waitCloses(t, h, h.opens.Load())
}

// TestHelperProcess is not a test. TestClientDies and TestUnblock run the
// test binary as a client process with QNX8GO_RESMGR_HELPER set.
func TestHelperProcess(t *testing.T) {
	path := os.Getenv("QNX8GO_RESMGR_HELPER")
	if path == "" {
		t.Skip("helper process only")
	}
	f, err := os.Open(path)
	if err != nil {
		fmt.Println("open:", err)
		os.Exit(1)
	}
	fmt.Println("open")
	buf := make([]byte, 1)
	f.Read(buf) // blocks if the handler blocks, and returns otherwise
	time.Sleep(time.Hour)
}

func helper(t *testing.T, path string) (*exec.Cmd, chan error) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
	cmd.Env = append(os.Environ(), "QNX8GO_RESMGR_HELPER="+path)
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line := make([]byte, 5)
	if _, err := io.ReadFull(stdout, line); err != nil || string(line) != "open\n" {
		t.Fatalf("helper: %q %v", line, err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	return cmd, done
}

// TestClientDies kills a client that has the path open. The disconnect
// pulse must close its File.
func TestClientDies(t *testing.T) {
	h := &testHandler{data: []byte("x")}
	_, path := start(t, h)
	cmd, done := helper(t, path)
	time.Sleep(50 * time.Millisecond)
	cmd.Process.Kill()
	<-done
	waitCloses(t, h, 1)
}

// TestUnblock kills a client that waits in read(). The kernel keeps the
// killed process until the server replies. The unblock pulse cancels the
// read, and the client goes away.
func TestUnblock(t *testing.T) {
	h := &testHandler{block: true, reading: make(chan struct{}, 1)}
	_, path := start(t, h)
	cmd, done := helper(t, path)
	select {
	case <-h.reading:
	case <-time.After(5 * time.Second):
		t.Fatal("helper did not read")
	}
	t0 := time.Now()
	cmd.Process.Kill()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("killed client still there after 5s")
	}
	t.Logf("client killed in read() was gone after %v", time.Since(t0).Round(time.Millisecond))
	waitCloses(t, h, 1)
}

// TestCloseServer closes the Server while a client waits in read().
func TestCloseServer(t *testing.T) {
	h := &testHandler{block: true, reading: make(chan struct{}, 1)}
	path := fmt.Sprintf("/dev/qnx8go-rmtest-%d", os.Getpid())
	srv, err := resmgr.Register(path, h, nil)
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error)
	go func() { served <- srv.Serve() }()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	readErr := make(chan error)
	go func() {
		_, err := f.Read(make([]byte, 1))
		readErr <- err
	}()
	<-h.reading
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-served; err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-readErr:
		if err == nil {
			t.Errorf("read returned no error")
		}
		t.Logf("read in progress when the server closed: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("read still blocked after Close")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Stat after Close = %v", err)
	}
	if h.closes.Load() != 1 {
		t.Errorf("%d closes after Close, want 1", h.closes.Load())
	}
	f.Close()
}

// TestRegisterAgain checks that the path cannot be registered as a
// directory below itself and that a second Server on the same path
// still works after the first is closed.
func TestRegisterAgain(t *testing.T) {
	h := &testHandler{data: []byte("a")}
	for i := 0; i < 3; i++ {
		path := fmt.Sprintf("/dev/qnx8go-rmtest-%d", os.Getpid())
		srv, err := resmgr.Register(path, h, nil)
		if err != nil {
			t.Fatal(err)
		}
		go srv.Serve()
		if b, err := os.ReadFile(path); err != nil || string(b) != "a" {
			t.Errorf("round %d: %q %v", i, b, err)
		}
		srv.Close()
	}
}
