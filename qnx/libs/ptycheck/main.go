//go:build qnx

// Command ptycheck checks github.com/creack/pty on QNX.
//
//   - Start runs /bin/sh -c "echo hello" on a pseudo terminal. The output
//     is read from the master, and the shell must exit with status 0.
//   - Setsize and GetsizeFull on the master give back the size that was
//     set, and Getsize gives its rows and columns.
//   - StartWithSize runs this program again as a child (-child). The child
//     reports what it sees: the size of its terminal, whether its standard
//     input is a terminal, whether /dev/tty opens (the pseudo terminal is
//     its controlling terminal) and whether it leads its session. Then the
//     master sets a new size, and the child reports the SIGWINCH it gets
//     and the new size.
//
// Each check prints one line. The last line is PASS or FAIL, and the exit
// status is 1 on failure.
package main

import (
	"bufio"
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/creack/pty"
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

// child runs on the pseudo terminal that the parent started it on.
func child() {
	winch := make(chan os.Signal, 1)
	signal.Notify(winch, syscall.SIGWINCH)
	rows, cols, err := pty.Getsize(os.Stdin)
	fmt.Printf("child: size %dx%d %v\n", cols, rows, err)
	sid, err := syscall.Getsid(0)
	fmt.Printf("child: session leader %v\n", err == nil && sid == os.Getpid())
	if f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0); err == nil {
		fmt.Println("child: /dev/tty opened")
		f.Close()
	} else {
		fmt.Printf("child: /dev/tty: %v\n", err)
	}
	fmt.Println("child: ready")
	select {
	case <-winch:
		rows, cols, err = pty.Getsize(os.Stdin)
		fmt.Printf("child: SIGWINCH, size %dx%d %v\n", cols, rows, err)
	case <-time.After(10 * time.Second):
		fmt.Println("child: no SIGWINCH within 10 s")
	}
}

// readAll reads the master until the child side is closed or d has
// passed. It returns the output and the error that ended the reading.
func readAll(f *os.File, d time.Duration) ([]byte, error) {
	var out bytes.Buffer
	f.SetReadDeadline(time.Now().Add(d))
	_, err := io.Copy(&out, f)
	return out.Bytes(), err
}

func main() {
	isChild := flag.Bool("child", false, "run as the child of the StartWithSize check")
	flag.Parse()
	if *isChild {
		child()
		return
	}

	// Start: echo hello.
	cmd := exec.Command("/bin/sh", "-c", "echo hello")
	f, err := pty.Start(cmd)
	if err != nil {
		fatal("pty.Start", err)
	}
	fmt.Printf("Start: /bin/sh -c \"echo hello\" on %s\n", f.Name())
	out, rerr := readAll(f, 10*time.Second)
	werr := cmd.Wait()
	f.Close()
	report("Start: output", string(out) == "hello\r\n", fmt.Sprintf("%q (reading ended with %v)", out, rerr))
	report("Start: exit status", werr == nil && cmd.ProcessState.ExitCode() == 0, fmt.Sprintf("%v", cmd.ProcessState))

	// Setsize and GetsizeFull on a pair that Open returns.
	ptm, pts, err := pty.Open()
	if err != nil {
		fatal("pty.Open", err)
	}
	want := pty.Winsize{Rows: 40, Cols: 132, X: 1056, Y: 640}
	if err := pty.Setsize(ptm, &want); err != nil {
		fatal("pty.Setsize", err)
	}
	ws, err := pty.GetsizeFull(ptm)
	report("Setsize 132x40 (1056x640 pixels), GetsizeFull", err == nil && *ws == want, fmt.Sprintf("%+v %v", *ws, err))
	rows, cols, err := pty.Getsize(pts)
	report("Getsize on the terminal side", err == nil && rows == 40 && cols == 132, fmt.Sprintf("%dx%d %v", cols, rows, err))
	ptm.Close()
	pts.Close()

	// StartWithSize: the child on its own terminal.
	self, err := os.Executable()
	if err != nil {
		fatal("os.Executable", err)
	}
	cmd = exec.Command(self, "-child")
	f, err = pty.StartWithSize(cmd, &pty.Winsize{Rows: 25, Cols: 90})
	if err != nil {
		fatal("pty.StartWithSize", err)
	}
	fmt.Printf("StartWithSize: %s -child on %s, 90x25\n", "ptycheck", f.Name())
	f.SetReadDeadline(time.Now().Add(20 * time.Second))
	sc := bufio.NewScanner(f)
	var lines []string
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		lines = append(lines, line)
		fmt.Println("  " + line)
		if line == "child: ready" {
			if err := pty.Setsize(f, &pty.Winsize{Rows: 50, Cols: 160}); err != nil {
				fatal("pty.Setsize", err)
			}
		}
	}
	werr = cmd.Wait()
	f.Close()
	has := func(s string) bool {
		for _, l := range lines {
			if l == s {
				return true
			}
		}
		return false
	}
	report("child: size", has("child: size 90x25 <nil>"), "90x25")
	report("child: session leader", has("child: session leader true"), "true")
	report("child: controlling terminal", has("child: /dev/tty opened"), "/dev/tty opens")
	report("child: SIGWINCH after Setsize 160x50", has("child: SIGWINCH, size 160x50 <nil>"), "160x50")
	report("child: exit status", werr == nil, fmt.Sprintf("%v", cmd.ProcessState))

	if failed {
		fmt.Println("FAIL")
		os.Exit(1)
	}
	fmt.Println("PASS")
}
