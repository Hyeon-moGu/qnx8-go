// Command stwsyscall shows a stop-the-world that waits for a goroutine
// which entered a blocking system call at the moment the world was being
// stopped.
//
// A child process runs two kinds of goroutines for -dur:
//
//   - -readers goroutines that enter blocking system calls at a high rate.
//     With -mode dep (the default) each one blocks in read(2) on a
//     separate pipe. A partner goroutine of the same process writes the
//     byte that ends the read. With -mode timed each one calls
//     nanosleep(2) for -block, a call that ends by itself.
//   - one goroutine that calls runtime.GC in a loop and times every call.
//     runtime.GC stops the world twice per cycle.
//
// A stop-the-world must take the P of every goroutine that sits in a
// system call. A goroutine can switch to the system-call state just after
// the stopping thread looked at its P. Then nothing else takes that P
// while the call lasts, and the stop waits for the call to return. In
// -mode timed that is up to -block. In -mode dep the call can only return
// when the partner goroutine runs, which it cannot while the world is
// being stopped. The stop then lasts until sysmon wakes from the long
// sleep it takes while a stop is pending. That sleep is 60 s, or less if a
// timer is due earlier. This program has no timers, but the runtime's
// scavenger often sleeps on a timer of about 1 s. So stalls of about 1 s
// occur too.
//
// The parent process starts -runs children one after the other and prints
// their lines:
//
//	beat t=...                     every 250 ms while GC calls return
//	stall gc=N ms=X                a runtime.GC call took longer than -stall
//	watchdog: no output for 5s     a stall is in progress
//	end ...                        the child's totals, including the largest
//	                               stop-the-world "stopping" time from
//	                               runtime/metrics (upper bucket bound)
//
// It ends with a summary of:
//   - runs and run time
//   - runtime.GC calls and blocking calls entered
//   - stalls and the longest stall
//   - the rates of stalls per minute and per million calls
//
// With -dump, the first stall that lasts longer than the watchdog time is
// ended with SIGQUIT and GOTRACEBACK=crash. The child's goroutine and
// thread dump is written to -dumpfile, and that child run ends there.
//
// A run without a stall does not show the absence of the race. The race
// window is narrow. Its rate depends on how often threads are descheduled
// between two instructions of the runtime, and a loaded host or a virtual
// machine makes it more likely. The signature of the race is a stall with
// a matching stwstop_gc_max_ms on the end line. Such a stall lasts about
// 60 s or 1 s in -mode dep, or about -block in -mode timed. Shorter stalls
// with a small stwstop_gc_max_ms have other causes. A busy virtual machine
// can produce GC calls of 100 ms and more.
//
// Build it with go build, without cgo or build tags, for any GOOS with
// pipes and nanosleep, for example GOOS=linux or GOOS=qnx.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"runtime/metrics"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

var (
	child     = flag.Bool("child", false, "run as the child (internal)")
	mode      = flag.String("mode", "dep", "dep: read on a pipe written by a partner goroutine; timed: nanosleep for -block")
	readers   = flag.Int("readers", 8, "goroutines entering blocking system calls")
	dur       = flag.Duration("dur", time.Minute, "run time of each child")
	block     = flag.Duration("block", 50*time.Millisecond, "length of each nanosleep in -mode timed")
	stallMin  = flag.Duration("stall", 100*time.Millisecond, "report runtime.GC calls longer than this")
	runs      = flag.Int("runs", 1, "number of child runs")
	watchdog  = flag.Duration("watchdog", 5*time.Second, "silence after which a stall is reported as in progress")
	dump      = flag.Bool("dump", false, "end the first long stall with SIGQUIT (GOTRACEBACK=crash) and save the dump")
	dumpFile  = flag.String("dumpfile", "stwsyscall-dump.txt", "where -dump writes the child's dump")
	maxExtend = flag.Duration("maxextend", 200*time.Second, "kill a child that runs this much longer than -dur")
)

// endExtra, if set by another file built with this one, adds fields to
// the child's "end" line. It is used with instrumented runtimes.
var endExtra func() string

func main() {
	flag.Parse()
	if *child {
		runChild()
		return
	}
	runParent()
}

// ---- child ----

