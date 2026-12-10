// Command stackbound checks the stack bounds that runtime/cgo reports on
// QNX. x_cgo_getstackbound gives the runtime the g0 stack of the main
// thread and of a C thread that calls into Go. The program checks the
// bounds on these threads:
//   - the main thread
//   - a thread the runtime started
//   - a C thread with default attributes
//   - a C thread with a 1 MB stack size
//   - a C thread on a 256 KB stack of the caller's (pthread_attr_setstack)
//
// On each C thread it checks from C and from C called by a Go callback on
// that thread. The bounds must be the usable stack that the thread
// structure records (__tls()->__stackaddr, __stacksize). They must contain
// the caller's stack pointer and match the size asked for. It prints one
// line per check and exits with status 1 if any check failed.
package main

/*
#include "stack.h"
*/
import "C"

import (
	"fmt"
	"os"
	"runtime"
	"sync"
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

func init() {
	// Keep the main goroutine on the main thread.
	runtime.LockOSThread()
}

// viewOK checks one view and prints a line that describes it.
func viewOK(what string, v C.struct_view, size uintptr) {
	lo, hi, sp := uintptr(v.lo), uintptr(v.hi), uintptr(v.sp)
	ok := lo != 0 && v.lo == v.tlslo && v.hi == v.tlshi && sp >= lo && sp < hi && (size == 0 || hi-lo == size)
	check(what, ok, "thread %d: [%#x, %#x) %d KB, __tls() [%#x, %#x), stack pointer at lo+%d",
		v.tid, lo, hi, (hi-lo)/1024, uintptr(v.tlslo), uintptr(v.tlshi), sp-lo)
}

var (
	viewsMu sync.Mutex
	views   = map[int]C.struct_view{}
)

//export goViews
func goViews(kind C.int) {
	var v C.struct_view
	C.view(&v)
	viewsMu.Lock()
	views[int(kind)] = v
	viewsMu.Unlock()
}

func main() {
	fmt.Printf("stackbound: %s/%s %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())

	var v C.struct_view
	C.view(&v)
	viewOK("main thread", v, 0)

	done := make(chan C.struct_view)
	go func() {
		runtime.LockOSThread()
		var v C.struct_view
		C.view(&v)
		done <- v
	}()
	viewOK("a thread started by the runtime", <-done, 0)

	for kind, k := range []struct {
		what string
		size uintptr
	}{
		{"C thread, default attributes", 256 * 1024},
		{"C thread, pthread_attr_setstacksize 1 MB", 1024 * 1024},
		{"C thread, 256 KB stack of the caller's (pthread_attr_setstack)", 256 * 1024},
	} {
		var direct C.struct_view
		var given C.uintptr_t
		var givensize C.size_t
		if r := C.run_thread(C.int(kind), &direct, &given, &givensize); r != 0 {
			check(k.what, false, "pthread_create: %d", r)
			continue
		}
		viewOK(k.what+", from C", direct, k.size)
		viewsMu.Lock()
		cb := views[kind]
		viewsMu.Unlock()
		viewOK(k.what+", from C called by a Go callback", cb, k.size)
		if kind == 2 {
			check(k.what+": the bounds are the caller's buffer", uintptr(cb.lo) == uintptr(given) && uintptr(cb.hi) == uintptr(given)+uintptr(givensize),
				"buffer [%#x, %#x)", uintptr(given), uintptr(given)+uintptr(givensize))
		}
	}
	if failed {
		os.Exit(1)
	}
}
