// Command eintr measures how often system calls made by C code in a Go
// program fail with EINTR on QNX, where no SA_RESTART exists. It also
// measures what blocking the runtime's signals around a C call would
// cost, and checks that the remedies C code can apply itself work.
//
// Goroutines call C functions, one cgo call per operation. The C
// functions make the system calls and count the EINTR results and the
// other errors of each call. For the calls that wait, they also count
// the time spent waiting.
//
// The calls that complete immediately are:
//   - open, fstat, read, lseek, write and close of a file in the working
//     directory
//   - write and read of one byte on a pipe and on an AF_UNIX socket pair
//   - fopen, fgets and fclose
//   - getaddrinfo("localhost")
//   - malloc(1 MB) and free
//   - MsgSend to a channel in the same process, served immediately by a
//     C thread
//
// The calls that wait for -delay (default 10 ms) are:
//   - read on an empty pipe that a C thread writes to after the delay
//   - nanosleep
//   - sem_timedwait
//   - poll and select on an empty pipe
//   - accept4 and recv on loopback TCP sockets that a C thread connects
//     to or sends on after the delay
//   - waitpid of a child that exits after the delay. The child is started
//     with posix_spawn, which is counted too.
//   - pthread_mutex_lock of a mutex that a C thread holds for the delay
//   - pthread_cond_timedwait
//   - MsgSend to a server thread that replies after the delay, on a
//     channel made with no flags
//
// The C helper and server threads block every signal. Every descriptor
// the C side makes is close-on-exec (O_CLOEXEC, SOCK_CLOEXEC, pipe2,
// accept4), so the child processes inherit none of them.
//
// Sources of signals, one run each (-run):
//
//	none      the runtime's own activity only
//	preempt   2 CPU-bound goroutines per P and a goroutine running the
//	          garbage collector every 2 ms (preemption signals, SIGURG)
//	preempt1  the same with GOMAXPROCS 1
//	prof      CPU profiling with runtime/pprof at 100 Hz (SIGPROF)
//	prof1000  CPU profiling at 1000 Hz (runtime.SetCPUProfileRate)
//	child     2 goroutines starting child processes with os/exec one after
//	          another. The waitpid operation runs too. The runtime leaves
//	          SIGCHLD at its default action on qnx unless os/signal asks
//	          for it, so a child that exits runs no handler
//	notify    SIGUSR1 sent to the process -hz times a second by a C thread
//	          that blocks all signals, received with os/signal.Notify
//	all       all of them
//	all1      all of them with GOMAXPROCS 1
//
// A run is written source[:mode][@duration]. The modes are:
//
//	plain     one call, EINTR counted
//	retry     each call is repeated while it fails with EINTR, and the
//	          timeouts are recomputed
//	mask      the C function blocks all signals around the operation with
//	          pthread_sigmask, except SIGSEGV, SIGBUS, SIGFPE, SIGILL,
//	          SIGTRAP and SIGSYS
//
// In every mode, reads that need their data, accept, waitpid and
// pthread_mutex_lock are repeated after EINTR. Every repeated call is
// counted. A read or accept is repeated only once poll says the
// descriptor is readable. If it does not become readable within the
// delay and 2 s, the interrupted call consumed what it waited for, and
// the operation is counted as lost. A C watchdog thread sends SIGRTMIN+4
// to a thread that has waited in a read, recv, accept4, waitpid or
// MsgSend for longer than the delay and 2 s. The runtime's handler
// ignores that signal. Such a call is counted as stuck, not as EINTR.
//
// -who measures which thread takes a signal sent to the process. A C
// handler replaces the runtime's handler for SIGRTMIN+3, which is
// otherwise unused. It counts the signals per thread and per state of
// the thread. A thread is in a C operation (counted per operation), runs
// Go code on a locked thread, or neither. The threads in neither state
// are the runtime's idle threads and sysmon. A C thread sends the signal
// to the process at 500 Hz in each of these scenarios:
//   - no goroutine is in C
//   - goroutines wait in all waiting calls
//   - goroutines wait in the waiting calls other than poll and select
//   - as the third, with a CPU-bound goroutine per P locked to its thread
//   - as the third, with the calls that complete immediately
//   - as the second, with the CPU-bound goroutines
//
// The thread states are read with pidin halfway through each scenario.
//
// -godebug VALUE runs the program again with GODEBUG=VALUE, for example
// asyncpreemptoff=1, which stops the runtime from sending preemption
// signals.
//
// -cost measures the time per iteration of these loops:
//   - a C loop of pthread_sigmask pairs that block and restore the mask
//   - a C loop of SignalProcmask_r pairs
//   - C loops of ClockTime_r and of fstat
//   - cgo calls of an empty C function
//   - cgo calls of C functions that call ClockTime_r or fstat, each also
//     with the mask pair around the call
//
// Each figure is the time of -costn iterations divided by -costn. The
// program prints the minimum, median and maximum of -cost repetitions.
//
// The program prints one line per call and run, then summary tables.
// EINTR counts are measurements, and so are unexpected errors. An
// unexpected error is one of these:
//   - a call that fails with an error other than EINTR or its expected
//     timeout
//   - a child that exits with a status other than 0
//   - an os/exec child that cannot be run
//   - a CPU profile that cannot be read
//
// Unexpected errors are counted per call and error name. They are shown
// in the run's lines and in a summary table, and totalled in the last
// lines.
//
// The mutex of pthread_mutex_lock and pthread_cond_timedwait is
// error-checking. After an unexpected error, an unlock releases the mutex
// if the thread holds it. If the unlock fails too, the mutex and its
// condition variable are replaced by new ones. The old mutex may stay
// locked by a thread that no longer uses it. The run's line counts both
// outcomes.
//
// The program exits with status 0 when it ran to completion and no call
// was stuck or lost. It exits with status 1 in these cases:
//   - a call was stuck or an operation was lost (see above)
//   - an operation was still in its C call -hang (default 60 s) after the
//     end of its run. This is a hung call, and the program names the
//     operations.
//   - the program could not set up an operation
//
// The program prints the number of sockets open in the network stack
// (sysctl kern.ipc.numopensockets) at the start, before and after each
// run, and at the end.
//
// -tcp=false leaves out the accept4 and recv operations. The runs that
// start child processes (child, all, all1) leave them out unless
// -tcp-children is given, so that those runs make no loopback connections
// while children start.
//
// Usage: eintr [-d 60s] [-run list] [-delay 10ms] [-hz 400] [-who 20s]
// [-cost 15] [-costn 100000] [-godebug VALUE] [-tcp=false] [-tcp-children]
// [-hang 60s]
package main

