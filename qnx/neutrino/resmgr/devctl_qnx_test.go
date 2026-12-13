// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package resmgr_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino"
	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/resmgr"
)

// Commands that clientDevctlOpen answers besides those of devctlOpen.
var (
	// dcmdErrno fails with the errno in the first 4 bytes of the data, or
	// answers with the dev_info in the next 4 if that errno is 0.
	dcmdErrno = neutrino.DevctlTo(neutrino.DcmdMisc, 0x56, 8)
	// dcmdWait waits until the request is cancelled.
	dcmdWait = neutrino.DevctlNone(neutrino.DcmdMisc, 0x57)
	// dcmdUnknown is a command that no File here answers.
	dcmdUnknown = neutrino.DevctlNone(neutrino.DcmdMisc, 0x58)
)

// clientDevctlFile is devctlFile with the commands above.
type clientDevctlFile struct{ *liveFile }

func (h clientDevctlFile) Open(ctx context.Context, req *resmgr.OpenRequest) (resmgr.File, error) {
	return clientDevctlOpen{devctlOpen{liveOpen{h.liveFile}}}, nil
}

type clientDevctlOpen struct{ devctlOpen }

func (f clientDevctlOpen) Devctl(ctx context.Context, cmd uint32, data []byte) (int, error) {
	switch cmd {
	case dcmdErrno:
		if len(data) != 8 {
			return 0, syscall.EINVAL
		}
		if e := binary.NativeEndian.Uint32(data); e != 0 {
			return 0, syscall.Errno(e)
		}
		return int(int32(binary.NativeEndian.Uint32(data[4:]))), nil
	case dcmdWait:
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(10 * time.Second):
			return 0, syscall.ETIMEDOUT
		}
	}
	return f.devctlOpen.Devctl(ctx, cmd, data)
}

// cString returns b up to its first NUL, as printf's %s prints it.
func cString(b []byte) string {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		b = b[:i]
	}
	return string(b)
}

// errnoNum returns the errno that err wraps, 0 for nil and -1 for another
// error.
func errnoNum(err error) int {
	var e syscall.Errno
	switch {
	case err == nil:
		return 0
	case errors.As(err, &e):
		return int(e)
	}
	return -1
}

