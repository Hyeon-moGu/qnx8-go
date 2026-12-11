//go:build qnx

// Command termcheck checks golang.org/x/term on QNX, on a pseudo terminal
// that github.com/creack/pty opens. It checks IsTerminal, GetSize after
// the master has set the size, MakeRaw and Restore through the termios
// flags and through what the line discipline then does, and ReadPassword.
//
// Each check prints one line. The last line is PASS or FAIL, and the exit
// status is 1 on failure.
package main

import (
	"bytes"
	"fmt"
	"os"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

var failed bool

func report(what string, ok bool, detail string) {
	res := "ok"
	if !ok {
		res = "FAIL"
		failed = true
	}
	fmt.Printf("%s: %s %s\n", what, detail, res)
}

func fatal(what string, err error) {
	fmt.Printf("%s: %v\nFAIL\n", what, err)
	os.Exit(1)
}

// fdOf returns the descriptor of f. File.Fd would put the descriptor in
// blocking mode, and the read deadlines below would no longer work.
func fdOf(f *os.File) int {
	rc, err := f.SyscallConn()
	if err != nil {
		fatal("SyscallConn", err)
	}
	fd := -1
	rc.Control(func(u uintptr) { fd = int(u) })
	return fd
}

// readFor reads from f until want has arrived or d has passed, and returns
// what arrived. With want nil it reads for the whole of d.
func readFor(f *os.File, want []byte, d time.Duration) []byte {
	var out []byte
	buf := make([]byte, 256)
	f.SetReadDeadline(time.Now().Add(d))
	defer f.SetReadDeadline(time.Time{})
	for want == nil || !bytes.Contains(out, want) {
		n, err := f.Read(buf)
		out = append(out, buf[:n]...)
		if err != nil {
			break
		}
	}
	return out
}

func termios(fd int) unix.Termios {
	t, err := unix.IoctlGetTermios(fd, unix.TIOCGETA)
	if err != nil {
		fatal("tcgetattr", err)
	}
	return *t
}

func main() {
	ptm, pts, err := pty.Open()
	if err != nil {
		fatal("pty.Open", err)
	}
	defer ptm.Close()
	defer pts.Close()
	fd := fdOf(pts)
	fmt.Printf("pseudo terminal %s\n", pts.Name())

	report("IsTerminal(pseudo terminal)", term.IsTerminal(fd), "true")
	r, w, err := os.Pipe()
	if err != nil {
		fatal("os.Pipe", err)
	}
	report("IsTerminal(pipe)", !term.IsTerminal(fdOf(r)), "false")
	r.Close()
	w.Close()

	// The size that the master sets is the size of the terminal.
	if err := pty.Setsize(ptm, &pty.Winsize{Rows: 33, Cols: 101}); err != nil {
		fatal("pty.Setsize", err)
	}
	width, height, err := term.GetSize(fd)
	report("GetSize after Setsize 101x33", err == nil && width == 101 && height == 33, fmt.Sprintf("%dx%d, %v", width, height, err))

	orig := termios(fd)
	report("before MakeRaw", orig.Lflag&unix.ICANON != 0 && orig.Lflag&unix.ECHO != 0,
		fmt.Sprintf("lflag %#x has ICANON and ECHO", orig.Lflag))

	// Raw mode.
	old, err := term.MakeRaw(fd)
	if err != nil {
		fatal("MakeRaw", err)
	}
	raw := termios(fd)
	report("MakeRaw: ECHO ICANON ISIG IEXTEN off", raw.Lflag&(unix.ECHO|unix.ICANON|unix.ISIG|unix.IEXTEN) == 0, fmt.Sprintf("lflag %#x", raw.Lflag))
	report("MakeRaw: OPOST off", raw.Oflag&unix.OPOST == 0, fmt.Sprintf("oflag %#x", raw.Oflag))
	report("MakeRaw: ICRNL off", raw.Iflag&unix.ICRNL == 0, fmt.Sprintf("iflag %#x", raw.Iflag))
	report("MakeRaw: CS8", raw.Cflag&unix.CSIZE == unix.CS8, fmt.Sprintf("cflag %#x", raw.Cflag))
	report("MakeRaw: VMIN 1 VTIME 0", raw.Cc[unix.VMIN] == 1 && raw.Cc[unix.VTIME] == 0, fmt.Sprintf("VMIN %d VTIME %d", raw.Cc[unix.VMIN], raw.Cc[unix.VTIME]))
	// Bytes reach the reader at once and unchanged, and are not echoed.
	ptm.Write([]byte("x\r"))
	got := readFor(pts, []byte("x\r"), 2*time.Second)
	report("raw: \"x\\r\" without a newline is read", bytes.Equal(got, []byte("x\r")), fmt.Sprintf("read %q", got))
	echo := readFor(ptm, nil, 300*time.Millisecond)
	report("raw: no echo", len(echo) == 0, fmt.Sprintf("master read %q", echo))

	// Back to the original mode.
	if err := term.Restore(fd, old); err != nil {
		fatal("Restore", err)
	}
	now := termios(fd)
	report("Restore: termios as before MakeRaw", now == orig, fmt.Sprintf("lflag %#x iflag %#x oflag %#x", now.Lflag, now.Iflag, now.Oflag))
	// A line is read only when it is complete, and it is echoed.
	ptm.Write([]byte("ab"))
	got = readFor(pts, nil, 300*time.Millisecond)
	report("canonical: \"ab\" alone is not read", len(got) == 0, fmt.Sprintf("read %q", got))
	echo = readFor(ptm, []byte("ab"), 2*time.Second)
	report("canonical: \"ab\" is echoed", bytes.Contains(echo, []byte("ab")), fmt.Sprintf("master read %q", echo))
	ptm.Write([]byte("\r"))
	got = readFor(pts, []byte("\n"), 2*time.Second)
	report("canonical: after \"\\r\" the line is read", bytes.Equal(got, []byte("ab\n")), fmt.Sprintf("read %q", got))
	readFor(ptm, nil, 100*time.Millisecond)

	// ReadPassword, the usual way: a blocking descriptor from File.Fd.
	tty2, err := os.OpenFile(pts.Name(), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		fatal("open "+pts.Name(), err)
	}
	defer tty2.Close()
	type result struct {
		b   []byte
		err error
	}
	done := make(chan result, 1)
	go func() {
		b, err := term.ReadPassword(int(tty2.Fd()))
		done <- result{b, err}
	}()
	// Wait until ReadPassword has turned the echo off, then type.
	deadline := time.Now().Add(5 * time.Second)
	for termios(fd).Lflag&unix.ECHO != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	ptm.Write([]byte("secret\r"))
	select {
	case res := <-done:
		report("ReadPassword", res.err == nil && string(res.b) == "secret", fmt.Sprintf("%q, %v", res.b, res.err))
	case <-time.After(5 * time.Second):
		report("ReadPassword", false, "no result after 5 s")
	}
	echo = readFor(ptm, nil, 300*time.Millisecond)
	report("ReadPassword: no echo", !bytes.Contains(echo, []byte("secret")), fmt.Sprintf("master read %q", echo))
	now = termios(fd)
	report("ReadPassword: termios restored", now == orig, fmt.Sprintf("lflag %#x", now.Lflag))

	if failed {
		fmt.Println("FAIL")
		os.Exit(1)
	}
	fmt.Println("PASS")
}