/*
#cgo LDFLAGS: -lsocket
#include <netdb.h>
#include <signal.h>
#include <stdlib.h>
#include "eintr.h"
*/
import "C"

import (
	"bytes"
	"compress/gzip"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

var (
	durFlag   = flag.Duration("d", 60*time.Second, "duration of each run")
	runFlag   = flag.String("run", "none,preempt,preempt1,prof,prof1000,child,notify,all,all1,all:retry,all:mask", "runs: source[:mode][@duration], comma-separated")
	delayFlag = flag.Duration("delay", 10*time.Millisecond, "how long the waiting calls wait")
	hzFlag    = flag.Int("hz", 400, "SIGUSR1 per second (notify)")
	whoFlag   = flag.Duration("who", 20*time.Second, "duration of each -who scenario (0: skip)")
	costFlag  = flag.Int("cost", 15, "repetitions of each cost loop (0: skip)")
	costN     = flag.Int("costn", 100000, "iterations of each cost loop")
	godebug   = flag.String("godebug", "", "run again with GODEBUG set to this value (e.g. asyncpreemptoff=1)")
	tcpFlag   = flag.Bool("tcp", true, "run the accept4 and recv operations (loopback TCP)")
	tcpChild  = flag.Bool("tcp-children", false, "run the TCP operations also in runs that start child processes")
	hangFlag  = flag.Duration("hang", 60*time.Second, "an operation still in its C call this long after a run ended is a hung call: the program stops with status 1")
)

// failed is set when a call was stuck or an operation was lost. unexpected
// lists the errors that are counted and reported but are not failures.
var (
	failed     bool
	unexpected []string
)

// sockets returns the open socket count for printing.
func sockets() string {
	n := int(C.open_sockets())
	if n < 0 {
		return "unknown"
	}
	return strconv.Itoa(n)
}

func main() {
	flag.Parse()
	if *godebug != "" && os.Getenv("GODEBUG") != *godebug {
		// The runtime reads GODEBUG when it starts.
		p, err := os.Executable()
		if err != nil {
			fmt.Println("FAIL: os.Executable:", err)
			os.Exit(1)
		}
		cmd := exec.Command(p, os.Args[1:]...)
		cmd.Env = append(os.Environ(), "GODEBUG="+*godebug)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				os.Exit(ee.ExitCode())
			}
			fmt.Println("FAIL:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	C.eintr_init()
	self, err := os.Executable()
	if err == nil {
		self, err = filepath.Abs(self)
	}
	if err != nil {
		fmt.Println("FAIL: os.Executable:", err)
		os.Exit(1)
	}
	dir, _ := os.Getwd()
	procs := runtime.GOMAXPROCS(0)
	uname, _ := exec.Command("uname", "-a").Output()
	fmt.Printf("# eintr: %s %s/%s, GOMAXPROCS %d, NumCPU %d, pid %d\n", runtime.Version(), runtime.GOOS, runtime.GOARCH, procs, runtime.NumCPU(), os.Getpid())
	fmt.Printf("# target: %s", uname)
	fmt.Printf("# flags: -d %v -run %s -delay %v -hz %d -who %v -cost %d -costn %d -tcp=%v -tcp-children=%v -hang %v; GODEBUG=%q\n", *durFlag, *runFlag, *delayFlag, *hzFlag, *whoFlag, *costFlag, *costN, *tcpFlag, *tcpChild, *hangFlag, os.Getenv("GODEBUG"))
	fmt.Printf("# open sockets in the network stack (kern.ipc.numopensockets) at the start: %s\n", sockets())

	if *costFlag > 0 {
		cost(dir)
	}
	if *whoFlag > 0 {
		who(dir, self)
	}
	var results []*result
	for _, spec := range strings.Split(*runFlag, ",") {
		if spec == "" {
			continue
		}
		r, err := parseRun(spec)
		if err != nil {
			fmt.Println("FAIL:", err)
			os.Exit(2)
		}
		run(r, dir, self)
		results = append(results, r)
		runtime.GOMAXPROCS(procs)
	}
	if len(results) > 0 {
		summary(results)
	}
	fmt.Printf("\n# open sockets in the network stack (kern.ipc.numopensockets) at the end: %s\n", sockets())
	if len(unexpected) == 0 {
		fmt.Println("# unexpected errors: 0")
	} else {
		fmt.Printf("# unexpected errors (counted, not failures): %s\n", strings.Join(unexpected, "; "))
	}
	if failed {
		fmt.Println("# result: FAIL (a call was stuck or an operation lost)")
		os.Exit(1)
	}
	fmt.Println("# result: ran to completion")
}

// ---- Runs ------------------------------------------------------------------

type result struct {
	name    string
	mode    int
	dur     time.Duration
	preempt bool
	procs1  bool
	profHz  int
	child   bool
	notify  bool

	elapsed  time.Duration
	cnt      [C.NCALLS]C.struct_cnt
	ran      [C.NCALLS]bool
	ops      [C.NOPS]int64
	children int64
	sent     int64
	received int64
	gcs      uint32
	cpu      time.Duration
	samples  int64
	tcp      bool

	execFail atomic.Int64 // os/exec children that could not be run
	execErr  atomic.Value // the first such error (string)
	profErr  string       // the CPU profile could not be started or read
	sock0    string       // open sockets before the run
	sock1    string       // and after it
}

var modes = map[string]int{"plain": C.MODE_PLAIN, "retry": C.MODE_RETRY, "mask": C.MODE_MASK}

func modeName(m int) string {
	for k, v := range modes {
		if v == m {
			return k
		}
	}
	return "?"
}

func parseRun(spec string) (*result, error) {
	r := &result{name: spec, dur: *durFlag}
	if i := strings.Index(spec, "@"); i >= 0 {
		d, err := time.ParseDuration(spec[i+1:])
		if err != nil {
			return nil, fmt.Errorf("run %q: %v", spec, err)
		}
		r.dur = d
		spec = spec[:i]
		r.name = spec
	}
	src, mode, _ := strings.Cut(spec, ":")
	if mode == "" {
		mode = "plain"
	}
	m, ok := modes[mode]
	if !ok {
		return nil, fmt.Errorf("run %q: unknown mode %q", spec, mode)
	}
	r.mode = m
	switch src {
	case "none":
	case "preempt":
		r.preempt = true
	case "preempt1":
		r.preempt, r.procs1 = true, true
	case "prof":
		r.profHz = 100
	case "prof1000":
		r.profHz = 1000
	case "child":
		r.child = true
	case "notify":
		r.notify = true
	case "all", "all1":
		r.preempt, r.profHz, r.child, r.notify = true, 100, true, true
		r.procs1 = src == "all1"
	default:
		return nil, fmt.Errorf("run %q: unknown source %q", spec, src)
	}
	return r, nil
}

// worker is one operation run in a loop by one goroutine.
type worker struct {
	op int
	w  *C.struct_wk
}

func newWorkers(opsList []int, dir, self string) []*worker {
	cdir, cself := C.CString(dir), C.CString(self)
	defer C.free(unsafe.Pointer(cdir))
	defer C.free(unsafe.Pointer(cself))
	var ws []*worker
	for _, op := range opsList {
		var errbuf [256]C.char
		w := C.wk_new(C.int(op), cdir, cself, C.int64_t(delayFlag.Nanoseconds()), &errbuf[0], C.int(len(errbuf)))
		if w == nil {
			fmt.Printf("FAIL: setting up %s: %s\n", C.GoString(C.op_name(C.int(op))), C.GoString(&errbuf[0]))
			os.Exit(1)
		}
		ws = append(ws, &worker{op: op, w: w})
	}
	return ws
}

// runWorkers runs the operation of each worker in a loop on a separate
// goroutine until stop is closed. It returns a function that waits for
// the goroutines and returns the number of operations of each. If an
// operation has not returned from its C call -hang after stop was closed,
// that function prints which ones and ends the program with status 1.
// This is a hung call.
func runWorkers(ws []*worker, mode int, stop chan struct{}) func() []int64 {
	var wg sync.WaitGroup
	counts := make([]int64, len(ws))
	inC := make([]atomic.Bool, len(ws))
	for i, w := range ws {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				inC[i].Store(true)
				C.wk_run(w.w, C.int(mode))
				inC[i].Store(false)
				counts[i]++
			}
		}()
	}
	return func() []int64 {
		done := make(chan struct{})
		go func() {
			wg.Wait()
			close(done)
		}()
		select {
		case <-done:
			return counts
		case <-time.After(*hangFlag):
		}
		var hung []string
		for i, w := range ws {
			if inC[i].Load() {
				hung = append(hung, C.GoString(C.op_name(C.int(w.op))))
			}
		}
		fmt.Printf("\nFAIL: HUNG: operations still in their C call %v after the run ended: %s\n", *hangFlag, strings.Join(hung, ", "))
		fmt.Printf("# open sockets in the network stack (kern.ipc.numopensockets): %s\n", sockets())
		fmt.Println("# result: FAIL (a call hung)")
		os.Exit(1)
		return nil
	}
}