// devctlClientLines opens path and sends it devctl commands with
// neutrino.Devctl and neutrino.DevctlV. The first six lines have the form
// of the devctl lines of rmfacts calls (qnx/tests/neutrino/rmfacts.c).
func devctlClientLines(path string) (string, error) {
	fd, err := syscall.Open(path, syscall.O_RDWR, 0)
	if err != nil {
		return "", err
	}
	defer syscall.Close(fd)
	var out strings.Builder
	result := func(err error) string {
		if err == nil {
			return "ok"
		}
		return err.Error()
	}

	var fl [4]byte
	_, err = neutrino.Devctl(fd, neutrino.DcmdAllGetFlags, fl[:])
	fmt.Fprintf(&out, "devctl DCMD_ALL_GETFLAGS: %s, access mode %d\n", result(err), binary.NativeEndian.Uint32(fl[:])&syscall.O_ACCMODE)
	for _, c := range []struct {
		name string
		dcmd uint32
		in   string
		n    int
	}{
		{"to and from", dcmdToFrom, "ping", 16},
		{"to", dcmdTo, "ping", 16},
		{"from", dcmdFrom, "", 16},
		{"none", dcmdNone, "", 0},
	} {
		var b []byte
		if c.n > 0 {
			b = make([]byte, c.n)
			copy(b, c.in)
		}
		info, err := neutrino.Devctl(fd, c.dcmd, b)
		if err != nil {
			fmt.Fprintf(&out, "devctl %s (%#x): %s\n", c.name, c.dcmd, result(err))
			continue
		}
		fmt.Fprintf(&out, "devctl %s (%#x): ok, dev_info %d, data %q\n", c.name, c.dcmd, info, cString(b))
	}
	big := make([]byte, 4096)
	fill := func() {
		for i := range big {
			big[i] = byte(i % 251)
		}
	}
	complemented := func(b []byte, off int) (n int) {
		for i := range b {
			if b[i] == ^byte((off+i)%251) {
				n++
			}
		}
		return n
	}
	fill()
	info, err := neutrino.Devctl(fd, dcmdBig, big)
	fmt.Fprintf(&out, "devctl big (%#x): %s, dev_info %d, %d of %d bytes come back complemented\n", dcmdBig, result(err), info, complemented(big, 0), len(big))

	// The same commands in parts. The big one is sent in four parts of
	// 1024 bytes and comes back in two of 2048.
	send := [][]byte{[]byte("pi"), make([]byte, 14)}
	copy(send[1], "ng")
	recv := [][]byte{make([]byte, 8), make([]byte, 8)}
	info, err = neutrino.DevctlV(fd, dcmdToFrom, send, recv)
	fmt.Fprintf(&out, "devctlv to and from (%#x), 2+14 bytes to send, 8+8 to receive: %s, dev_info %d, data %q\n", dcmdToFrom, result(err), info, cString(bytes.Join(recv, nil)))
	fill()
	b1, b2 := make([]byte, 2048), make([]byte, 2048)
	info, err = neutrino.DevctlV(fd, dcmdBig, [][]byte{big[:1024], big[1024:2048], big[2048:3072], big[3072:]}, [][]byte{b1, b2})
	fmt.Fprintf(&out, "devctlv big (%#x), 4 parts to send, 2 to receive: %s, dev_info %d, %d of %d bytes come back complemented\n", dcmdBig, result(err), info, complemented(b1, 0)+complemented(b2, 2048), len(b1)+len(b2))

	// Errors and dev_info values of the File, and a command it does not
	// know.
	for _, e := range []syscall.Errno{syscall.EPERM, syscall.EIO, syscall.EINTR, syscall.ENOTTY, syscall.ENOSYS} {
		var b [8]byte
		binary.NativeEndian.PutUint32(b[:], uint32(e))
		info, err := neutrino.Devctl(fd, dcmdErrno, b[:])
		fmt.Fprintf(&out, "devctl failing with errno %d: dev_info %d, errno %d\n", e, info, errnoNum(err))
	}
	for _, v := range []int32{-2000000000, 0, 1 << 30} {
		var b [8]byte
		binary.NativeEndian.PutUint32(b[4:], uint32(v))
		info, err := neutrino.Devctl(fd, dcmdErrno, b[:])
		fmt.Fprintf(&out, "devctl answering dev_info %d: %s, dev_info %d\n", v, result(err), info)
	}
	_, err = neutrino.Devctl(fd, dcmdUnknown, nil)
	fmt.Fprintf(&out, "devctl unknown (%#x): errno %d\n", dcmdUnknown, errnoNum(err))
	_, err = neutrino.Devctl(fd, dcmdToFrom, make([]byte, 16))
	fmt.Fprintf(&out, "devctl to and from with other data: errno %d\n", errnoNum(err))

	// The flags, which the Server answers itself.
	binary.NativeEndian.PutUint32(fl[:], syscall.O_APPEND|syscall.O_NONBLOCK)
	_, err1 := neutrino.Devctl(fd, neutrino.DcmdAllSetFlags, fl[:])
	clear(fl[:])
	_, err2 := neutrino.Devctl(fd, neutrino.DcmdAllGetFlags, fl[:])
	v := binary.NativeEndian.Uint32(fl[:])
	fmt.Fprintf(&out, "DCMD_ALL_SETFLAGS O_APPEND|O_NONBLOCK: %s, DCMD_ALL_GETFLAGS: %s, O_APPEND %v, O_NONBLOCK %v, access mode %d\n",
		result(err1), result(err2), v&syscall.O_APPEND != 0, v&syscall.O_NONBLOCK != 0, v&syscall.O_ACCMODE)
	return out.String(), nil
}

func init() {
	// The client process of TestDevctlClient.
	if path := os.Getenv("NTO2_DEVCTL_CLIENT"); path != "" {
		out, err := devctlClientLines(path)
		fmt.Print(out)
		if err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		os.Exit(0)
	}
}