func runChild() {
	var entries atomic.Int64
	switch *mode {
	case "dep":
		for range *readers {
			var p [2]int
			if err := syscall.Pipe(p[:]); err != nil {
				fmt.Println("pipe:", err)
				os.Exit(1)
			}
			kick := make(chan struct{})
			go func() { // reader
				var b [1]byte
				for {
					kick <- struct{}{}
					entries.Add(1)
					for {
						n, err := syscall.Read(p[0], b[:])
						if err == syscall.EINTR {
							continue
						}
						if n != 1 || err != nil {
							fmt.Println("read:", n, err)
							os.Exit(1)
						}
						break
					}
				}
			}()
			go func() { // the partner, which ends each read
				b := []byte{1}
				for range kick {
					// Let the reader get into read(2) first.
					runtime.Gosched()
					runtime.Gosched()
					for {
						n, err := syscall.Write(p[1], b)
						if err == syscall.EINTR {
							continue
						}
						if n != 1 || err != nil {
							fmt.Println("write:", n, err)
							os.Exit(1)
						}
						break
					}
				}
			}()
		}
	case "timed":
		ts := syscall.NsecToTimespec(int64(*block))
		for range *readers {
			go func() {
				for {
					entries.Add(1)
					t := ts
					for syscall.Nanosleep(&t, &t) == syscall.EINTR {
					}
				}
			}()
		}
	default:
		fmt.Println("unknown -mode", *mode)
		os.Exit(2)
	}

	// Some live heap, so that each cycle has marking to do.
	live := make([][]byte, 256)
	for i := range live {
		live[i] = make([]byte, 4096)
	}

	start := time.Now()
	lastBeat := start
	var gcs, stalls int64
	var longest time.Duration
	for time.Since(start) < *dur {
		t := time.Now()
		runtime.GC()
		d := time.Since(t)
		gcs++
		live[gcs%int64(len(live))] = make([]byte, 4096)
		if d > *stallMin {
			stalls++
			longest = max(longest, d)
			fmt.Printf("stall gc=%d ms=%.3f at=%.3fs entries=%d\n", gcs, float64(d)/1e6, time.Since(start).Seconds(), entries.Load())
		}
		if now := time.Now(); now.Sub(lastBeat) >= 250*time.Millisecond {
			lastBeat = now
			fmt.Printf("beat t=%.1fs gcs=%d entries=%d\n", now.Sub(start).Seconds(), gcs, entries.Load())
		}
	}
	el := time.Since(start)
	extra := ""
	if endExtra != nil {
		extra = " " + endExtra()
	}
	fmt.Printf("end%s go=%s %s/%s GOMAXPROCS=%d NumCPU=%d mode=%s readers=%d secs=%.3f gcs=%d entries=%d stalls=%d longest_ms=%.3f stwstop_gc_max_ms=%s stwstop_other_max_ms=%s\n",
		extra, runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.GOMAXPROCS(0), runtime.NumCPU(),
		*mode, *readers, el.Seconds(), gcs, entries.Load(), stalls, float64(longest)/1e6,
		histMax("/sched/pauses/stopping/gc:seconds"), histMax("/sched/pauses/stopping/other:seconds"))
	os.Exit(0)
}

// histMax returns the upper bound, in ms, of the highest non-empty bucket
// of a runtime/metrics histogram of seconds.
func histMax(name string) string {
	s := []metrics.Sample{{Name: name}}
	metrics.Read(s)
	if s[0].Value.Kind() != metrics.KindFloat64Histogram {
		return "n/a"
	}
	h := s[0].Value.Float64Histogram()
	for i := len(h.Counts) - 1; i >= 0; i-- {
		if h.Counts[i] != 0 {
			return strconv.FormatFloat(h.Buckets[i+1]*1e3, 'g', 4, 64)
		}
	}
	return "0"
}

// ---- parent ----

type totals struct {
	runs, dumped         int
	secs                 float64
	gcs, entries, stalls int64
	longestMS            float64
	watchdogs            int
}

