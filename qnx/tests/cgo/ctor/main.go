// Command ctor checks the start of a cgo program on QNX. Such a program is
// linked by the C toolchain and entered from the C start-up file crt1.o.
// The checks are:
//   - C constructors ran in priority order, after the C library was
//     initialized and before Go's package initialization
//   - the arguments, environment and auxiliary vector that the Go runtime
//     found are the ones the C library has
//   - os.Setenv and os.Unsetenv reach the C environment
//
// It prints one line per check and exits with status 1 if any check
// failed. Run it with a few arguments, for example:
//
//	ctor one "two words" three
package main

/*
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <sys/auxv.h>
#include <unistd.h>

// Set by the C library's initialization (_init_libc), which crt1.o calls
// before the constructors and main.
extern int _argc;
extern char **_argv;
extern auxv_t *_auxv;

// Read from Go, so not static.
static int seq;
int first_at, second_at, plain_at, go_init_at;
int ctor_argc = -1;
char *ctor_path;

__attribute__((constructor(101))) static void first(void) { first_at = ++seq; }
__attribute__((constructor(102))) static void second(void) { second_at = ++seq; }

// plain runs after the constructors with a priority. It records what the
// C library offers at that point: the argument count and, through
// getenv and malloc, a copy of PATH.
__attribute__((constructor)) static void plain(void) {
	const char *p = getenv("PATH");
	plain_at = ++seq;
	ctor_argc = _argc;
	ctor_path = strdup(p != NULL ? p : "");
}

static void mark_go_init(void) { go_init_at = ++seq; }

static int argc(void) { return _argc; }
static char *argv(int i) { return _argv[i]; }
static char *env(int i) { return environ[i]; }

static uintptr_t auxv_addr(void) { return (uintptr_t)_auxv; }

// auxv_get returns the type and value of entry i of the C library's
// auxiliary vector.
static void auxv_get(int i, long *type, long *val) {
	*type = _auxv[i].a_type;
	*val = _auxv[i].a_un.a_val;
}
*/
import "C"

import (
	"fmt"
	"os"
	"runtime"
	"slices"
	"unsafe"
)

//go:linkname getAuxv runtime.getAuxv
func getAuxv() []uintptr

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
	C.mark_go_init()
}

func main() {
	fmt.Printf("ctor: %s/%s %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())

	check("C constructors ran before Go's package initialization, in priority order",
		C.first_at == 1 && C.second_at == 2 && C.plain_at == 3 && C.go_init_at == 4,
		"constructor(101) %d, constructor(102) %d, constructor %d, Go init %d", C.first_at, C.second_at, C.plain_at, C.go_init_at)
	check("the C library was initialized before the constructors", int(C.ctor_argc) == len(os.Args) && C.GoString(C.ctor_path) == os.Getenv("PATH"),
		"_argc %d in the constructor, PATH copied with getenv and strdup: %q", C.ctor_argc, C.GoString(C.ctor_path))

	var cargs []string
	for i := range int(C.argc()) {
		cargs = append(cargs, C.GoString(C.argv(C.int(i))))
	}
	check("os.Args is the C library's _argc and _argv", slices.Equal(cargs, os.Args), "%q", os.Args)

	var cenv []string
	for i := 0; C.env(C.int(i)) != nil; i++ {
		cenv = append(cenv, C.GoString(C.env(C.int(i))))
	}
	check("os.Environ is the C library's environ", slices.Equal(cenv, os.Environ()), "%d variables", len(cenv))

	auxv := getAuxv()
	ok := len(auxv) > 0 && C.auxv_addr() == C.uintptr_t(uintptr(unsafe.Pointer(&auxv[0])))
	pagesz := uintptr(0)
	for i := 0; i < len(auxv)/2; i++ {
		var typ, val C.long
		C.auxv_get(C.int(i), &typ, &val)
		if uintptr(typ) != auxv[2*i] || uintptr(val) != auxv[2*i+1] {
			ok = false
		}
		if auxv[2*i] == C.AT_PAGESZ {
			pagesz = auxv[2*i+1]
		}
	}
	var typ, val C.long
	C.auxv_get(C.int(len(auxv)/2), &typ, &val)
	ok = ok && typ == C.AT_NULL
	check("the runtime's auxiliary vector is the C library's _auxv", ok && pagesz == uintptr(os.Getpagesize()),
		"%d entries at the same address, AT_PAGESZ %d", len(auxv)/2, pagesz)

	os.Setenv("CGO_CTOR_SET", "yes")
	v := C.getenv(C.CString("CGO_CTOR_SET"))
	check("os.Setenv reaches the C environment", v != nil && C.GoString(v) == "yes", "getenv = %q", C.GoString(v))
	os.Unsetenv("CGO_CTOR_SET")
	v = C.getenv(C.CString("CGO_CTOR_SET"))
	check("os.Unsetenv reaches the C environment", v == nil, "getenv = %v", v)

	if failed {
		os.Exit(1)
	}
}