func shortOps() []int {
	var l []int
	for op := 0; op < C.OP_PIPEWAIT; op++ {
		l = append(l, op)
	}
	return l
}

func waitOps(withWaitpid, tcp bool) []int {
	var l []int
	for op := C.OP_PIPEWAIT; op < C.NOPS; op++ {
		if op == C.OP_WAITPID && !withWaitpid {
			continue
		}
		if !tcp && (op == C.OP_ACCEPT || op == C.OP_RECV) {
			continue
		}
		l = append(l, op)
	}
	return l
}

var sink atomic.Uint64

//go:noinline
func spin(x uint64) uint64 {
	for i := 0; i < 1000; i++ {
		x = x*6364136223846793005 + 1442695040888963407
	}
	return x
}

func run(r *result, dir, self string) {
	if r.procs1 {
		runtime.GOMAXPROCS(1)
	}
	procs := runtime.GOMAXPROCS(0)
	// The runs that start child processes make no loopback connections
	// unless -tcp-children is given.
	r.tcp = *tcpFlag && (!r.child || *tcpChild)
	r.sock0 = sockets()
	ops := append(shortOps(), waitOps(r.child, r.tcp)...)
	ws := newWorkers(ops, dir, self)
	stop := make(chan struct{})
	var bg sync.WaitGroup

	if r.preempt {
		for i := 0; i < 2*procs; i++ {
			bg.Add(1)
			go func() {
				defer bg.Done()
				x := uint64(i)
				for {
					select {
					case <-stop:
						sink.Add(x)
						return
					default:
					}
					for j := 0; j < 1000; j++ {
						x = spin(x)
					}
				}
			}()
		}
		bg.Add(1)
		go func() {
			defer bg.Done()
			for {
				select {
				case <-stop:
					return
				case <-time.After(2 * time.Millisecond):
					runtime.GC()
				}
			}
		}()
	}
	var prof bytes.Buffer
	if r.profHz > 0 {
		if r.profHz != 100 {
			// runtime/pprof then prints that the rate cannot be set,
			// but the profile runs at this rate.
			fmt.Printf("# %s: runtime.SetCPUProfileRate(%d) before pprof.StartCPUProfile (the runtime prints a warning on standard error)\n", r.name, r.profHz)
			runtime.SetCPUProfileRate(r.profHz)
		}
		if err := pprof.StartCPUProfile(&prof); err != nil {
			r.profErr = "StartCPUProfile: " + err.Error()
		}
	}
	var children atomic.Int64
	if r.child {
		for i := 0; i < 2; i++ {
			bg.Add(1)
			go func() {
				defer bg.Done()
				for {
					select {
					case <-stop:
						return
					default:
					}
					cmd := exec.Command(self)
					cmd.Env = []string{"QNX8GO_EINTR_CHILD=exit"}
					if err := cmd.Run(); err != nil {
						if r.execFail.Add(1) == 1 {
							r.execErr.Store(err.Error())
						}
						time.Sleep(100 * time.Millisecond)
						continue
					}
					children.Add(1)
				}
			}()
		}
	}
	var received atomic.Int64
	sigc := make(chan os.Signal, 1024)
	if r.notify {
		signal.Notify(sigc, syscall.SIGUSR1)
		bg.Add(1)
		go func() {
			defer bg.Done()
			for {
				select {
				case <-sigc:
					received.Add(1)
				case <-stop:
					return
				}
			}
		}()
		if C.sender_start(C.SIGUSR1, C.int(*hzFlag)) != 0 {
			fmt.Println("FAIL: sender_start")
			os.Exit(1)
		}
	}

	var ms0, ms1 runtime.MemStats
	runtime.ReadMemStats(&ms0)
	cpu0 := int64(C.proc_cpu_ns())
	t0 := time.Now()
	wait := runWorkers(ws, r.mode, stop)
	time.Sleep(r.dur)
	if r.notify {
		r.sent = int64(C.sender_stop())
		time.Sleep(100 * time.Millisecond) // let the last signals arrive
	}
	close(stop)
	counts := wait()
	r.elapsed = time.Since(t0)
	r.cpu = time.Duration(int64(C.proc_cpu_ns()) - cpu0)
	if r.profHz > 0 && r.profErr == "" {
		pprof.StopCPUProfile()
		n, err := countSamples(prof.Bytes())
		if err != nil {
			r.profErr = "reading the CPU profile: " + err.Error()
		}
		r.samples = n
	}
	bg.Wait()
	if r.notify {
		signal.Stop(sigc)
		r.received = received.Load()
	}
	runtime.ReadMemStats(&ms1)
	r.gcs = ms1.NumGC - ms0.NumGC
	r.children = children.Load()

	for i, w := range ws {
		r.ops[w.op] = counts[i]
		first := int(C.op_first_call(C.int(w.op)))
		calls := []int{}
		for c := first; c < first+int(C.op_ncalls(C.int(w.op))); c++ {
			calls = append(calls, c)
		}
		if w.op == C.OP_WAITPID {
			calls = []int{C.C_SPAWN, C.C_WAITPID}
		}
		for _, c := range calls {
			C.wk_get(w.w, C.int(c), &r.cnt[c])
			r.ran[c] = true
		}
		C.wk_free(w.w)
	}
	time.Sleep(time.Second) // let the network stack finish closing
	r.sock1 = sockets()
	report(r, procs)
}

