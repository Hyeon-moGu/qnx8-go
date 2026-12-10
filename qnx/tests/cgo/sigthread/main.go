// Command sigthread checks signals and threads created by C in a cgo
// program on QNX. It runs itself as child processes.
//
// The first child has C handlers for SIGUSR2 and SIGSEGV, installed by a
// constructor before the Go runtime starts. SIGWINCH is blocked in its
// initial signal mask, so every thread the runtime starts blocks it. This
// child checks:
//   - a signal handled by Go (os/signal.Notify) sent to a C thread that
//     never called Go, with and without an alternate signal stack set up
//     by the thread
//   - the same signal sent to a C thread inside a Go callback and to one
//     that returned from Go
//   - the same signal sent to the process while only C threads and the
//     thread of os/signal leave it unblocked
//   - SIGUSR2, which Go does not deliver anywhere. On a C thread it is
//     forwarded to the constructor's handler. On a Go thread it is ignored,
//     as Go does everywhere.
//   - SIGSEGV in C code on a Go thread, on a C thread, in C called from a
//     Go callback and on a C thread back from Go. Each is forwarded to the
//     constructor's handler.
//   - nil dereferences in Go, which are still Go panics
//   - a SIGSEGV handler installed later with SA_ONSTACK, which handles
//     faults in C and passes those in Go to Go's handler
//   - the alternate signal stack of a C thread that has one and of one
//     that has none, before, during and after a callback
//   - an extra M passed on from a thread whose alternate stack is gone
//
// The other children run without the handlers. They check a SIGSEGV in C
// code on a Go thread and in C called from a Go callback, which give Go's
// fatal report and exit status 2. They also check a SIGSEGV on a C thread
// that never called Go. The runtime re-raises that signal with its
// default action, so the process dies of SIGSEGV.
//
// It prints one line per check and exits with status 1 if any failed.
package main

/*
#include "sig.h"
*/
import "C"

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

var failed bool

func check(what string, ok bool, format string, args ...any) {
	status := "ok"
	if !ok {
		status = "FAIL"
		failed = true
	}
	fmt.Printf("%s: %s: %s\n", status, what, fmt.Sprintf(format, args...))
}

func main() {
	mode := ""
	if len(os.Args) > 1 {
		mode = os.Args[1]
	}
	switch mode {
	case "":
		driver()
	case "sigs":
		sigs()
	case "segv-go":
		C.no_core()
		C.segv_here()
	case "segv-callback":
		C.no_core()
		t := newThread(false)
		C.cthr_do(t, C.OP_GO, cbSegv)
	case "segv-cthread":
		C.no_core()
		t := newThread(false)
		C.cthr_do(t, C.OP_SEGV, 0)
		time.Sleep(5 * time.Second)
	default:
		fmt.Println("unknown mode", mode)
		os.Exit(2)
	}
	if failed {
		os.Exit(1)
	}
}

// timeout is how long a check waits for a signal. It is longer on arm64,
// because the emulated arm64 target is slow.
var timeout = 10 * time.Second

func init() {
	if runtime.GOARCH == "arm64" {
		timeout = 60 * time.Second
	}
}

// ---- the driver ----