func runParent() {
	// No core files from the dumps. The limit is 1 byte, not 0, because
	// Linux ignores a limit of 0 when core_pattern is a pipe, but not 1.
	syscall.Setrlimit(syscall.RLIMIT_CORE, &syscall.Rlimit{Cur: 1, Max: 1})
	self, err := os.Executable()
	if err != nil {
		self = os.Args[0]
	}
	fmt.Printf("stwsyscall: %s/%s mode=%s readers=%d dur=%s runs=%d GOMAXPROCS=%s\n",
		runtime.GOOS, runtime.GOARCH, *mode, *readers, *dur, *runs, os.Getenv("GOMAXPROCS"))
	var tot totals
	dumped := false
	wallStart := time.Now()
	for r := 1; r <= *runs; r++ {
		args := []string{"-child", "-mode", *mode, "-readers", strconv.Itoa(*readers),
			"-dur", dur.String(), "-block", block.String(), "-stall", stallMin.String()}
		cmd := exec.Command(self, args...)
		cmd.Env = os.Environ()
		var dumpOut *os.File
		if *dump && !dumped {
			cmd.Env = append(cmd.Env, "GOTRACEBACK=crash")
			dumpOut, err = os.Create(*dumpFile)
			if err != nil {
				fmt.Println(err)
				os.Exit(1)
			}
			cmd.Stderr = dumpOut
		} else {
			cmd.Stderr = os.Stderr
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		if err := cmd.Start(); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		lines := make(chan string)
		go func() {
			sc := bufio.NewScanner(out)
			for sc.Scan() {
				lines <- sc.Text()
			}
			close(lines)
		}()
		begin := time.Now()
		sentQuit := false
		gotEnd := false
		var lastBeat map[string]string
	loop:
		for {
			select {
			case l, ok := <-lines:
				if !ok {
					break loop
				}
				fmt.Printf("run %d: %s\n", r, l)
				if strings.HasPrefix(l, "beat ") {
					lastBeat = fields(l)
				}
				if strings.HasPrefix(l, "end ") {
					gotEnd = true
					f := fields(l)
					tot.secs += atof(f["secs"])
					tot.gcs += atoi(f["gcs"])
					tot.entries += atoi(f["entries"])
					tot.stalls += atoi(f["stalls"])
					tot.longestMS = max(tot.longestMS, atof(f["longest_ms"]))
				}
			case <-time.After(*watchdog):
				tot.watchdogs++
				fmt.Printf("run %d: watchdog: no output for %s (at %.1fs)\n", r, *watchdog, time.Since(begin).Seconds())
				if *dump && !dumped && !sentQuit {
					fmt.Printf("run %d: sending SIGQUIT, dump to %s\n", r, *dumpFile)
					cmd.Process.Signal(syscall.SIGQUIT)
					sentQuit = true
				}
				if time.Since(begin) > *dur+*maxExtend {
					fmt.Printf("run %d: killing child\n", r)
					cmd.Process.Kill()
				}
			}
		}
		werr := cmd.Wait()
		if dumpOut != nil {
			dumpOut.Close()
		}
		tot.runs++
		if sentQuit {
			dumped = true
			tot.dumped++
			// The run ended in the stall. Count it with the time it ran
			// and the totals of its last beat.
			tot.stalls++
			tot.secs += time.Since(begin).Seconds()
			tot.gcs += atoi(lastBeat["gcs"])
			tot.entries += atoi(lastBeat["entries"])
			fmt.Printf("run %d: ended by the dump after %.1fs (%v)\n", r, time.Since(begin).Seconds(), werr)
		} else if !gotEnd {
			fmt.Printf("run %d: child ended without a summary: %v\n", r, werr)
		}
	}
	perMin, perM := 0.0, 0.0
	if tot.secs > 0 {
		perMin = float64(tot.stalls) / (tot.secs / 60)
	}
	if tot.entries > 0 {
		perM = float64(tot.stalls) / (float64(tot.entries) / 1e6)
	}
	fmt.Printf("summary: runs=%d dumped=%d run_secs=%.1f wall_secs=%.1f gcs=%d entries=%d stalls=%d longest_ms=%.3f watchdogs=%d stalls_per_min=%.4f stalls_per_million_entries=%.4f\n",
		tot.runs, tot.dumped, tot.secs, time.Since(wallStart).Seconds(), tot.gcs, tot.entries, tot.stalls, tot.longestMS, tot.watchdogs, perMin, perM)
}

func fields(l string) map[string]string {
	m := map[string]string{}
	for _, f := range strings.Fields(l) {
		if k, v, ok := strings.Cut(f, "="); ok {
			m[k] = v
		}
	}
	return m
}

func atoi(s string) int64 {
	n, _ := strconv.ParseInt(s, 10, 64)
	return n
}

func atof(s string) float64 {
	f, _ := strconv.ParseFloat(s, 64)
	return f
}