// errName names an unexpected error as counted by the C side. An errno
// gets its name, a getaddrinfo error its EAI code and a child its wait
// status.
func errName(e int) string {
	switch {
	case e >= 2000:
		return fmt.Sprintf("child-status-%#x", e-2000)
	case e >= 1000:
		return fmt.Sprintf("EAI-%d(%s)", e-1000, C.GoString(C.gai_strerror(C.int(e-1000))))
	}
	if n := C.errno_name(C.int(e)); n != nil {
		return C.GoString(n)
	}
	return fmt.Sprintf("errno-%d(%v)", e, syscall.Errno(e))
}

// errList lists a call's unexpected errors as "NAME COUNT, ...".
func errList(k *C.struct_cnt) string {
	var l []string
	var n int64
	for i := 0; i < C.NERRS; i++ {
		if k.errn[i] > 0 {
			l = append(l, fmt.Sprintf("%s %d", errName(int(k.errs[i])), k.errn[i]))
			n += int64(k.errn[i])
		}
	}
	if int64(k.other) > n {
		l = append(l, fmt.Sprintf("others %d", int64(k.other)-n))
	}
	return strings.Join(l, ", ")
}

func report(r *result, procs int) {
	fmt.Printf("\n== run %s: mode %s, GOMAXPROCS %d, %.1f s\n", r.name, modeName(r.mode), procs, r.elapsed.Seconds())
	var src []string
	if r.preempt {
		src = append(src, fmt.Sprintf("preemption load: %d CPU-bound goroutines, %d GC cycles", 2*procs, r.gcs))
	} else {
		src = append(src, fmt.Sprintf("%d GC cycles", r.gcs))
	}
	if r.profHz > 0 {
		src = append(src, fmt.Sprintf("CPU profile at %d Hz: %d samples recorded (process CPU time %.1f s, at %d Hz that is %.0f expiries of the per-thread timers)",
			r.profHz, r.samples, r.cpu.Seconds(), r.profHz, r.cpu.Seconds()*float64(r.profHz)))
	} else {
		src = append(src, fmt.Sprintf("process CPU time %.1f s", r.cpu.Seconds()))
	}
	if r.child {
		sp := &r.cnt[C.C_SPAWN]
		src = append(src, fmt.Sprintf("%d os/exec children and %d posix_spawn children of the waitpid operation (SIGCHLD at its default action)", r.children, int64(sp.calls-sp.eintr-sp.other)))
	}
	if r.notify {
		src = append(src, fmt.Sprintf("SIGUSR1 sent %d (%.0f/s), received through os/signal %d", r.sent, float64(r.sent)/r.dur.Seconds(), r.received))
	}
	fmt.Printf("signals: %s\n", strings.Join(src, "; "))
	fmt.Printf("open sockets in the network stack (kern.ipc.numopensockets): before the run %s, after it %s\n", r.sock0, r.sock1)
	if !r.tcp {
		why := "-tcp=false"
		if *tcpFlag {
			why = "the run starts child processes; -tcp-children runs them"
		}
		fmt.Printf("accept4 and recv (loopback TCP) left out: %s\n", why)
	}
	if n := r.execFail.Load(); n > 0 {
		msg := fmt.Sprintf("os/exec children that could not be run %d, first error: %v", n, r.execErr.Load())
		fmt.Printf("unexpected: %s\n", msg)
		unexpected = append(unexpected, fmt.Sprintf("run %s: %s", r.name, msg))
	}
	if r.profErr != "" {
		fmt.Printf("unexpected: %s\n", r.profErr)
		unexpected = append(unexpected, fmt.Sprintf("run %s: %s", r.name, r.profErr))
	}
	for c := 0; c < C.NCALLS; c++ {
		if !r.ran[c] {
			continue
		}
		k := &r.cnt[c]
		line := fmt.Sprintf("  %-24s calls %9d  EINTR %7d", C.GoString(C.call_name(C.int(c))), k.calls, k.eintr)
		if c < C.NSHORT {
			line += fmt.Sprintf("  (%9.1f per million calls)", perMillion(k))
		} else {
			line += fmt.Sprintf("  (%6.2f%% of calls, %6.2f per second waiting; %.1f s waiting)", 100*perCall(k), perSecond(k), float64(k.ns)/1e9)
			if k.early > 0 {
				line += fmt.Sprintf("  ended early without EINTR %d", k.early)
			}
		}
		if r.mode != C.MODE_PLAIN || k.returned != k.eintr {
			line += fmt.Sprintf("  EINTR returned by the C function %d", k.returned)
		}
		if k.stuck > 0 {
			line += fmt.Sprintf("  FAIL: STUCK (still waiting after the delay and 2 s, freed by the watchdog) %d", k.stuck)
			failed = true
		}
		if k.lost > 0 {
			line += fmt.Sprintf("  FAIL: LOST after an EINTR (never readable again within 2 s) %d", k.lost)
			failed = true
		}
		if k.closebadf > 0 {
			line += fmt.Sprintf("  EBADF on the close after an EINTR %d", k.closebadf)
		}
		if k.other > 0 {
			name := C.GoString(C.call_name(C.int(c)))
			line += fmt.Sprintf("  unexpected errors %d (%s)", k.other, errList(k))
			if c == C.C_MUTEX || c == C.C_CONDWAIT {
				line += fmt.Sprintf("; after %d of them the thread held the mutex (released), after %d it did not (mutex replaced)", k.held, k.abandoned)
			}
			unexpected = append(unexpected, fmt.Sprintf("run %s: %s %s", r.name, name, errList(k)))
		}
		fmt.Println(line)
	}
}

