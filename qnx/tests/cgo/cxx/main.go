// Command cxx checks a cgo package with a C++ file on qnx. The C++ code is
// compiled by the SDP's C++ driver (CXX), which also links the program
// with the C++ runtime library. The checks are:
//   - a static constructor that runs before Go's initialization
//   - the C++ library (std::string, std::vector, std::sort)
//   - an exception thrown and caught within C++
//   - a C++ object called from several goroutines at the same time
//
// It prints what it found and exits non-zero on any mismatch.
package main

/*
#include "cxx.h"
*/
import "C"

import (
	"fmt"
	"os"
	"sync"
	"unsafe"
)

func main() {
	fail := false
	check := func(ok bool, format string, args ...any) {
		status := "ok"
		if !ok {
			status = "FAIL"
			fail = true
		}
		fmt.Printf("%s: %s\n", status, fmt.Sprintf(format, args...))
	}

	check(C.cxx_ctor_ran() == 1, "C++ static constructor ran before main (%d)", C.cxx_ctor_ran())

	in := C.CString("cgo with C++ on qnx")
	defer C.free(unsafe.Pointer(in))
	buf := make([]byte, 64)
	n := C.cxx_sorted_words(in, (*C.char)(unsafe.Pointer(&buf[0])), C.int(len(buf)))
	got := string(buf[:n])
	check(got == "C++ cgo on qnx with", "std::string, std::vector and std::sort: %q", got)

	check(C.cxx_throw_catch(7) == 7, "exception thrown and caught in C++: %d", C.cxx_throw_catch(7))

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 1000; i++ {
				C.cxx_counter_add(1)
			}
		}()
	}
	wg.Wait()
	check(C.cxx_counter_get() == 8000, "C++ object with a std::mutex, 8 goroutines x 1000 calls: %d", C.cxx_counter_get())

	if fail {
		os.Exit(1)
	}
}
