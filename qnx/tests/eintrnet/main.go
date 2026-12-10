// Command eintrnet checks that calls made through packages net, time,
// syscall and golang.org/x/sys/unix do not fail with EINTR while the
// process receives signals. It also checks that connections always know
// their addresses. QNX has no SA_RESTART. So a signal that arrives while
// a thread waits for the reply to a message can make the call fail with
// EINTR. Most C library calls are messages to a server.
//
// For the given number of seconds (default 10) the load is:
//   - child processes started one after another by two goroutines, for
//     SIGCHLD. The program asks for SIGCHLD with signal.Notify. On qnx the
//     runtime otherwise leaves it at its default action and no handler
//     runs.
//   - a CPU-bound goroutine per P, for preemption signals
//   - a goroutine that runs the garbage collector in a loop, for
//     stop-the-world preemption
//   - with -signals, also SIGUSR1 sent to the process by one of its
//     goroutines as fast as it can, caught with signal.Notify
//
// Meanwhile goroutines loop over:
//
//   - net.Listen, net.Dial and Accept on 127.0.0.1. The loop checks that
//     the listener's Addr and both connections' LocalAddr and RemoteAddr
//     are set, and calls SetNoDelay on the dialled connection.
//   - time.LoadLocation of a zone in the directory named by ZONEINFO,
//     which the program writes
//   - syscall.Socket, Getsockname, Fstat, Open and Read
//   - the same five through golang.org/x/sys/unix
//
// It prints, per call, the number of calls, of EINTR errors, of other
// errors and of missing addresses. It exits with status 1 if any of them
// is not zero.
//
// Usage: eintrnet [-signals] [seconds]
//
// golang.org/x/sys has no qnx support upstream. So build in a workspace
// that replaces it by the patched checkout ($QNX8GO_WORK/x-sys, see
// scripts/xsys-apply.sh), as scripts/showcase-check.sh does. Use a
// go.work outside this directory with
//
//	go 1.27
//	use /path/to/qnx/tests/eintrnet
//	replace golang.org/x/sys => /path/to/x-sys
//
// and GOWORK=/path/to/go.work GOOS=qnx GOARCH=amd64 CGO_ENABLED=0 go build.
package main

import (
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// A counter counts the results of one kind of call.
type counter struct {
	name                         string
	calls, eintr, other, nilAddr atomic.Int64
	once                         sync.Once
	firstOther                   string
}

var counters []*counter

func newCounter(name string) *counter {
	c := &counter{name: name}
	counters = append(counters, c)
	return c
}

// add counts one call that returned err.
func (c *counter) add(err error) {
	c.calls.Add(1)
	switch {
	case err == nil:
	case errors.Is(err, syscall.EINTR):
		c.eintr.Add(1)
	default:
		c.other.Add(1)
		c.once.Do(func() { c.firstOther = err.Error() })
	}
}

// addr counts a missing address.
func (c *counter) addr(a net.Addr) {
	if ta, ok := a.(*net.TCPAddr); !ok || ta == nil {
		c.nilAddr.Add(1)
	}
}

var (
	cListen   = newCounter("net.Listen")
	cDial     = newCounter("net.Dial")
	cAccept   = newCounter("Listener.Accept")
	cNoDelay  = newCounter("TCPConn.SetNoDelay")
	cLoadLoc  = newCounter("time.LoadLocation")
	cSocket   = newCounter("syscall.Socket")
	cSockname = newCounter("syscall.Getsockname")
	cFstat    = newCounter("syscall.Fstat")
	cOpen     = newCounter("syscall.Open")
	cRead     = newCounter("syscall.Read")
	cUSocket  = newCounter("unix.Socket")
	cUSockn   = newCounter("unix.Getsockname")
	cUFstat   = newCounter("unix.Fstat")
	cUOpen    = newCounter("unix.Open")
	cURead    = newCounter("unix.Read")
)

// tzif returns a minimal version 1 TZif file with one zone, "TST", at
// UTC+1.
func tzif() []byte {
	b := []byte("TZif")
	b = append(b, 0) // version 1
	b = append(b, make([]byte, 15)...)
	for _, n := range []uint32{0, 0, 0, 0, 1, 4} { // isut, isstd, leap, time, type, char counts
		b = binary.BigEndian.AppendUint32(b, n)
	}
	b = binary.BigEndian.AppendUint32(b, 3600) // utoff
	b = append(b, 0, 0)                        // isdst, abbreviation index
	return append(b, "TST\x00"...)
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "eintrnet:", err)
		os.Exit(2)
	}
}

// closeNoEINTR closes fd with close, which is not restarted. On QNX, if
// close fails with EINTR, the descriptor is still open. So closeNoEINTR
// closes it again until the close is not interrupted. EBADF then means
// that the first close did it.
func closeNoEINTR(close func(int) error, fd int) {
	if close(fd) == syscall.EINTR {
		for {
			err := close(fd)
			if err != syscall.EINTR {
				return
			}
		}
	}
}