func perMillion(k *C.struct_cnt) float64 {
	if k.calls == 0 {
		return 0
	}
	return float64(k.eintr) * 1e6 / float64(k.calls)
}

func perCall(k *C.struct_cnt) float64 {
	if k.calls == 0 {
		return 0
	}
	return float64(k.eintr) / float64(k.calls)
}

func perSecond(k *C.struct_cnt) float64 {
	if k.ns == 0 {
		return 0
	}
	return float64(k.eintr) / (float64(k.ns) / 1e9)
}

func summary(rs []*result) {
	tables := []struct {
		title string
		calls func(c int) bool
		cell  func(k *C.struct_cnt) string
	}{
		{"EINTR per million calls (calls that complete at once)", func(c int) bool { return c < C.NSHORT },
			func(k *C.struct_cnt) string { return fmt.Sprintf("%.1f", perMillion(k)) }},
		{"EINTR in percent of calls (waiting calls, -delay " + delayFlag.String() + ")", func(c int) bool { return c >= C.NSHORT },
			func(k *C.struct_cnt) string { return fmt.Sprintf("%.2f", 100*perCall(k)) }},
		{"EINTR per second spent waiting (waiting calls)", func(c int) bool { return c >= C.NSHORT },
			func(k *C.struct_cnt) string { return fmt.Sprintf("%.2f", perSecond(k)) }},
		{"raw counts: EINTR/calls", func(c int) bool { return true },
			func(k *C.struct_cnt) string { return fmt.Sprintf("%d/%d", k.eintr, k.calls) }},
		{"EINTR returned by the C function (the final result of the call; repeated calls for data, connections, children and locks excluded)", func(c int) bool { return true },
			func(k *C.struct_cnt) string { return fmt.Sprintf("%d", k.returned) }},
		{"waiting calls that ended before the delay without EINTR", func(c int) bool { return c >= C.NSHORT },
			func(k *C.struct_cnt) string { return fmt.Sprintf("%d", k.early) }},
		{"stuck/lost: calls still waiting after the delay and 2 s (freed by the watchdog's signal) / operations whose byte or connection never became readable again after an EINTR", func(c int) bool {
			return c == C.C_PIPE_R || c == C.C_SP_R || c >= C.NSHORT
		}, func(k *C.struct_cnt) string { return fmt.Sprintf("%d/%d", k.stuck, k.lost) }},
		{"unexpected errors (counted, not failures): number, and the name of the first", func(c int) bool { return true },
			func(k *C.struct_cnt) string {
				if k.other == 0 {
					return "0"
				}
				return fmt.Sprintf("%d:%s", k.other, errName(int(k.firsterr)))
			}},
	}
	for _, t := range tables {
		fmt.Printf("\n== summary: %s\n", t.title)
		hdr := fmt.Sprintf("%-24s", "call")
		for _, r := range rs {
			hdr += fmt.Sprintf(" %14s", r.name)
		}
		fmt.Println(hdr)
		for c := 0; c < C.NCALLS; c++ {
			if !t.calls(c) {
				continue
			}
			line := fmt.Sprintf("%-24s", C.GoString(C.call_name(C.int(c))))
			any := false
			for _, r := range rs {
				if !r.ran[c] {
					line += fmt.Sprintf(" %14s", "-")
					continue
				}
				any = true
				line += fmt.Sprintf(" %14s", t.cell(&r.cnt[c]))
			}
			if any {
				fmt.Println(line)
			}
		}
	}
	fmt.Printf("\n== summary: open sockets in the network stack (kern.ipc.numopensockets) before/after each run\n")
	line := fmt.Sprintf("%-24s", "open sockets")
	hdr := fmt.Sprintf("%-24s", "run")
	for _, r := range rs {
		hdr += fmt.Sprintf(" %14s", r.name)
		line += fmt.Sprintf(" %14s", r.sock0+"/"+r.sock1)
	}
	fmt.Println(hdr)
	fmt.Println(line)
}

