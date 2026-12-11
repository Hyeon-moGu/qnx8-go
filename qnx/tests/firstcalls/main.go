// firstcalls checks the first calls a process makes into the C library
// when several threads make them at the same moment.
//
// The C library sets up malloc in the first call to it. A C program makes
// that call in its start-up code, before main. A Go program without cgo
// has no such code, so the runtime makes the call when it starts. Without
// it the first call would come from the first C library function that
// allocates, here posix_spawn, fdopendir or the host name cache.
//
// Each run is a new process in which T threads wait for a start flag and
// then all do the same thing once:
//
//	spawn     start a child (posix_spawn)
//	readdir   read a directory (fdopendir)
//	hostname  ask for the host name (confstr)
//
// A run fails when the process does not exit with status 0. The program
// must not link libsocket, so that no start-up code of another library
// makes the first call.
//
// Usage:
//
//	firstcalls loop N [T]    N runs of each kind with T threads (default 4)
//	firstcalls run KIND [T]  one run
//	firstcalls child         exit at once
package main

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
)

var kinds = []string{"spawn", "readdir", "hostname"}

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	switch os.Args[1] {
	case "child":
		return
	case "run":
		if len(os.Args) < 3 {
			usage()
		}
		run(os.Args[2], threads(3))
	case "loop":
		if len(os.Args) < 3 {
			usage()
		}
		n, err := strconv.Atoi(os.Args[2])
		if err != nil || n < 1 {
			usage()
		}
		loop(n, threads(3))
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: firstcalls loop N [T] | run KIND [T] | child")
	os.Exit(2)
}

func threads(arg int) int {
	if len(os.Args) <= arg {
		return 4
	}
	t, err := strconv.Atoi(os.Args[arg])
	if err != nil || t < 1 {
		usage()
	}
	return t
}

// once does the first C library call of the given kind.
func once(kind string) error {
	switch kind {
	case "spawn":
		pid, err := syscall.ForkExec(os.Args[0], []string{os.Args[0], "child"},
			&syscall.ProcAttr{Files: []uintptr{0, 1, 2}})
		if err != nil {
			return err
		}
		var ws syscall.WaitStatus
		for {
			_, err = syscall.Wait4(pid, &ws, 0, nil)
			if err != syscall.EINTR {
				break
			}
		}
		if err != nil {
			return err
		}
		if !ws.Exited() || ws.ExitStatus() != 0 {
			return fmt.Errorf("child: wait status %#x", uint32(ws))
		}
		return nil
	case "readdir":
		_, err := os.ReadDir("/proc/boot")
		return err
	case "hostname":
		_, err := os.Hostname()
		return err
	}
	usage()
	return nil
}

func run(kind string, t int) {
	var ready, done sync.WaitGroup
	var start atomic.Bool
	var bad atomic.Int32
	ready.Add(t)
	done.Add(t)
	for i := 0; i < t; i++ {
		go func() {
			defer done.Done()
			runtime.LockOSThread()
			ready.Done()
			for !start.Load() {
			}
			if err := once(kind); err != nil {
				fmt.Fprintln(os.Stderr, kind+":", err)
				bad.Add(1)
			}
		}()
	}
	ready.Wait()
	start.Store(true)
	done.Wait()
	if bad.Load() != 0 {
		os.Exit(1)
	}
}

func loop(n, t int) {
	failed := false
	for _, kind := range kinds {
		fails := 0
		for i := 0; i < n; i++ {
			out, err := exec.Command(os.Args[0], "run", kind, strconv.Itoa(t)).CombinedOutput()
			if err == nil {
				continue
			}
			fails++
			if fails == 1 {
				fmt.Printf("%s: first failure in run %d: %v\n%s", kind, i+1, err, head(out, 6))
			}
		}
		fmt.Printf("%s: runs %d, threads %d, failures %d\n", kind, n, t, fails)
		if fails != 0 {
			failed = true
		}
	}
	if failed {
		fmt.Println("FAIL")
		os.Exit(1)
	}
	fmt.Println("PASS")
}

// head returns the first n lines of b.
func head(b []byte, n int) []byte {
	for i, c := range b {
		if c == '\n' {
			n--
			if n == 0 {
				return b[:i+1]
			}
		}
	}
	return b
}
