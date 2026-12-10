// Command hello checks the basic cgo calls on QNX. Go calls C functions
// and gets their results, and C prints through stdio. Strings and memory
// pass between Go and C with C.CString, C.GoString, C.GoBytes, C.malloc
// and C.free. It prints one line per check and exits with status 1 if any
// check failed.
package main

/*
#include <ctype.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static int add(int a, int b) { return a + b; }

// say prints s through stdio and returns what printf returned.
static int say(const char *s) {
	int n = printf("C says: %s\n", s);
	fflush(stdout);
	return n;
}

// upper returns an upper-case copy of s, allocated with malloc.
static char *upper(const char *s) {
	size_t i, n = strlen(s);
	char *r = malloc(n + 1);
	if (r == NULL)
		return NULL;
	for (i = 0; i <= n; i++)
		r[i] = toupper((unsigned char)s[i]);
	return r;
}

// fill sets p[i] = i*7+1 for i < n and returns the sum of the bytes.
static long fill(unsigned char *p, int n) {
	long sum = 0;
	int i;
	for (i = 0; i < n; i++) {
		p[i] = (unsigned char)(i * 7 + 1);
		sum += p[i];
	}
	return sum;
}

// sum returns the sum of the n bytes at p.
static long sum(const unsigned char *p, int n) {
	long s = 0;
	int i;
	for (i = 0; i < n; i++)
		s += p[i];
	return s;
}
*/
import "C"

import (
	"bytes"
	"fmt"
	"os"
	"runtime"
	"unsafe"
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
	fmt.Printf("hello: %s/%s %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())

	r := C.add(40, 2)
	check("Go calls C, gets a value back", r == 42, "add(40, 2) = %d", r)

	const msg = "hello from Go"
	cs := C.CString(msg)
	n := C.say(cs)
	want := len("C says: " + msg + "\n")
	check("C prints through stdio (flushed)", int(n) == want, "printf returned %d, want %d", n, want)

	u := C.upper(cs)
	got := C.GoString(u)
	check("C.CString and C.GoString", got == "HELLO FROM GO", "upper(%q) = %q", msg, got)
	check("C.GoStringN", C.GoStringN(u, 5) == "HELLO", "GoStringN(u, 5) = %q", C.GoStringN(u, 5))
	C.free(unsafe.Pointer(u))
	C.free(unsafe.Pointer(cs))

	const size = 1 << 16
	p := C.malloc(size)
	check("C.malloc", p != nil, "malloc(%d) = %p", size, p)
	csum := C.fill((*C.uchar)(p), size)
	b := C.GoBytes(p, size)
	var gsum C.long
	ok := true
	for i, v := range b {
		gsum += C.long(v)
		if v != byte(i*7+1) {
			ok = false
		}
	}
	check("C fills C memory, Go reads it (C.GoBytes)", ok && gsum == csum, "sum in C %d, in Go %d", csum, gsum)
	m := unsafe.Slice((*byte)(p), size)
	for i := range m {
		m[i] = 2
	}
	s := C.sum((*C.uchar)(p), size)
	check("Go writes C memory, C reads it", s == 2*size, "sum = %d, want %d", s, 2*size)
	C.free(p)

	gb := bytes.Repeat([]byte{3}, 1000)
	s = C.sum((*C.uchar)(unsafe.Pointer(&gb[0])), C.int(len(gb)))
	check("C reads Go memory passed as a pointer", s == 3000, "sum = %d", s)

	check("C type sizes", C.sizeof_int == 4 && C.sizeof_long == 8 && unsafe.Sizeof(uintptr(0)) == C.sizeof_size_t,
		"int %d, long %d, size_t %d", C.sizeof_int, C.sizeof_long, C.sizeof_size_t)
	check("runtime counts the C calls", runtime.NumCgoCall() >= 10, "NumCgoCall = %d", runtime.NumCgoCall())

	if failed {
		os.Exit(1)
	}
}