func driver() {
	fmt.Printf("sigthread: %s/%s %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())
	exe, err := os.Executable()
	if err != nil {
		check("os.Executable", false, "%v", err)
		return
	}

	out, code, sig := run(exe, "sigs", "SIGTHREAD_HANDLERS=1")
	fmt.Print(out)
	check("the checks with C handlers ran to the end", code == 0 && sig == 0 && strings.Contains(out, "# end of checks"),
		"exit status %d, signal %d", code, sig)

	for _, c := range []struct {
		mode, what string
		cgoNote    bool
	}{
		{"segv-go", "SIGSEGV in C code called from a goroutine", true},
		{"segv-callback", "SIGSEGV in C code called from a Go callback on a C thread", true},
	} {
		out, code, sig := run(exe, c.mode, "")
		fmt.Printf("$ %s %s\n%s", "sigthread", c.mode, indent(firstLines(out, 4)))
		check(c.what+": Go's report and exit status 2",
			code == 2 && sig == 0 && strings.Contains(out, "SIGSEGV: segmentation violation") &&
				strings.Contains(out, "PC=") && strings.Contains(out, "signal arrived during cgo execution"),
			"exit status %d, signal %d", code, sig)
	}
	out, code, sig = run(exe, "segv-cthread", "")
	fmt.Printf("$ %s %s\n%s", "sigthread", "segv-cthread", indent(firstLines(out, 4)))
	check("SIGSEGV in C code on a C thread that never called Go: the runtime re-raises it with the default action",
		sig == int(syscall.SIGSEGV), "exit status %d, signal %d, %d bytes of output", code, sig, len(out))
}

// run runs exe with arg and the extra environment variable env and returns
// its combined output, its exit status and the signal that killed it.
func run(exe, arg, env string) (string, int, int) {
	cmd := exec.Command(exe, arg)
	cmd.Env = os.Environ()
	if env != "" {
		cmd.Env = append(cmd.Env, env)
	}
	cmd.Dir = os.TempDir()
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	code, sig := 0, 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			sig = int(ws.Signal())
			code = -1
		} else {
			code = ee.ExitCode()
		}
	} else if err != nil {
		code = -2
		out.WriteString(err.Error() + "\n")
	}
	return out.String(), code, sig
}

func firstLines(s string, n int) string {
	l := strings.SplitAfter(s, "\n")
	if len(l) > n {
		l = l[:n]
	}
	return strings.Join(l, "")
}

func indent(s string) string {
	if s == "" {
		return ""
	}
	s = "    " + strings.ReplaceAll(strings.TrimSuffix(s, "\n"), "\n", "\n    ")
	return s + "\n"
}

// ---- callbacks ----

const (
	cbSpin     = 1 // spin until released
	cbTouch    = 2 // write to the trap page from C
	cbNilDeref = 3 // dereference a nil pointer and recover
	cbAlt      = 4 // record the alternate stack, then as cbNilDeref
	cbPlain    = 5 // nothing
	cbSegv     = 6 // write through a null pointer from C
)

type cbState struct {
	spinning, release atomic.Bool
	result            int
	recovered         bool
	goid              int64
	alt               C.struct_altinfo
}

var (
	cbMu sync.Mutex
	cbs  = map[int]*cbState{}
)

func cb(id int) *cbState {
	cbMu.Lock()
	defer cbMu.Unlock()
	s := cbs[id]
	if s == nil {
		s = new(cbState)
		cbs[id] = s
	}
	return s
}

var nilPtr *int

// nilDeref writes through a nil pointer and reports whether the
// resulting panic was recovered.
func nilDeref() (recovered bool) {
	defer func() {
		recovered = recover() != nil
	}()
	*nilPtr = 1
	return false
}

//export goCallback
func goCallback(id, arg C.int) {
	s := cb(int(id))
	s.goid = goid()
	switch arg {
	case cbSpin:
		s.spinning.Store(true)
		for !s.release.Load() {
		}
	case cbTouch:
		s.result = int(C.touch_trap())
	case cbNilDeref:
		s.recovered = nilDeref()
	case cbAlt:
		C.get_alt(&s.alt)
		s.recovered = nilDeref()
	case cbSegv:
		C.segv_here()
	}
}

// goid returns the current goroutine's ID from its traceback header. A
// callback runs on the goroutine of the extra M it took, so the same ID
// on two threads means the same M.
func goid() int64 {
	var buf [64]byte
	var id int64 = -1
	fmt.Sscanf(string(buf[:runtime.Stack(buf[:], false)]), "goroutine %d", &id)
	return id
}

// ---- the checks with C handlers ----

func newThread(ownStack bool) C.int {
	own := C.int(0)
	if ownStack {
		own = 1
	}
	t := C.cthr_new(own)
	if t < 0 {
		fmt.Println("FAIL: cthr_new")
		os.Exit(1)
	}
	return t
}