// countSamples returns the sum of the first value (the sample count) of
// all samples of a gzipped profile.proto.
func countSamples(b []byte) (int64, error) {
	if len(b) == 0 {
		return 0, errors.New("empty profile")
	}
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return 0, err
	}
	raw, err := io.ReadAll(zr)
	if err != nil {
		return 0, err
	}
	var total int64
	err = fields(raw, func(num, wire int, v uint64, data []byte) error {
		if num != 2 || wire != 2 { // Profile.sample
			return nil
		}
		first := true
		return fields(data, func(num, wire int, v uint64, d []byte) error {
			if num != 2 || !first { // Sample.value
				return nil
			}
			first = false
			if wire == 0 {
				total += int64(v)
				return nil
			}
			x, n := uvarint(d)
			if n <= 0 {
				return errors.New("bad packed value")
			}
			total += int64(x)
			return nil
		})
	})
	return total, err
}

func uvarint(b []byte) (uint64, int) {
	var x uint64
	for i := 0; i < len(b) && i < 10; i++ {
		x |= uint64(b[i]&0x7f) << (7 * i)
		if b[i] < 0x80 {
			return x, i + 1
		}
	}
	return 0, 0
}

func fields(b []byte, f func(num, wire int, v uint64, data []byte) error) error {
	for len(b) > 0 {
		key, n := uvarint(b)
		if n <= 0 {
			return errors.New("bad key")
		}
		b = b[n:]
		num, wire := int(key>>3), int(key&7)
		switch wire {
		case 0:
			v, n := uvarint(b)
			if n <= 0 {
				return errors.New("bad varint")
			}
			b = b[n:]
			if err := f(num, wire, v, nil); err != nil {
				return err
			}
		case 1:
			b = b[8:]
		case 5:
			b = b[4:]
		case 2:
			l, n := uvarint(b)
			if n <= 0 || uint64(len(b)-n) < l {
				return errors.New("bad length")
			}
			if err := f(num, wire, 0, b[n:n+int(l)]); err != nil {
				return err
			}
			b = b[n+int(l):]
		default:
			return fmt.Errorf("wire type %d", wire)
		}
	}
	return nil
}