func netOnce() {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	cListen.add(err)
	if err != nil {
		return
	}
	defer ln.Close()
	cListen.addr(ln.Addr())
	if ta, ok := ln.Addr().(*net.TCPAddr); !ok || ta == nil {
		return
	}
	var closing atomic.Bool
	done := make(chan net.Conn, 1)
	go func() {
		c, err := ln.Accept()
		if !closing.Load() || err == nil {
			cAccept.add(err)
		}
		if err == nil {
			cAccept.addr(c.LocalAddr())
			cAccept.addr(c.RemoteAddr())
		}
		done <- c
	}()
	c, err := net.Dial("tcp", ln.Addr().String())
	cDial.add(err)
	if err != nil {
		closing.Store(true)
		ln.Close()
	} else {
		cDial.addr(c.LocalAddr())
		cDial.addr(c.RemoteAddr())
		cNoDelay.add(c.(*net.TCPConn).SetNoDelay(true))
		c.Close()
	}
	if ac := <-done; ac != nil {
		ac.Close()
	}
}

func timeOnce() {
	_, err := time.LoadLocation("Test/Zone")
	cLoadLoc.add(err)
}

func syscallOnce(path string, ffd int, buf []byte) {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	cSocket.add(err)
	if err == nil {
		_, err = syscall.Getsockname(fd)
		cSockname.add(err)
		closeNoEINTR(syscall.Close, fd)
	}
	var st syscall.Stat_t
	cFstat.add(syscall.Fstat(ffd, &st))
	fd, err = syscall.Open(path, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
	cOpen.add(err)
	if err == nil {
		_, err = syscall.Read(fd, buf)
		cRead.add(err)
		closeNoEINTR(syscall.Close, fd)
	}
}

func unixOnce(path string, ffd int, buf []byte) {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM, 0)
	cUSocket.add(err)
	if err == nil {
		_, err = unix.Getsockname(fd)
		cUSockn.add(err)
		closeNoEINTR(unix.Close, fd)
	}
	var st unix.Stat_t
	cUFstat.add(unix.Fstat(ffd, &st))
	fd, err = unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC, 0)
	cUOpen.add(err)
	if err == nil {
		_, err = unix.Read(fd, buf)
		cURead.add(err)
		closeNoEINTR(unix.Close, fd)
	}
}

func main() {
	sigs := flag.Bool("signals", false, "also send SIGUSR1 to the process as fast as possible")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: eintrnet [-signals] [seconds]")
		flag.PrintDefaults()
	}
	flag.Parse()
	secs := 10
	if flag.NArg() > 0 {
		var err error
		secs, err = strconv.Atoi(flag.Arg(0))
		must(err)
	}

	// Ask for SIGCHLD, so that every child that exits runs the runtime's
	// handler on some thread.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGCHLD)

	dir, err := os.MkdirTemp("", "eintrnet")
	must(err)
	defer os.RemoveAll(dir)
	zdir := filepath.Join(dir, "zoneinfo")
	must(os.MkdirAll(filepath.Join(zdir, "Test"), 0o755))
	must(os.WriteFile(filepath.Join(zdir, "Test", "Zone"), tzif(), 0o644))
	must(os.Setenv("ZONEINFO", zdir))
	if _, err := time.LoadLocation("Test/Zone"); err != nil {
		must(fmt.Errorf("the zone file is not usable: %v", err))
	}
	path := filepath.Join(dir, "data")
	must(os.WriteFile(path, make([]byte, 4096), 0o644))
	f, err := os.Open(path)
	must(err)
	defer f.Close()
	ffd := int(f.Fd())

	var stop atomic.Bool
	var wg sync.WaitGroup
	run := func(n int, fn func()) {
		for range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for !stop.Load() {
					fn()
				}
			}()
		}
	}

	// Load.
	var children, gcs, sent atomic.Int64
	run(2, func() {
		exec.Command("/proc/boot/echo").Run()
		children.Add(1)
	})
	var spin atomic.Int64
	run(runtime.GOMAXPROCS(0), func() {
		x := int64(0)
		for i := range int64(1e6) {
			x += i
		}
		spin.Add(x & 1)
	})
	run(1, func() {
		runtime.GC()
		gcs.Add(1)
	})
	if *sigs {
		c := make(chan os.Signal, 1)
		signal.Notify(c, syscall.SIGUSR1)
		go func() {
			for range c {
			}
		}()
		pid := os.Getpid()
		run(1, func() {
			for range 100 {
				syscall.Kill(pid, syscall.SIGUSR1)
			}
			sent.Add(100)
			runtime.Gosched()
		})
	}

	// Calls.
	run(2, netOnce)
	run(1, timeOnce)
	run(1, func() { syscallOnce(path, ffd, make([]byte, 512)) })
	run(1, func() { unixOnce(path, ffd, make([]byte, 512)) })

	time.Sleep(time.Duration(secs) * time.Second)
	stop.Store(true)
	wg.Wait()

	fmt.Printf("%d s on %s/%s, GOMAXPROCS %d: %d child processes, %d GCs, %d SIGUSR1 sent\n",
		secs, runtime.GOOS, runtime.GOARCH, runtime.GOMAXPROCS(0), children.Load(), gcs.Load(), sent.Load())
	fmt.Printf("%-20s %9s %7s %7s %9s\n", "call", "calls", "EINTR", "other", "nil addr")
	bad := false
	for _, c := range counters {
		fmt.Printf("%-20s %9d %7d %7d %9d", c.name, c.calls.Load(), c.eintr.Load(), c.other.Load(), c.nilAddr.Load())
		if c.other.Load() > 0 {
			fmt.Printf("  (first: %s)", c.firstOther)
		}
		fmt.Println()
		if c.calls.Load() == 0 || c.eintr.Load()+c.other.Load()+c.nilAddr.Load() > 0 {
			bad = true
		}
	}
	if bad {
		fmt.Println("FAIL")
		os.Exit(1)
	}
	fmt.Println("PASS")
}