var sigc = make(chan os.Signal, 64)

// waitSig waits for sig on sigc and reports whether it came, and no other
// signal before it.
func waitSig(sig syscall.Signal) bool {
	select {
	case s := <-sigc:
		return s == sig
	case <-time.After(timeout):
		return false
	}
}

// waitFor polls cond until it holds or the timeout passes.
func waitFor(cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(time.Millisecond)
	}
	return true
}

// stateNames are the thread states of <sys/states.h> this program meets.
var stateNames = map[C.int]string{
	-1: "unknown", 1: "RUNNING", 2: "READY", 17: "SEM",
}

func stateString(s C.int) string {
	if n, ok := stateNames[s]; ok {
		return fmt.Sprintf("%s (%d)", n, s)
	}
	return fmt.Sprint(s)
}

// waitDiag describes what C thread t's waits for commands returned and its
// state when the last signal was sent to it.
func waitDiag(t C.int) string {
	var w C.struct_waitinfo
	C.cthr_waitinfo(t, &w)
	s := fmt.Sprintf("state when signalled: %s, now: %s; commands posted %d, sem_wait returned 0: %d, EINTR: %d, other: %d",
		stateString(w.kill_state), stateString(w.state), w.posts, w.taken, w.eintr, w.other)
	if w.eintr+w.other > 0 {
		s += fmt.Sprintf(" (last: %d, errno %d %v)", w.last_r, w.last_errno, syscall.Errno(w.last_errno))
	}
	return s
}

// checkWait is check for a signal sent to C thread t while it waits for a
// command. When the check fails, it adds what the thread's waits returned.
func checkWait(t C.int, what string, ok bool, format string, args ...any) {
	check(what, ok, format, args...)
	if !ok {
		fmt.Printf("    C thread: %s\n", waitDiag(t))
	}
}

// blocked waits until C thread t is blocked in sem_wait for its next
// command, so that a signal sent next interrupts the wait. It reads the
// state that the process manager reports (STATE_SEM). cthr_new and
// cthr_do return once the thread has posted its acknowledgement, which is
// before it calls sem_wait again. A signal sent at that point is handled
// while the thread runs and interrupts nothing.
func blocked(t C.int) bool {
	return waitFor(func() bool { return C.cthr_blocked(t) != 0 })
}

func altString(a C.struct_altinfo) string {
	if a.flags&C.SS_DISABLE != 0 {
		return "none (SS_DISABLE)"
	}
	return fmt.Sprintf("%#x, %d bytes, flags %d", uintptr(a.sp), a.size, a.flags)
}

func sameAlt(a C.struct_altinfo, sp uintptr, size int) bool {
	return a.flags&C.SS_DISABLE == 0 && uintptr(a.sp) == sp && int(a.size) == size
}

const ownAltSize = 64 * 1024 // ALTSZ in sig.c
const goAltSize = 32 * 1024  // the runtime's gsignal stack