// ---- Which thread takes a process signal ----------------------------------

func who(dir, self string) {
	const probeSig = C.SIGRTMIN + 3
	const hz = 500
	procs := runtime.GOMAXPROCS(0)
	scenarios := []struct {
		name   string
		wait   bool // the waiting calls
		nopoll bool // without poll and select
		busy   bool
		short  bool
	}{
		{"no goroutine in C: the runtime's threads only (main goroutine in time.Sleep)", false, false, false, false},
		{"goroutines waiting in C calls", true, false, false, false},
		{"goroutines waiting in C calls other than poll and select", true, true, false, false},
		{"goroutines waiting in C calls other than poll and select, and a CPU-bound goroutine per P on a locked thread", true, true, true, false},
		{"goroutines waiting in C calls other than poll and select, and the calls that complete at once", true, true, false, true},
		{"goroutines waiting in C calls, and a CPU-bound goroutine per P on a locked thread", true, false, true, false},
	}
	fmt.Printf("\n== which thread takes a signal sent to the process (SIGRTMIN+3 = %d, %d per second, from a C thread that blocks all signals; %v each)\n", probeSig, hz, *whoFlag)
	for _, s := range scenarios {
		var ops []int
		if s.wait {
			for _, op := range waitOps(false, *tcpFlag) {
				if s.nopoll && (op == C.OP_POLL || op == C.OP_SELECT) {
					continue
				}
				ops = append(ops, op)
			}
		}
		if s.short {
			ops = append(shortOps(), ops...)
		}
		ws := newWorkers(ops, dir, self)
		if C.probe_install(probeSig) != 0 {
			fmt.Println("FAIL: probe_install")
			os.Exit(1)
		}
		stop := make(chan struct{})
		var bg sync.WaitGroup
		var busyTids sync.Map
		if s.busy {
			for i := 0; i < procs; i++ {
				bg.Add(1)
				go func() {
					defer bg.Done()
					runtime.LockOSThread()
					C.tag_set(C.TAG_BUSY)
					busyTids.Store(int(C.my_tid()), true)
					x := uint64(i)
					for {
						select {
						case <-stop:
							C.tag_set(C.TAG_NONE)
							runtime.UnlockOSThread()
							sink.Add(x)
							return
						default:
						}
						for j := 0; j < 1000; j++ {
							x = spin(x)
						}
					}
				}()
			}
		}
		wait := runWorkers(ws, C.MODE_PLAIN, stop)
		time.Sleep(200 * time.Millisecond)
		if C.sender_start(probeSig, hz) != 0 {
			fmt.Println("FAIL: sender_start")
			os.Exit(1)
		}
		time.Sleep(*whoFlag / 2)
		states, _ := exec.Command("pidin", "-p", strconv.Itoa(os.Getpid()), "-F", "%b %J %B").Output()
		time.Sleep(*whoFlag / 2)
		sent := int64(C.sender_stop())
		time.Sleep(100 * time.Millisecond)
		var bytag [C.NTAGS]C.int64_t
		var bytid [C.NTIDS]C.int64_t
		C.probe_get(&bytag[0], &bytid[0])
		close(stop)
		wait()
		bg.Wait()
		C.probe_restore(probeSig)

		fmt.Printf("\n-- %s (GOMAXPROCS %d)\n", s.name, procs)
		var total int64
		for _, v := range bytag {
			total += int64(v)
		}
		fmt.Printf("sent %d, taken by the probe %d\n", sent, total)
		pct := func(v int64) string { return fmt.Sprintf("%d (%.1f%%)", v, 100*float64(v)/float64(max(total, 1))) }
		fmt.Printf("taken by threads in a C operation: ")
		var inC int64
		var parts []string
		for op := 0; op < C.NOPS; op++ {
			v := int64(bytag[C.TAG_OP0+op])
			inC += v
			if v > 0 {
				parts = append(parts, fmt.Sprintf("%s %d", C.GoString(C.op_name(C.int(op))), v))
			}
		}
		fmt.Printf("%s [%s]\n", pct(inC), strings.Join(parts, ", "))
		fmt.Printf("taken by the locked threads running Go code: %s\n", pct(int64(bytag[C.TAG_BUSY])))
		fmt.Printf("taken by other threads (the runtime's: idle Ms, sysmon, Ms between operations): %s\n", pct(int64(bytag[C.TAG_NONE])))
		var tids []int
		for t, v := range bytid {
			if v > 0 {
				tids = append(tids, t)
			}
		}
		sort.Ints(tids)
		var tl []string
		for _, t := range tids {
			mark := ""
			if _, ok := busyTids.Load(t); ok {
				mark = " (busy)"
			}
			tl = append(tl, fmt.Sprintf("%d:%d%s", t, bytid[t], mark))
		}
		fmt.Printf("per thread id (tid:signals): %s\n", strings.Join(tl, " "))
		fmt.Printf("thread states halfway (pidin -p PID -F \"%%b %%J %%B\"):\n")
		for _, l := range strings.Split(strings.TrimRight(string(states), "\n"), "\n") {
			fmt.Printf("  | %s\n", l)
		}
		var eintr []string
		for _, w := range ws {
			first := int(C.op_first_call(C.int(w.op)))
			for c := first; c < first+int(C.op_ncalls(C.int(w.op))); c++ {
				var k C.struct_cnt
				C.wk_get(w.w, C.int(c), &k)
				if k.other > 0 {
					name := C.GoString(C.call_name(C.int(c)))
					fmt.Printf("unexpected: %s: errors %d (%s)\n", name, k.other, errList(&k))
					unexpected = append(unexpected, fmt.Sprintf("who: %s %s", name, errList(&k)))
				}
				if c >= C.NSHORT {
					eintr = append(eintr, fmt.Sprintf("%s %d/%d", C.GoString(C.call_name(C.int(c))), k.eintr, k.calls))
				}
			}
			C.wk_free(w.w)
		}
		fmt.Printf("waiting calls, EINTR/calls over the whole scenario: %s\n", strings.Join(eintr, ", "))
	}
}

