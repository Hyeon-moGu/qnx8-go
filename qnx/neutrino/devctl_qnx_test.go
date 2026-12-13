// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package neutrino_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino"
	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/internal/nto"
)

var devctlFacts = flag.String("devctlfacts", "", "path of qnx/tests/neutrino/devctlfacts built for this target, for TestDevctlQNX")

// The sizes of the header of a devctl message and of its reply.
const (
	devctlHdr   = int(unsafe.Sizeof(nto.IoDevctl{}))
	devctlReply = int(unsafe.Sizeof(nto.IoDevctlReply{}))
)

// devctlServe answers the devctl messages on ch with handle, on one
// goroutine, until ch is closed. handle gets the header and the data that
// followed it, and a buffer of 256 bytes for the reply, which it sends
// itself. The goroutine does not allocate.
func devctlServe(t testing.TB, ch *neutrino.Channel, handle func(m *neutrino.Message, d nto.IoDevctl, data, rbuf []byte)) *sync.WaitGroup {
	rbuf := make([]byte, 256)
	return server(t, ch, func(m *neutrino.Message, b []byte) {
		var d nto.IoDevctl
		if len(b) < devctlHdr {
			m.Error(syscall.EINVAL)
			return
		}
		copy(unsafe.Slice((*byte)(unsafe.Pointer(&d)), devctlHdr), b)
		if d.Type != nto.IO_DEVCTL {
			m.Error(syscall.ENOSYS)
			return
		}
		handle(m, d, b[devctlHdr:], rbuf)
	})
}

// devctlAnswer puts the reply header with dev_info info and the data into
// rbuf and returns the reply. data may be rbuf[devctlReply:] itself.
func devctlAnswer(rbuf []byte, info int32, data []byte) []byte {
	*(*nto.IoDevctlReply)(unsafe.Pointer(&rbuf[0])) = nto.IoDevctlReply{Val: info, Nbytes: uint32(len(data))}
	return rbuf[:devctlReply+copy(rbuf[devctlReply:], data)]
}

// TestDevctlCommands builds commands with DevctlNone, DevctlFrom,
// DevctlTo and DevctlToFrom and takes them apart with DevctlCommand,
// DevctlSize and DevctlDirection. The results must be those of the macros
// of devctl.h, which the generator evaluated with the C compiler.
func TestDevctlCommands(t *testing.T) {
	tofrom := neutrino.DevctlToFrom(neutrino.DcmdProc, 0xfe, neutrino.DevctlMaxSize)
	setFlags := int32(nto.DCMD_ALL_SETFLAGS) // an int in C
	for _, c := range []struct {
		name      string
		got, want uint32
	}{
		{"DevctlNone(DcmdFsevmgr, 0xff)", neutrino.DevctlNone(neutrino.DcmdFsevmgr, 0xff), nto.DCMD_SAMPLE_NONE},
		{"DevctlFrom(DcmdAll, 1, 4)", neutrino.DevctlFrom(neutrino.DcmdAll, 1, 4), nto.DCMD_SAMPLE_FROM},
		{"DevctlTo(DcmdMisc, 0x52, 16)", neutrino.DevctlTo(neutrino.DcmdMisc, 0x52, 16), nto.DCMD_SAMPLE_TO},
		{"DevctlToFrom(DcmdProc, 0xfe, DevctlMaxSize)", tofrom, nto.DCMD_SAMPLE_TOFROM},
		{"DevctlSize", uint32(neutrino.DevctlSize(tofrom)), nto.DCMD_SAMPLE_TOFROM_SIZE},
		{"DevctlDirection", neutrino.DevctlDirection(tofrom), nto.DCMD_SAMPLE_TOFROM_DIR},
		{"DcmdAllSetFlags", neutrino.DcmdAllSetFlags, uint32(setFlags)},
		{"DevctlFrom(DcmdAll, 1, 4)", neutrino.DevctlFrom(neutrino.DcmdAll, 1, 4), neutrino.DcmdAllGetFlags},
		{"DevctlTo(DcmdAll, 2, 4)", neutrino.DevctlTo(neutrino.DcmdAll, 2, 4), neutrino.DcmdAllSetFlags},
		{"DevctlSize(DcmdAllSetFlags)", uint32(neutrino.DevctlSize(neutrino.DcmdAllSetFlags)), uint32(unsafe.Sizeof(int32(0)))},
		{"DevctlDirection(DcmdAllSetFlags)", neutrino.DevctlDirection(neutrino.DcmdAllSetFlags), neutrino.DevdirTo},
		{"DevctlDirection(DcmdAllGetFlags)", neutrino.DevctlDirection(neutrino.DcmdAllGetFlags), neutrino.DevdirFrom},
	} {
		if c.got != c.want {
			t.Errorf("%s = %#x, devctl.h gives %#x", c.name, c.got, c.want)
		}
	}
	if class, cmd := neutrino.DevctlCommand(tofrom); class != neutrino.DcmdProc || cmd != 0xfe ||
		uint32(class)*nto.DCMD_CLASS_UNIT+uint32(cmd) != nto.DCMD_SAMPLE_TOFROM_CMD {
		t.Errorf("DevctlCommand(%#x) = %#x, %#x, get_device_command gives %#x", tofrom, class, cmd, nto.DCMD_SAMPLE_TOFROM_CMD)
	}
	for _, size := range []int{-1, neutrino.DevctlMaxSize + 1} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("DevctlFrom with size %d did not panic", size)
				}
			}()
			neutrino.DevctlFrom(neutrino.DcmdMisc, 1, size)
		}()
	}
}