// TestDevctlClient sends devctl commands with neutrino.Devctl and
// neutrino.DevctlV to a Go server whose File is a Devctler, from this
// process and from a client process. Both get the same answers. The data
// of each direction arrives, also when it is larger than the server's
// receive buffer, the File's errors arrive as their errno except ENOSYS,
// which the C library turns into ENOTTY, and dev_info keeps its 32 bits.
// With -rmfacts, rmfacts calls gets the same answers from C.
func TestDevctlClient(t *testing.T) {
	_, path := serveFile(t, "rmdevctlgo", clientDevctlFile{&liveFile{data: []byte("hello\n")}}, 1, nil)
	got, err := devctlClientLines(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("neutrino.Devctl in this process:\n%s", got)
	for _, want := range []string{
		"devctl DCMD_ALL_GETFLAGS: ok, access mode 2",
		`devctl to and from (0xc0100551): ok, dev_info 1, data "PING"`,
		`devctl to (0x80100552): ok, dev_info 4, data "ping"`,
		`devctl from (0x40100553): ok, dev_info 3, data "pong"`,
		`devctl none (0x554): ok, dev_info 7, data ""`,
		"devctl big (0xd0000555): ok, dev_info 4096, 4096 of 4096 bytes come back complemented",
		`devctlv to and from (0xc0100551), 2+14 bytes to send, 8+8 to receive: ok, dev_info 1, data "PING"`,
		"devctlv big (0xd0000555), 4 parts to send, 2 to receive: ok, dev_info 4096, 4096 of 4096 bytes come back complemented",
		fmt.Sprintf("devctl failing with errno %d: dev_info 0, errno %d", syscall.EPERM, syscall.EPERM),
		fmt.Sprintf("devctl failing with errno %d: dev_info 0, errno %d", syscall.EIO, syscall.EIO),
		fmt.Sprintf("devctl failing with errno %d: dev_info 0, errno %d", syscall.EINTR, syscall.EINTR),
		fmt.Sprintf("devctl failing with errno %d: dev_info 0, errno %d", syscall.ENOTTY, syscall.ENOTTY),
		fmt.Sprintf("devctl failing with errno %d: dev_info 0, errno %d", syscall.ENOSYS, syscall.ENOTTY),
		"devctl answering dev_info -2000000000: ok, dev_info -2000000000",
		"devctl answering dev_info 0: ok, dev_info 0",
		"devctl answering dev_info 1073741824: ok, dev_info 1073741824",
		fmt.Sprintf("devctl unknown (0x558): errno %d", syscall.ENOTTY),
		fmt.Sprintf("devctl to and from with other data: errno %d", syscall.EINVAL),
		"DCMD_ALL_SETFLAGS O_APPEND|O_NONBLOCK: ok, DCMD_ALL_GETFLAGS: ok, O_APPEND true, O_NONBLOCK true, access mode 2",
	} {
		if !strings.Contains(got, want+"\n") {
			t.Errorf("no line %q", want)
		}
	}

	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "NTO2_DEVCTL_CLIENT="+path)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("client process: %v\n%s", err, out)
	}
	if d := diffLines(string(out), got); d != "" {
		t.Errorf("the client process got other answers:\n%s", d)
	} else {
		t.Logf("a client process got the same %d answers", strings.Count(got, "\n"))
	}

	if *rmFacts == "" || os.Geteuid() != 0 {
		return
	}
	c := rmfacts(t, "calls", path)
	lines := strings.SplitAfter(got, "\n")[:6]
	for _, l := range lines {
		if !strings.Contains(c, l) {
			t.Errorf("rmfacts calls has no line %q:\n%s", l, c)
		}
	}
	t.Logf("rmfacts calls prints the same %d devctl lines from C", len(lines))
}

// TestDevctlClientTimeout gives DevctlTimeout a File that answers only
// when its request is cancelled. The server's channel has
// _NTO_CHF_UNBLOCK, so the timeout reaches the server as an unblock
// pulse. The Server cancels the request, and the client gets the EINTR
// that the Server answers for a cancelled request.
func TestDevctlClientTimeout(t *testing.T) {
	_, path := serveFile(t, "rmdevctlwait", clientDevctlFile{&liveFile{}}, 1, nil)
	fd, err := syscall.Open(path, syscall.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	const d = 100 * time.Millisecond
	t0 := time.Now()
	_, err = neutrino.DevctlTimeout(fd, dcmdWait, nil, d)
	el := time.Since(t0)
	t.Logf("DevctlTimeout(%v) on a File that waits: %v after %v", d, err, el.Round(time.Millisecond))
	if !errors.Is(err, syscall.EINTR) || el < d || el > 5*time.Second {
		t.Errorf("DevctlTimeout(%v) = %v after %v, want EINTR from the server", d, err, el)
	}
	// The open still works.
	if info, err := neutrino.Devctl(fd, dcmdNone, nil); err != nil || info != 7 {
		t.Errorf("Devctl after the timeout = %d, %v", info, err)
	}
}
