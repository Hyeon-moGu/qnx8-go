// Command spawn-eintr-go starts processes with os/exec while SIGUSR1
// arrives, and os/signal.Notify catches the signal. It reports whether
// the starts succeed and what signal mask the children start with. It is
// the Go-level counterpart of qnx/tests/facts/spawn-eintr.c. On qnx,
// package syscall starts children with posix_spawn. A signal arriving on
// the calling thread interrupts posix_spawn with EINTR.
//
// The child is the C helper in child/, built with the compiler of the SDP.
//
//	spawn-eintr-go stall CHILD SECONDS GAP...
//
// GAP is in microseconds, and -1 means no signals. For each GAP:
//   - a second process ("CHILD flood PID GAP") sends SIGUSR1 to this one
//     with GAP between signals
//   - this process starts "CHILD" with os/exec, one after the other, for
//     SECONDS. CHILD exits immediately.
//   - the main goroutine, locked to the main thread, does the starting
//
// A GAP written N@1 sends the signals to thread 1, the main thread. A
// plain GAP sends them to the process, which delivers each to one of its
// threads that does not block it. The program prints counts only:
//   - the starts
//   - the failed starts, by error
//   - the signals sent and received
//
// The fact checked is that every start succeeds while signals arrive.
// Package syscall blocks signals in the thread that calls posix_spawn,
// and restarts posix_spawn after EINTR. The program exits 1 if a start
// failed. Give a GAP of -1 first to compare with.
//
//	spawn-eintr-go mask CHILD WANT
//
// The mask mode starts "CHILD mask" 400 times from 8 concurrent goroutines
// while signals arrive with a gap of 1000 us. It checks that every child
// reports the signal mask WANT, in hex. A child of os/exec starts with the
// mask of the thread that starts it, as after fork and exec. For a signal
// that the runtime leaves alone, such as SIGUSR1, that is the mask the Go
// program started with. WANT is then what "CHILD mask" prints when it
// starts the same way as this program, either from the shell or through
// "CHILD exec-blocked", which adds SIGUSR1 (0x8000) to the mask. The
// runtime unblocks the signals it must be able to receive, such as
// SIGTERM. A program started through "CHILD exec-blocked-term" has SIGTERM
// (0x4000) in its mask, and its children start without it. On QNX 8.0 the
// mask a process reads also has the top eight signals (57 to 64) set. The
// program exits 1 if a child reported another mask.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

func init() {
	runtime.LockOSThread() // the main goroutine stays on the main thread
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: spawn-eintr-go stall CHILD SECONDS GAP... | mask CHILD WANT")
	os.Exit(2)
}

var received atomic.Int64

// flood starts the sending process for gap, in microseconds. The process
// sends to thread tid if tid is not empty. flood returns a function that
// stops the process and returns the number of signals it sent.
func flood(child string, gap int, tid string) func() int {
	if gap < 0 {
		return func() int { return 0 }
	}
	args := []string{"flood", strconv.Itoa(os.Getpid()), strconv.Itoa(gap)}
	if tid != "" {
		args = append(args, tid)
	}
	c := exec.Command(child, args...)
	var out strings.Builder
	c.Stdout = &out
	if err := c.Start(); err != nil {
		fmt.Println("flood:", err)
		os.Exit(1)
	}
	return func() int {
		c.Process.Signal(syscall.SIGTERM)
		c.Wait()
		n, _ := strconv.Atoi(strings.TrimSpace(out.String()))
		return n
	}
}

func stall(child string, secs int, gaps []string) {
	failed := 0
	for _, arg := range gaps {
		g, tid, _ := strings.Cut(arg, "@")
		gap, err := strconv.Atoi(g)
		if err != nil {
			usage()
		}
		received.Store(0)
		stop := flood(child, gap, tid)
		starts := 0
		fails := map[string]int{}
		t0 := time.Now()
		for time.Since(t0) < time.Duration(secs)*time.Second {
			err := exec.Command(child).Run()
			starts++
			if err != nil {
				fails[err.Error()]++
			}
		}
		sent := stop()
		what := fmt.Sprintf("gap %d us", gap)
		if tid != "" {
			what += ", to thread " + tid
		}
		if gap < 0 {
			what = "no signals"
		}
		fmt.Printf("%s: signals sent %d, received %d; starts %d; failed %d %v\n",
			what, sent, received.Load(), starts, total(fails), fails)
		failed += total(fails)
	}
	if failed > 0 {
		fmt.Printf("result: %d starts failed\n", failed)
		os.Exit(1)
	}
	fmt.Println("result: every start succeeded")
}

func total(m map[string]int) int {
	n := 0
	for _, v := range m {
		n += v
	}
	return n
}

func mask(child, want string) {
	stop := flood(child, 1000, "")
	var mu sync.Mutex
	seen := map[string]int{}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				out, err := exec.Command(child, "mask").Output()
				s := strings.TrimSpace(string(out))
				if err != nil {
					s = "error: " + err.Error()
				}
				mu.Lock()
				seen[s]++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	sent := stop()
	w, err := strconv.ParseUint(strings.TrimPrefix(want, "0x"), 16, 64)
	if err != nil {
		usage()
	}
	wants := fmt.Sprintf("0x%016x", w)
	fmt.Printf("signals sent %d, received %d; masks the children reported: %v\n", sent, received.Load(), seen)
	if len(seen) == 1 && seen[wants] == 400 {
		fmt.Printf("ok: all 400 children started with mask %s\n", wants)
		return
	}
	fmt.Printf("FAIL: want mask %s in all 400 children\n", wants)
	os.Exit(1)
}

func main() {
	if len(os.Args) < 3 {
		usage()
	}
	c := make(chan os.Signal, 64)
	signal.Notify(c, syscall.SIGUSR1)
	go func() {
		for range c {
			received.Add(1)
		}
	}()
	child := os.Args[2]
	switch os.Args[1] {
	case "stall":
		if len(os.Args) < 5 {
			usage()
		}
		secs, _ := strconv.Atoi(os.Args[3])
		stall(child, secs, os.Args[4:])
	case "mask":
		if len(os.Args) != 4 {
			usage()
		}
		mask(child, os.Args[3])
	default:
		usage()
	}
}