// Commands that the test servers of this file answer.
var (
	dcmdNone   = neutrino.DevctlNone(neutrino.DcmdMisc, 0x61)
	dcmdFrom   = neutrino.DevctlFrom(neutrino.DcmdMisc, 0x62, 16)
	dcmdTo     = neutrino.DevctlTo(neutrino.DcmdMisc, 0x63, 16)
	dcmdToFrom = neutrino.DevctlToFrom(neutrino.DcmdMisc, 0x64, 16)
)

// wireSeen is what the server of TestDevctlWire received: the command,
// nbytes, the data after the header (without trailing zeros), and the
// sizes of the data sent and of the room for data in the reply.
type wireSeen struct {
	dcmd           uint32
	nbytes         uint32
	data           string
	srcLen, dstLen int
}

// TestDevctlWire calls Devctl and DevctlV against a server in this
// process that receives the devctl messages on a channel of its own. The
// connection ID serves as the file descriptor. The server sees what
// devctlfacts.c ("wire" and "devctlv") shows for devctl from C, and the
// answers and errors reach the caller.
func TestDevctlWire(t *testing.T) {
	ch, co := newPair(t, neutrino.ServerFlags)
	seen := make(chan wireSeen, 1)
	wg := devctlServe(t, ch, func(m *neutrino.Message, d nto.IoDevctl, data, rbuf []byte) {
		seen <- wireSeen{uint32(d.Dcmd), d.Nbytes, string(bytes.TrimRight(data, "\x00")), m.Info.SrcMsgLen - devctlHdr, m.Info.DstMsgLen - devctlReply}
		switch _, cmd := neutrino.DevctlCommand(uint32(d.Dcmd)); cmd {
		case 0x65: // fail with the errno in the data
			m.Error(syscall.Errno(binary.NativeEndian.Uint32(data)))
		case 0x66: // reply with status 77
			m.Reply(77, devctlAnswer(rbuf, 5, nil))
		case 0x67: // answer with the dev_info in the data
			m.Reply(0, devctlAnswer(rbuf, int32(binary.NativeEndian.Uint32(data)), nil))
		default:
			m.Reply(0, devctlAnswer(rbuf, 5, []byte("pong")))
		}
	})
	defer wg.Wait()
	defer ch.Close()
	defer co.Close()
	fd := int(co.ID())

	for _, c := range []struct {
		name     string
		dcmd     uint32
		n        int
		to, from bool
	}{
		{"none", dcmdNone, 0, false, false},
		{"none with 16 bytes", dcmdNone, 16, false, false},
		{"to", dcmdTo, 16, true, false},
		{"from", dcmdFrom, 16, false, true},
		{"to and from", dcmdToFrom, 16, true, true},
	} {
		var data []byte
		if c.n > 0 {
			data = make([]byte, c.n)
			copy(data, "ping")
		}
		info, err := neutrino.Devctl(fd, c.dcmd, data)
		s := <-seen
		wantSrc, wantDst := 0, 0
		if c.to {
			wantSrc = c.n
		}
		if c.from {
			wantDst = c.n
		}
		wantData, wantBack := "", "ping"
		if c.to {
			wantData = "ping"
		}
		if c.from {
			wantBack = "pong"
		}
		if c.n == 0 {
			wantBack = ""
		}
		back := string(bytes.TrimRight(data, "\x00"))
		t.Logf("%s (%#x), %d bytes: the server got nbytes %d, %d bytes of data, room for %d. Devctl = %d, %v, data %q",
			c.name, c.dcmd, c.n, s.nbytes, s.srcLen, s.dstLen, info, err, back)
		if s.dcmd != c.dcmd || s.nbytes != uint32(c.n) || s.srcLen != wantSrc || s.dstLen != wantDst || s.data != wantData ||
			err != nil || info != 5 || back != wantBack {
			t.Errorf("%s: the server saw %+v, want %d bytes of data %q and room for %d. Devctl = %d, %v, data %q, want 5, nil, %q",
				c.name, s, wantSrc, wantData, wantDst, info, err, back, wantBack)
		}
	}

	// Errors of the server. The C library turns ENOSYS into ENOTTY.
	failCmd := neutrino.DevctlTo(neutrino.DcmdMisc, 0x65, 4)
	for _, c := range []struct{ sent, want syscall.Errno }{
		{syscall.EPERM, syscall.EPERM}, {syscall.EIO, syscall.EIO}, {syscall.ENOTTY, syscall.ENOTTY},
		{syscall.EINTR, syscall.EINTR}, {syscall.ENOSYS, syscall.ENOTTY},
	} {
		var b [4]byte
		binary.NativeEndian.PutUint32(b[:], uint32(c.sent))
		info, err := neutrino.Devctl(fd, failCmd, b[:])
		<-seen
		var e syscall.Errno
		if !errors.As(err, &e) || e != c.want || info != 0 {
			t.Errorf("the server failed with %d (%v): Devctl = %d, %v, want an error wrapping %d (%v)", c.sent, c.sent, info, err, c.want, c.want)
		}
	}
	// A reply status other than 0, and dev_info beyond 16 bits.
	info, err := neutrino.Devctl(fd, neutrino.DevctlNone(neutrino.DcmdMisc, 0x66), nil)
	<-seen
	var se *neutrino.DevctlStatusError
	if !errors.As(err, &se) || se.Status != 77 || !strings.Contains(err.Error(), "status 77") || info != 0 {
		t.Errorf("reply with status 77: Devctl = %d, %v", info, err)
	}
	for _, v := range []int32{-2000000000, 0, 1 << 30} {
		var b [4]byte
		binary.NativeEndian.PutUint32(b[:], uint32(v))
		info, err := neutrino.Devctl(fd, neutrino.DevctlTo(neutrino.DcmdMisc, 0x67, 4), b[:])
		<-seen
		if err != nil || info != int(v) {
			t.Errorf("dev_info %d: Devctl = %d, %v", v, info, err)
		}
	}

	// DevctlV gathers and scatters, and sends and receives with a command
	// that has no direction bits. The size in the message is the larger
	// total.
	for _, c := range []struct {
		send, recv []int
	}{
		{[]int{2, 2, 20}, []int{2, 6}},
		{[]int{2, 2}, []int{1, 3, 20}},
		{nil, nil},
	} {
		parts := func(sizes []int) [][]byte {
			var p [][]byte
			for _, n := range sizes {
				p = append(p, make([]byte, n))
			}
			return p
		}
		send, recv := parts(c.send), parts(c.recv)
		total := func(p [][]byte) (n int) {
			for _, b := range p {
				n += len(b)
			}
			return n
		}
		st, rt := total(send), total(recv)
		if st > 0 {
			copy(send[0], "pi")
			copy(send[1], "ng")
		}
		info, err := neutrino.DevctlV(fd, dcmdNone, send, recv)
		s := <-seen
		got := string(bytes.TrimRight(bytes.Join(recv, nil), "\x00"))
		wantData, wantBack := "", ""
		if st > 0 {
			wantData = "ping"
		}
		if rt > 0 {
			wantBack = "pong"
		}
		t.Logf("DevctlV of none (%#x) with parts %v to send and %v to receive: the server got nbytes %d, %d bytes of data %q, room for %d. DevctlV = %d, %v, %q",
			dcmdNone, c.send, c.recv, s.nbytes, s.srcLen, s.data, s.dstLen, info, err, got)
		if int(s.nbytes) != max(st, rt) || s.srcLen != st || s.dstLen != rt || s.data != wantData || err != nil || info != 5 || got != wantBack {
			t.Errorf("DevctlV with parts %v and %v: the server saw %+v, DevctlV = %d, %v, %q", c.send, c.recv, s, info, err, got)
		}
	}
}