// ---- Costs -----------------------------------------------------------------

func cost(dir string) {
	n := *costN
	reps := *costFlag
	path := filepath.Join(dir, "eintr.cost")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		fmt.Println("FAIL:", err)
		os.Exit(1)
	}
	defer os.Remove(path)
	cpath := C.CString(path)
	fd := C.open_rdonly(cpath)
	C.free(unsafe.Pointer(cpath))
	if fd < 0 {
		fmt.Println("FAIL: open", path)
		os.Exit(1)
	}
	defer C.close_fd(fd)

	type bench struct {
		name string
		f    func() int64 // ns for n iterations
	}
	goLoop := func(f func()) func() int64 {
		return func() int64 {
			t0 := C.now_ns()
			for i := 0; i < n; i++ {
				f()
			}
			return int64(C.now_ns() - t0)
		}
	}
	benches := []bench{
		{"C loop: pthread_sigmask(SIG_BLOCK) + pthread_sigmask(SIG_SETMASK), per pair", func() int64 { return int64(C.bench_sigmask(C.int(n))) }},
		{"C loop: SignalProcmask_r(SIG_BLOCK) + SignalProcmask_r(SIG_SETMASK), per pair", func() int64 { return int64(C.bench_procmask(C.int(n))) }},
		{"C loop: ClockTime_r(CLOCK_MONOTONIC), per call", func() int64 { return int64(C.bench_clocktime(C.int(n))) }},
		{"C loop: fstat (file on /data), per call", func() int64 { return int64(C.bench_fstat(fd, C.int(n))) }},
		{"cgo call of an empty C function", goLoop(func() { C.c_empty() })},
		{"cgo call: ClockTime_r", goLoop(func() { C.c_clocktime() })},
		{"cgo call: mask pair + ClockTime_r", goLoop(func() { C.c_clocktime_masked() })},
		{"cgo call: fstat", goLoop(func() { C.c_fstat(fd) })},
		{"cgo call: mask pair + fstat", goLoop(func() { C.c_fstat_masked(fd) })},
	}
	fmt.Printf("\n== costs: ns per iteration, %d iterations, %d repetitions, interleaved; min / median / max\n", n, reps)
	res := make([][]float64, len(benches))
	for rep := 0; rep < reps; rep++ {
		for i, b := range benches {
			res[i] = append(res[i], float64(b.f())/float64(n))
		}
	}
	for i, b := range benches {
		v := slices.Clone(res[i])
		slices.Sort(v)
		fmt.Printf("  %-80s %8.1f / %8.1f / %8.1f\n", b.name, v[0], v[len(v)/2], v[len(v)-1])
	}
}