func sigs() {
	usr1, winch, usr2 := syscall.SIGUSR1, syscall.SIGWINCH, syscall.SIGUSR2
	check("C handlers for SIGUSR2 and SIGSEGV installed by a constructor before the runtime started", C.ctor_installed == 1, "")
	signal.Notify(sigc, usr1)

	// A process-directed signal, sent before any other C thread exists.
	// Every thread of the runtime blocks SIGWINCH through the initial
	// mask, except the thread of os/signal, which unblocks the signals
	// Notify asks for. C threads leave SIGWINCH unblocked. One C thread
	// waits in sem_wait, and a handler on it interrupts the wait. Another
	// spins in C on a pattern in its alternate stack, and a handler on it
	// overwrites the pattern. Before Notify asks for SIGWINCH, the thread
	// of os/signal blocks it too. So the first SIGWINCH goes to the
	// waiting C thread, where Go ignores it. QNX 8.0 then gives the
	// following ones to the same thread, as long as it leaves the signal
	// unblocked.
	t := newThread(false)
	b := blocked(t)
	e0 := C.cthr_eintr(t)
	C.cthr_note(t)
	C.kill_process(C.int(winch))
	ran := waitFor(func() bool { return C.cthr_eintr(t) > e0 })
	checkWait(t, "SIGWINCH sent to the process before Notify, when only a C thread leaves it unblocked: handled there, ignored",
		b && ran, "blocked in sem_wait: %v; wait interrupted: %v", b, ran)
	signal.Notify(sigc, winch)
	tb := newThread(true)
	C.cthr_post(tb, C.OP_SPIN, 0)
	const k = 8
	n, onT, onTb := 0, 0, 0
	for i := 0; i < k; i++ {
		blocked(t)
		e0 := C.cthr_eintr(t)
		C.cthr_mark(tb)
		C.kill_process(C.int(winch))
		if waitSig(winch) {
			n++
		}
		if waitFor2(100*time.Millisecond, func() bool { return C.cthr_eintr(t) > e0 }) {
			onT++
		}
		if C.cthr_marked(tb) == 0 {
			onTb++
		}
	}
	C.cthr_release(tb)
	C.cthr_wait(tb)
	check("SIGWINCH (Notify) sent to the process, blocked by the runtime's threads but os/signal's: delivered, also through C threads",
		n == k && onT+onTb > 0,
		"%d of %d delivered; handled on the C thread waiting in C: %d, on the C thread spinning in C: %d", n, k, onT, onTb)

	// A signal handled by Go on C threads.
	t = newThread(false)
	b = blocked(t)
	e0 = C.cthr_eintr(t)
	C.cthr_kill(t, C.int(usr1))
	got := waitSig(usr1)
	ran = waitFor(func() bool { return C.cthr_eintr(t) > e0 })
	diag := waitDiag(t)
	C.cthr_do(t, C.OP_ALT, 0)
	alt := C.cthr_alt(t)
	ok := b && got && ran && alt.flags&C.SS_DISABLE != 0
	check("SIGUSR1 (Notify) by pthread_kill to a C thread that never called Go", ok,
		"blocked in sem_wait: %v; delivered to the channel: %v; the thread's wait interrupted: %v; its alternate stack afterwards: %s", b, got, ran, altString(alt))
	if !ok {
		fmt.Printf("    C thread: %s\n", diag)
	}

	t = newThread(true)
	own := uintptr(C.cthr_ownstack(t))
	b = blocked(t)
	e0 = C.cthr_eintr(t)
	C.cthr_kill(t, C.int(usr1))
	got = waitSig(usr1)
	ran = waitFor(func() bool { return C.cthr_eintr(t) > e0 })
	diag = waitDiag(t)
	C.cthr_do(t, C.OP_ALT, 0)
	alt = C.cthr_alt(t)
	ok = b && got && ran && sameAlt(alt, own, ownAltSize)
	check("SIGUSR1 (Notify) by pthread_kill to a C thread with its own alternate stack that never called Go", ok,
		"blocked in sem_wait: %v; delivered: %v; wait interrupted: %v; alternate stack afterwards: %s (its own: %#x)", b, got, ran, altString(alt), own)
	if !ok {
		fmt.Printf("    C thread: %s\n", diag)
	}

	t = newThread(false)
	C.cthr_post(t, C.OP_GO, cbSpin)
	s := cb(int(t))
	spinning := waitFor(s.spinning.Load)
	C.cthr_kill(t, C.int(usr1))
	got = waitSig(usr1)
	s.release.Store(true)
	C.cthr_wait(t)
	check("SIGUSR1 (Notify) by pthread_kill to a C thread running a Go callback", spinning && got,
		"callback running: %v; delivered: %v", spinning, got)

	t = newThread(false)
	C.cthr_do(t, C.OP_GO, cbPlain)
	b = blocked(t)
	e0 = C.cthr_eintr(t)
	C.cthr_kill(t, C.int(usr1))
	got = waitSig(usr1)
	ran = waitFor(func() bool { return C.cthr_eintr(t) > e0 })
	checkWait(t, "SIGUSR1 (Notify) by pthread_kill to a C thread back in C after a Go callback", b && got && ran,
		"blocked in sem_wait: %v; delivered: %v; wait interrupted: %v", b, got, ran)

	// SIGUSR2 goes to the constructor's handler. Go does not deliver it.
	t = newThread(false)
	u0 := C.usr2_count
	C.cthr_kill(t, C.int(usr2))
	ran = waitFor(func() bool { return C.usr2_count > u0 })
	check("SIGUSR2 on a C thread that never called Go: forwarded to the constructor's handler", ran && C.usr2_tid == C.cthr_tid(t),
		"handler ran: %v, on thread %d (sent to %d)", ran, C.usr2_tid, C.cthr_tid(t))
	// raisebadsignal (runtime/signal_unix.go) forwards the signal. It
	// installs the constructor's handler and raises the signal. After
	// usleep(1000), it installs the runtime's handler again.
	back := waitFor(func() bool { return C.usr2_is_ctor() == 0 })
	runtime.LockOSThread()
	u0 = C.usr2_count
	C.raise_here(C.int(usr2))
	time.Sleep(50 * time.Millisecond)
	check("SIGUSR2 on a Go thread: ignored by Go, as everywhere (handlers are forwarded only for non-Go threads)",
		back && C.usr2_count == u0, "runtime's handler back: %v; constructor's handler ran %d times", back, C.usr2_count-u0)

	// SIGSEGV in C code is forwarded to the constructor's handler.
	s0 := C.segv_count
	r := C.touch_trap()
	check("SIGSEGV in C on a Go thread: forwarded to the constructor's handler",
		r == 1 && C.segv_count == s0+1 && C.segv_tid == C.self_tid(),
		"write went through: %v, handler calls %d, on this thread: %v", r == 1, C.segv_count-s0, C.segv_tid == C.self_tid())
	runtime.UnlockOSThread()

	t = newThread(false)
	s0 = C.segv_count
	C.cthr_do(t, C.OP_TOUCH, 0)
	check("SIGSEGV in C on a C thread that never called Go: forwarded",
		C.cthr_result(t) == 1 && C.segv_count == s0+1 && C.segv_tid == C.cthr_tid(t),
		"write went through: %v, handler calls %d, on that thread: %v", C.cthr_result(t) == 1, C.segv_count-s0, C.segv_tid == C.cthr_tid(t))

	t = newThread(false)
	s0 = C.segv_count
	C.cthr_do(t, C.OP_GO, cbTouch)
	check("SIGSEGV in C called from a Go callback on a C thread: forwarded",
		cb(int(t)).result == 1 && C.segv_count == s0+1 && C.segv_tid == C.cthr_tid(t),
		"write went through: %v, handler calls %d, on that thread: %v", cb(int(t)).result == 1, C.segv_count-s0, C.segv_tid == C.cthr_tid(t))
	s0 = C.segv_count
	C.cthr_do(t, C.OP_TOUCH, 0)
	check("SIGSEGV in C on the same thread back from Go: forwarded",
		C.cthr_result(t) == 1 && C.segv_count == s0+1 && C.segv_tid == C.cthr_tid(t),
		"write went through: %v, handler calls %d", C.cthr_result(t) == 1, C.segv_count-s0)

	s0 = C.segv_count
	rec := nilDeref()
	C.cthr_do(t, C.OP_GO, cbNilDeref)
	check("nil dereferences in Go stay Go panics with the constructor's SIGSEGV handler",
		rec && cb(int(t)).recovered && C.segv_count == s0,
		"recovered on a goroutine: %v, in a callback on a C thread: %v; forwarded: %d", rec, cb(int(t)).recovered, C.segv_count-s0)

	// A SIGSEGV handler installed later with SA_ONSTACK. It passes faults
	// it does not own to the handler it replaced, which is Go's.
	check("sigaction of a SIGSEGV handler with SA_ONSTACK after the runtime started", C.install_later() == 0, "")
	runtime.LockOSThread()
	l0, o0 := C.later_count, C.later_onstack
	r = C.touch_trap()
	check("the later handler takes a fault in C on a Go thread, on the thread's alternate stack",
		r == 1 && C.later_count == l0+1 && C.later_onstack == o0+1 && C.later_tid == C.self_tid(),
		"write went through: %v, calls %d, on the alternate stack %d", r == 1, C.later_count-l0, C.later_onstack-o0)
	runtime.UnlockOSThread()
	c0 := C.later_chained
	rec = nilDeref()
	t = newThread(false)
	l0, o0 = C.later_count, C.later_onstack
	C.cthr_do(t, C.OP_GO, cbTouch)
	C.cthr_do(t, C.OP_GO, cbNilDeref)
	check("it passes a nil dereference in Go to Go's handler: a Go panic, on a goroutine and in a callback",
		rec && cb(int(t)).recovered && C.later_chained == c0+2,
		"recovered: %v and %v; passed on %d times", rec, cb(int(t)).recovered, C.later_chained-c0)
	check("in C called from the callback it takes the fault, on the alternate stack the runtime set for the thread",
		cb(int(t)).result == 1 && C.later_count == l0+1 && C.later_onstack == o0+1,
		"write went through: %v, calls %d, on the alternate stack %d", cb(int(t)).result == 1, C.later_count-l0, C.later_onstack-o0)
	check("Go's SIGSEGV handler put back", C.restore_go_segv() == 0, "")

	// Alternate signal stacks around callbacks.
	t1 := newThread(true)
	own = uintptr(C.cthr_ownstack(t1))
	C.cthr_do(t1, C.OP_ALT, 0)
	before := C.cthr_alt(t1)
	C.cthr_do(t1, C.OP_GO, cbAlt)
	s1 := cb(int(t1))
	C.cthr_do(t1, C.OP_ALT, 0)
	after := C.cthr_alt(t1)
	check("a C thread with its own alternate stack: Go uses it during a callback and leaves it in place",
		sameAlt(before, own, ownAltSize) && sameAlt(s1.alt, own, ownAltSize) && s1.recovered && sameAlt(after, own, ownAltSize),
		"before %s; during %s; nil dereference recovered: %v; after %s", altString(before), altString(s1.alt), s1.recovered, altString(after))
	C.cthr_do(t1, C.OP_DROPALT, 0)
	dropped := C.cthr_result(t1)
	C.cthr_join(t1)

	t2 := newThread(false)
	C.cthr_do(t2, C.OP_ALT, 0)
	before = C.cthr_alt(t2)
	C.cthr_do(t2, C.OP_GO, cbAlt)
	s2 := cb(int(t2))
	C.cthr_do(t2, C.OP_ALT, 0)
	after = C.cthr_alt(t2)
	check("the next C thread, which has none, takes the same M after the first exited (its stack disabled and PROT_NONE)",
		dropped == 0 && s2.goid == s1.goid, "goroutine %d, then %d", s1.goid, s2.goid)
	check("during its callback the runtime's own 32 KB stack is the alternate stack, not the first thread's",
		before.flags&C.SS_DISABLE != 0 && sameAlt(s2.alt, uintptr(s2.alt.sp), goAltSize) && uintptr(s2.alt.sp) != own && s2.recovered,
		"before %s; during %s; nil dereference recovered: %v", altString(before), altString(s2.alt), s2.recovered)
	check("after the callback it stays the alternate stack: the M stays with the thread until the thread exits",
		sameAlt(after, uintptr(s2.alt.sp), goAltSize), "after %s", altString(after))
	C.cthr_join(t2)

	signal.Stop(sigc)
	fmt.Println("# end of checks")
}

func waitFor2(d time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(time.Millisecond)
	}
	return true
}