// cHex formats v as printf's %#x does.
func cHex(v uint32) string {
	if v == 0 {
		return "0"
	}
	return fmt.Sprintf("%#x", v)
}

// errnoOf returns the errno that err wraps, or 0.
func errnoOf(err error) int {
	var e syscall.Errno
	if errors.As(err, &e) {
		return int(e)
	}
	if err != nil {
		return -1
	}
	return 0
}

// getFlags returns the flags of fd from DCMD_ALL_GETFLAGS.
func getFlags(fd int) (uint32, error) {
	var b [4]byte
	_, err := neutrino.Devctl(fd, neutrino.DcmdAllGetFlags, b[:])
	return binary.NativeEndian.Uint32(b[:]), err
}

// devctlCalls makes the calls of devctlfacts calls FILE with Devctl and
// prints the same lines. It checks what it can without the C program.
func devctlCalls(t *testing.T, file string) string {
	var out strings.Builder
	for _, o := range []struct {
		flags int
		name  string
	}{
		{syscall.O_RDONLY, "O_RDONLY"},
		{syscall.O_WRONLY, "O_WRONLY"},
		{syscall.O_RDWR, "O_RDWR"},
		{syscall.O_RDWR | syscall.O_APPEND, "O_RDWR|O_APPEND"},
		{syscall.O_RDONLY | syscall.O_NONBLOCK, "O_RDONLY|O_NONBLOCK"},
		{syscall.O_WRONLY | syscall.O_APPEND | syscall.O_NONBLOCK, "O_WRONLY|O_APPEND|O_NONBLOCK"},
	} {
		fd, err := syscall.Open(file, o.flags, 0)
		if err != nil {
			t.Fatal(err)
		}
		fl, err := getFlags(fd)
		syscall.Close(fd)
		fmt.Fprintf(&out, "open FILE %s: DCMD_ALL_GETFLAGS %d, flags %s\n", o.name, errnoOf(err), cHex(fl))
		const bits = nto.O_ACCMODE | nto.O_APPEND | nto.O_NONBLOCK
		if err != nil || int(fl)&bits != o.flags {
			t.Errorf("opened with %s (%#x): DCMD_ALL_GETFLAGS = %v, flags %#x", o.name, o.flags, err, fl)
		}
	}
	fd, err := syscall.Open(file, syscall.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []struct {
		flags uint32
		name  string
	}{{syscall.O_APPEND | syscall.O_NONBLOCK, "O_APPEND|O_NONBLOCK"}, {0, "0"}} {
		var b [4]byte
		binary.NativeEndian.PutUint32(b[:], s.flags)
		_, err1 := neutrino.Devctl(fd, neutrino.DcmdAllSetFlags, b[:])
		fl, err2 := getFlags(fd)
		fmt.Fprintf(&out, "open FILE O_RDWR, set %s: DCMD_ALL_SETFLAGS %d, DCMD_ALL_GETFLAGS %d, flags %s\n", s.name, errnoOf(err1), errnoOf(err2), cHex(fl))
		if err1 != nil || err2 != nil || fl&(syscall.O_APPEND|syscall.O_NONBLOCK) != s.flags || fl&nto.O_ACCMODE != syscall.O_RDWR {
			t.Errorf("set %s: DCMD_ALL_SETFLAGS %v, DCMD_ALL_GETFLAGS %v, flags %#x", s.name, err1, err2, fl)
		}
	}
	syscall.Close(fd)
	for _, p := range []string{"/dev/null", "FILE", "/proc/self/as"} {
		path := p
		if p == "FILE" {
			path = file
		}
		fd, err := syscall.Open(path, syscall.O_RDONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			dcmd uint32
			n    int
			name string
		}{
			{nto.DCMD_CHR_ISATTY, 0, "DCMD_CHR_ISATTY"},
			{dcmdNone, 0, "none"},
			{dcmdFrom, 16, "from"},
			{dcmdTo, 16, "to"},
			{dcmdToFrom, 16, "to and from"},
		} {
			var data []byte
			if c.n > 0 {
				data = make([]byte, c.n)
				copy(data, "ping")
			}
			_, err := neutrino.Devctl(fd, c.dcmd, data)
			fmt.Fprintf(&out, "%s %s (%#x): %d\n", p, c.name, c.dcmd, errnoOf(err))
			if !errors.Is(err, syscall.ENOTTY) {
				t.Errorf("%s %s: %v, want ENOTTY", p, c.name, err)
			}
		}
		syscall.Close(fd)
	}
	fd, err = syscall.Open(file, syscall.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	syscall.Close(fd)
	_, err = getFlags(fd)
	fmt.Fprintf(&out, "closed descriptor DCMD_ALL_GETFLAGS: %d\n", errnoOf(err))
	if !errors.Is(err, syscall.EBADF) {
		t.Errorf("DCMD_ALL_GETFLAGS on a closed descriptor: %v, want EBADF", err)
	}
	return out.String()
}

// TestDevctlQNX sends devctl commands to servers of QNX itself. A file
// opened with several flags reports them with DCMD_ALL_GETFLAGS, and
// DCMD_ALL_SETFLAGS changes them. /dev/null, the file and /proc/self/as
// refuse a command they do not know with ENOTTY, and a closed descriptor
// gives EBADF. With -devctlfacts, devctlfacts calls makes the same calls
// from C and must print the same lines.
func TestDevctlQNX(t *testing.T) {
	file := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(file, []byte("hello\n"), 0644); err != nil {
		t.Fatal(err)
	}
	got := devctlCalls(t, file)
	t.Logf("Devctl:\n%s", got)

	// An *os.File, through its SyscallConn.
	f, err := os.OpenFile(file, os.O_RDWR|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rc, err := f.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var fl uint32
	var ferr error
	cerr := rc.Control(func(fd uintptr) { fl, ferr = getFlags(int(fd)) })
	if cerr != nil || ferr != nil || fl&(nto.O_ACCMODE|nto.O_APPEND) != syscall.O_RDWR|syscall.O_APPEND {
		t.Errorf("os.File opened with O_RDWR|O_APPEND: Control %v, DCMD_ALL_GETFLAGS %v, flags %#x", cerr, ferr, fl)
	}

	if *devctlFacts == "" {
		return
	}
	c, err := exec.Command(*devctlFacts, "calls", file).CombinedOutput()
	if err != nil {
		t.Fatalf("devctlfacts calls: %v\n%s", err, c)
	}
	if string(c) != got {
		t.Errorf("devctlfacts calls prints from C:\n%s", c)
	} else {
		t.Logf("devctlfacts calls prints the same %d lines from C", strings.Count(got, "\n"))
	}
}

// TestDevctlTimeout gives DevctlTimeout a server that does not receive,
// and one that receives on a channel with ChannelUnblock and answers
// after the timeout.
func TestDevctlTimeout(t *testing.T) {
	ch, co := newPair(t, 0)
	defer ch.Close()
	defer co.Close()
	buf := make([]byte, 64)
	var m neutrino.Message
	data := make([]byte, 16)
	for _, d := range []time.Duration{0, 50 * time.Millisecond} {
		t0 := time.Now()
		_, err := neutrino.DevctlTimeout(int(co.ID()), dcmdToFrom, data, d)
		if el := time.Since(t0); !errors.Is(err, syscall.ETIMEDOUT) || el < d || el > d+time.Second {
			t.Errorf("DevctlTimeout(%v) with nobody receiving = %v after %v", d, err, el)
		}
	}
	if _, err := ch.ReceiveTimeout(buf, &m, 0); !errors.Is(err, syscall.ETIMEDOUT) {
		t.Errorf("a timed out command was delivered: %v %+v", err, m)
	}

	ch2, co2 := newPair(t, neutrino.ServerFlags)
	defer ch2.Close()
	defer co2.Close()
	type result struct {
		info int
		err  error
		el   time.Duration
	}
	res := make(chan result, 1)
	go func() {
		t0 := time.Now()
		info, err := neutrino.DevctlTimeout(int(co2.ID()), dcmdToFrom, data, 200*time.Millisecond)
		res <- result{info, err, time.Since(t0)}
	}()
	// A client whose time runs out before this receive is not delivered,
	// so the receive has a limit of its own.
	if _, err := ch2.ReceiveTimeout(buf, &m, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	rcvid := m.RcvID
	if _, err := ch2.Receive(buf, &m); err != nil || m.Pulse.Code != neutrino.PulseUnblock || neutrino.ReceiveID(m.Pulse.Value) != rcvid {
		t.Fatalf("after the client's timeout: %v %+v, want PulseUnblock for %#x", err, m.Pulse, rcvid)
	}
	rcvid.Reply(0, devctlAnswer(make([]byte, 64), 7, []byte("late")))
	r := <-res
	if r.err != nil || r.info != 7 || string(bytes.TrimRight(data, "\x00")) != "late" {
		t.Errorf("DevctlTimeout on a ChannelUnblock channel = %d, %v, %q, want the answer", r.info, r.err, data)
	}
	t.Logf("nobody receiving: ETIMEDOUT, not delivered. A server with ChannelUnblock got PulseUnblock and its answer arrived after %v", r.el.Round(time.Millisecond))
}

// TestDevctlAllocs checks that a Devctl round trip does not allocate.
func TestDevctlAllocs(t *testing.T) {
	ch, co := newPair(t, neutrino.ServerFlags)
	wg := devctlServe(t, ch, func(m *neutrino.Message, d nto.IoDevctl, data, rbuf []byte) {
		m.Reply(0, devctlAnswer(rbuf, 1, data))
	})
	defer wg.Wait()
	defer ch.Close()
	defer co.Close()
	var data [16]byte
	fd := int(co.ID())
	allocs := testing.AllocsPerRun(10000, func() {
		if _, err := neutrino.Devctl(fd, dcmdToFrom, data[:]); err != nil {
			t.Fatal(err)
		}
	})
	t.Logf("allocations per Devctl round trip: %v", allocs)
	if allocs != 0 {
		t.Errorf("%v allocations per Devctl, want 0", allocs)
	}
}

// TestDevctlFlood calls Devctl from 8 goroutines at once for half the
// -flood duration, 4 on a channel without ChannelUnblock and 4 on one
// with ServerFlags. Meanwhile one goroutine sends SIGURG to the process
// as fast as it can, one collects garbage in a loop and one spins. Each
// command carries a client number and a sequence number, and each answer
// a function of them in its data and in dev_info. No command may be lost,
// duplicated or corrupted, and every answer must reach its caller. The
// goroutines together must make at least a quarter of -floodmin round
// trips. Then a control makes the same calls on the first channel with
// signals not blocked, under the same flood, for a sixth of the duration.
// It only reports how many of its calls returned EINTR after the server
// had received the command.
//
// The test runs in a child process of the test binary. Each goroutine
// blocked in Devctl holds a thread, and the runtime keeps these threads
// for later use. TestBlockedReceivers counts the threads it creates, and
// would find too few after the flood had run in the same process.
func TestDevctlFlood(t *testing.T) {
	if *floodTime <= 0 {
		t.Skip("-flood=0")
	}
	if os.Getenv("NTO2_DEVCTL_FLOOD") == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestDevctlFlood$", "-test.v",
			"-flood="+floodTime.String(), "-floodmin="+strconv.Itoa(*floodMin))
		cmd.Env = append(os.Environ(), "NTO2_DEVCTL_FLOOD=1")
		out, err := cmd.CombinedOutput()
		t.Logf("in a child process:\n%s", out)
		if err != nil {
			t.Fatalf("child process: %v", err)
		}
		return
	}
	dur := *floodTime / 2
	chA, err := neutrino.NewChannel(0)
	if err != nil {
		t.Fatal(err)
	}
	chB, err := neutrino.NewChannel(neutrino.ServerFlags)
	if err != nil {
		t.Fatal(err)
	}
	const clients = 8
	cmd := neutrino.DevctlToFrom(neutrino.DcmdMisc, 0x70, 24)
	var lastSeq [clients + 1]atomic.Uint64
	var dup, gap, corrupt, ctlDelivered atomic.Int64
	serve := func(ch *neutrino.Channel) *sync.WaitGroup {
		return devctlServe(t, ch, func(m *neutrino.Message, d nto.IoDevctl, data, rbuf []byte) {
			if uint32(d.Dcmd) != cmd || d.Nbytes != 24 || len(data) != 24 || m.Info.DstMsgLen != devctlReply+24 {
				corrupt.Add(1)
				m.Error(syscall.EINVAL)
				return
			}
			id := binary.NativeEndian.Uint64(data[0:])
			seq := binary.NativeEndian.Uint64(data[8:])
			if id > clients || binary.NativeEndian.Uint64(data[16:]) != ^seq {
				corrupt.Add(1)
				m.Error(syscall.EINVAL)
				return
			}
			prev := lastSeq[id].Swap(seq)
			switch {
			case id == clients:
				ctlDelivered.Add(1)
			case seq <= prev && prev != 0:
				dup.Add(1)
			case seq != prev+1:
				gap.Add(1)
			}
			out := rbuf[devctlReply : devctlReply+24]
			binary.NativeEndian.PutUint64(out[0:], id)
			binary.NativeEndian.PutUint64(out[8:], seq*3)
			binary.NativeEndian.PutUint64(out[16:], ^(seq * 3))
			m.Reply(0, devctlAnswer(rbuf, int32(seq&0x7fffffff), out))
		})
	}
	// Two server goroutines per channel.
	wgA, wgB := serve(chA), serve(chB)
	wgA2, wgB2 := serve(chA), serve(chB)
	defer wgA2.Wait()
	defer wgB2.Wait()
	// A test that fails before the channels are closed below must not
	// wait for ever for the servers.
	defer chA.Close()
	defer chB.Close()

	stop := make(chan struct{})
	var signals atomic.Int64
	var bg sync.WaitGroup
	bg.Go(func() {
		pid := syscall.Getpid()
		for {
			select {
			case <-stop:
				return
			default:
			}
			syscall.Kill(pid, syscall.SIGURG)
			signals.Add(1)
		}
	})
	bg.Go(func() {
		var keep [][]byte
		for {
			select {
			case <-stop:
				return
			default:
			}
			for range 64 {
				keep = append(keep, make([]byte, 1024))
			}
			if len(keep) > 4096 {
				keep = nil
			}
			runtime.GC()
		}
	})
	var spins atomic.Int64
	bg.Go(func() {
		x := 0
		for {
			select {
			case <-stop:
				spins.Add(int64(x))
				return
			default:
			}
			for j := 0; j < 1e5; j++ {
				x++
			}
		}
	})
	var ms0 runtime.MemStats
	runtime.ReadMemStats(&ms0)

	var trips [clients]atomic.Int64
	var cwg sync.WaitGroup
	deadline := time.Now().Add(dur)
	for c := 0; c < clients; c++ {
		ch := chA
		if c%2 == 1 {
			ch = chB
		}
		co, err := neutrino.Connect(neutrino.LocalNode, 0, ch.ID())
		if err != nil {
			t.Fatal(err)
		}
		defer co.Close()
		cwg.Add(1)
		go func(id uint64) {
			defer cwg.Done()
			var data [24]byte
			fd := int(co.ID())
			for seq := uint64(1); ; seq++ {
				if seq%64 == 0 && time.Now().After(deadline) {
					return
				}
				binary.NativeEndian.PutUint64(data[0:], id)
				binary.NativeEndian.PutUint64(data[8:], seq)
				binary.NativeEndian.PutUint64(data[16:], ^seq)
				info, err := neutrino.Devctl(fd, cmd, data[:])
				if err != nil {
					t.Errorf("client %d seq %d: %v", id, seq, err)
					return
				}
				if info != int(seq&0x7fffffff) || binary.NativeEndian.Uint64(data[0:]) != id ||
					binary.NativeEndian.Uint64(data[8:]) != seq*3 || binary.NativeEndian.Uint64(data[16:]) != ^(seq*3) {
					corrupt.Add(1)
				}
				trips[id].Add(1)
			}
		}(uint64(c))
	}
	cwg.Wait()
	var ms1 runtime.MemStats
	runtime.ReadMemStats(&ms1)

	// The control: devctl on chA with signals not blocked.
	var ctlSent, ctlEINTR atomic.Int64
	ctl, err := neutrino.Connect(neutrino.LocalNode, 0, chA.ID())
	if err != nil {
		t.Fatal(err)
	}
	defer ctl.Close()
	ctlDeadline := time.Now().Add(dur / 3)
	cwg.Go(func() {
		var data [24]byte
		var info int32
		for seq := uint64(1); time.Now().Before(ctlDeadline); seq++ {
			binary.NativeEndian.PutUint64(data[0:], clients)
			binary.NativeEndian.PutUint64(data[8:], seq)
			binary.NativeEndian.PutUint64(data[16:], ^seq)
			r := nto.Devctl(int32(ctl.ID()), cmd, unsafe.Pointer(&data[0]), len(data), &info, nil, 0, 0)
			ctlSent.Add(1)
			if r == int32(syscall.EINTR) {
				ctlEINTR.Add(1)
			}
		}
	})
	cwg.Wait()
	close(stop)
	bg.Wait()
	chA.Close()
	chB.Close()
	wgA.Wait()
	wgB.Wait()

	var total int64
	var per []int64
	for i := range trips {
		n := trips[i].Load()
		total += n
		per = append(per, n)
	}
	t.Logf("%d Devctl round trips in %v by %d goroutines (4 on a channel without ChannelUnblock), per goroutine %v. %d garbage collections meanwhile, %d SIGURG sent in all: %d duplicated, %d lost, %d corrupted",
		total, dur, clients, per, ms1.NumGC-ms0.NumGC, signals.Load(), dup.Load(), gap.Load(), corrupt.Load())
	t.Logf("control (devctl without blocking signals, same channel, %v): %d calls, %d returned EINTR, %d reached the server, so %d returned EINTR after the server had the command",
		dur/3, ctlSent.Load(), ctlEINTR.Load(), ctlDelivered.Load(), ctlEINTR.Load()-(ctlSent.Load()-ctlDelivered.Load()))
	if dup.Load() != 0 || gap.Load() != 0 || corrupt.Load() != 0 {
		t.Fatal("commands duplicated, lost or corrupted")
	}
	for i, n := range per {
		if n == 0 {
			t.Errorf("goroutine %d made no round trip", i)
		}
	}
	if total < int64(*floodMin/4) {
		t.Fatalf("only %d round trips, want at least %d", total, *floodMin/4)
	}
	if signals.Load() == 0 || ms1.NumGC == ms0.NumGC {
		t.Fatal("no signals sent or no garbage collection")
	}
}
