// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package resmgr_test

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/resmgr"
)

var dirFacts = flag.String("dirfacts", "", "path of qnx/tests/neutrino/dirfacts built for this target. Tests that compare with a C framework server run it with -serve.")

// cServer starts the C framework server of dirfacts.c with -serve -rw at
// /dev/nto2-NAME-PID and returns that path. The server ends with the
// test. Without the -dirfacts flag it returns "".
func cServer(t *testing.T, name string) string {
	t.Helper()
	if *dirFacts == "" {
		return ""
	}
	path := fmt.Sprintf("/dev/nto2-%s-%d", name, os.Getpid())
	cmd := exec.Command(*dirFacts, "-serve", path, "-rw")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Signal(syscall.SIGTERM)
		cmd.Wait()
	})
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(path + "/x"); err == nil {
			return path
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not register %s", *dirFacts, path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// liveFile is a file whose writes change its contents at once, so that
// Stat reports the size after every write.
type liveFile struct {
	mu   sync.Mutex
	data []byte
}

func (h *liveFile) contents() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return string(h.data)
}

func (h *liveFile) Stat(ctx context.Context) (resmgr.Info, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return resmgr.Info{Mode: 0644, Size: int64(len(h.data))}, nil
}

func (h *liveFile) Open(ctx context.Context, req *resmgr.OpenRequest) (resmgr.File, error) {
	if req.Write && req.Flags&os.O_TRUNC != 0 {
		h.mu.Lock()
		h.data = nil
		h.mu.Unlock()
	}
	return liveOpen{h}, nil
}

type liveOpen struct{ h *liveFile }

func (f liveOpen) Read(ctx context.Context, p []byte, off int64) (int, error) {
	f.h.mu.Lock()
	defer f.h.mu.Unlock()
	if off >= int64(len(f.h.data)) {
		return 0, io.EOF
	}
	return copy(p, f.h.data[off:]), nil
}

func (f liveOpen) Write(ctx context.Context, p []byte, off int64) (int, error) {
	f.h.mu.Lock()
	defer f.h.mu.Unlock()
	if end := off + int64(len(p)); end > int64(len(f.h.data)) {
		f.h.data = append(f.h.data, make([]byte, end-int64(len(f.h.data)))...)
	}
	copy(f.h.data[off:], p)
	return len(p), nil
}

func (f liveOpen) Close() error { return nil }

// serveFile registers h at /dev/qnx8go-NAME-PID and serves it with n
// goroutines until the test ends.
func serveFile(t *testing.T, name string, h resmgr.Handler, n int, opts *resmgr.Options) (*resmgr.Server, string) {
	t.Helper()
	path := fmt.Sprintf("/dev/qnx8go-%s-%d", name, os.Getpid())
	srv, err := resmgr.Register(path, h, opts)
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, n)
	for range n {
		go func() { served <- srv.Serve() }()
	}
	t.Cleanup(func() {
		if err := srv.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
		for range n {
			if err := <-served; err != nil {
				t.Errorf("Serve: %v", err)
			}
		}
	})
	return srv, path
}

// appendCommands are run by the shell on a file F. The first truncates
// it. The others open it with O_APPEND, the last one for two writes.
const appendCommands = `echo a > F; echo b >> F; (echo c; echo d) >> F; cat F`

// TestAppend checks that a write on a descriptor with O_APPEND goes to
// the end of the file, however the descriptor's offset stands. A pwrite
// keeps its own offset. With -dirfacts, the shell's >> is also run on a
// file of the C framework server, where iofunc_write_verify moves the
// offset, and the two results are compared.
func TestAppend(t *testing.T) {
	h := &liveFile{data: []byte("0123456789")}
	_, path := serveFile(t, "rmappend", h, 1, nil)

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fd := int(f.Fd())
	for _, s := range []string{"one.", "two."} {
		if _, err := f.Write([]byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := h.contents(), "0123456789one.two."; got != want {
		t.Errorf("after two writes with O_APPEND: %q, want %q", got, want)
	}
	if off, err := syscall.Seek(fd, 0, io.SeekCurrent); off != 18 || err != nil {
		t.Errorf("offset after the writes = %d, %v, want 18", off, err)
	}
	// Another descriptor grows the file. The next append lands after it,
	// although the offset of the O_APPEND descriptor is before it.
	g, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	if _, err := g.WriteAt([]byte("....grown."), 14); err != nil {
		t.Fatal(err)
	}
	if _, err := syscall.Seek(fd, 0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("three")); err != nil {
		t.Fatal(err)
	}
	if got, want := h.contents(), "0123456789one.....grown.three"; got != want {
		t.Errorf("append after the file grew and after lseek to 0: %q, want %q", got, want)
	}
	if off, err := syscall.Seek(fd, 0, io.SeekCurrent); off != 29 || err != nil {
		t.Errorf("offset after the append = %d, %v, want 29", off, err)
	}
	// pwrite keeps its offset on a descriptor with O_APPEND, and does not
	// move the descriptor's offset.
	if n, err := syscall.Pwrite(fd, []byte("AB"), 0); n != 2 || err != nil {
		t.Fatalf("pwrite = %d, %v", n, err)
	}
	if got, want := h.contents(), "AB23456789one.....grown.three"; got != want {
		t.Errorf("after pwrite at 0 with O_APPEND: %q, want %q", got, want)
	}
	// A write of 0 bytes moves nothing.
	if _, err := syscall.Seek(fd, 3, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if n, err := syscall.Write(fd, nil); n != 0 || err != nil {
		t.Errorf("write of 0 bytes = %d, %v", n, err)
	}
	if off, _ := syscall.Seek(fd, 0, io.SeekCurrent); off != 3 {
		t.Errorf("offset after a write of 0 bytes = %d, want 3", off)
	}
	t.Logf("Go client with O_APPEND: %q", h.contents())

	sh := func(file string) string {
		out, err := exec.Command("sh", "-c", strings.ReplaceAll(appendCommands, "F", file)).CombinedOutput()
		if err != nil {
			t.Errorf("sh on %s: %v", file, err)
		}
		return string(out)
	}
	const want = "a\nb\nc\nd\n"
	goOut := sh(path)
	t.Logf("Go server: %s -> %q", appendCommands, goOut)
	if goOut != want || h.contents() != want {
		t.Errorf("Go server: the shell read %q, the file holds %q, want %q", goOut, h.contents(), want)
	}
	if c := cServer(t, "cappend"); c != "" {
		cOut := sh(c + "/f")
		t.Logf("C server:  %s -> %q", appendCommands, cOut)
		if cOut != goOut {
			t.Errorf("the C framework server gives %q, the Go server %q", cOut, goOut)
		}
	} else {
		t.Log("no -dirfacts program: not compared with the C framework server")
	}
}
