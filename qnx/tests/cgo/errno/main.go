// Command errno checks the two-result form of a cgo call on QNX,
// n, err := C.f(), which returns the C errno of the calling thread. The
// checks cover:
//   - libc calls that fail
//   - a C function that sets errno itself
//   - a call that succeeds after one that failed
//   - errno values from Go's syscall package against the C headers
//   - goroutines that fail with different errno values at the same time
//
// It prints one line per check and exits with status 1 if any check
// failed.
package main

/*
#include <errno.h>
#include <fcntl.h>
#include <unistd.h>

static int open_missing(void) { return open("/nonexistent-qnx8go/x", O_RDONLY); }

static int fail_with(int e) {
	errno = e;
	return -1;
}

static int succeed(void) { return 7; }
*/
import "C"

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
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
	fmt.Printf("errno: %s/%s %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())

	fd, err := C.open_missing()
	check("open of a missing file", fd == -1 && err == syscall.ENOENT, "open = %d, err = %v (%d)", fd, err, errnum(err))

	r, err := C.close(-1)
	check("libc close(-1) called directly", r == -1 && err == syscall.EBADF, "close = %d, err = %v (%d)", r, err, errnum(err))

	r, err = C.fail_with(C.ETIMEDOUT)
	check("errno set by C code", r == -1 && err == syscall.ETIMEDOUT, "err = %v (%d)", err, errnum(err))

	C.fail_with(C.EINVAL)
	r, err = C.succeed()
	check("a call that succeeds after one that failed", r == 7 && err == nil, "succeed = %d, err = %v", r, err)

	consts := []struct {
		name string
		g    syscall.Errno
		c    C.int
	}{
		{"ENOENT", syscall.ENOENT, C.ENOENT},
		{"EINTR", syscall.EINTR, C.EINTR},
		{"EBADF", syscall.EBADF, C.EBADF},
		{"EAGAIN", syscall.EAGAIN, C.EAGAIN},
		{"EWOULDBLOCK", syscall.EWOULDBLOCK, C.EWOULDBLOCK},
		{"ENOMEM", syscall.ENOMEM, C.ENOMEM},
		{"EACCES", syscall.EACCES, C.EACCES},
		{"EEXIST", syscall.EEXIST, C.EEXIST},
		{"EINVAL", syscall.EINVAL, C.EINVAL},
		{"ENOSYS", syscall.ENOSYS, C.ENOSYS},
		{"ENOTSUP", syscall.ENOTSUP, C.ENOTSUP},
		{"EOPNOTSUPP", syscall.EOPNOTSUPP, C.EOPNOTSUPP},
		{"EOVERFLOW", syscall.EOVERFLOW, C.EOVERFLOW},
		{"EINPROGRESS", syscall.EINPROGRESS, C.EINPROGRESS},
		{"EADDRINUSE", syscall.EADDRINUSE, C.EADDRINUSE},
		{"ECONNREFUSED", syscall.ECONNREFUSED, C.ECONNREFUSED},
		{"ETIMEDOUT", syscall.ETIMEDOUT, C.ETIMEDOUT},
	}
	ok := true
	var diff []string
	for _, c := range consts {
		_, err := C.fail_with(c.c)
		if c.g != syscall.Errno(c.c) || err != c.g {
			ok = false
			diff = append(diff, fmt.Sprintf("%s: Go %d, C %d, returned %v", c.name, int(c.g), int(c.c), err))
		}
	}
	detail := fmt.Sprintf("%d values, all equal", len(consts))
	if !ok {
		detail = fmt.Sprintf("%d values, differences: %s", len(consts), strings.Join(diff, "; "))
	}
	check("Go's errno values are the C headers' and come back from C", ok, "%s", detail)

	// errno is per thread. Goroutines, each in C calls on a separate
	// thread, fail with different values at the same time.
	const workers, calls = 16, 2000
	values := []C.int{C.ENOENT, C.EBADF, C.EINVAL, C.EACCES, C.ETIMEDOUT, C.ENOSYS, C.EEXIST, C.ENOMEM}
	bad := make([]int, workers)
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e := values[w%len(values)]
			for i := 0; i < calls; i++ {
				if i%2 == 0 {
					if _, err := C.fail_with(e); err != syscall.Errno(e) {
						bad[w]++
					}
				} else if _, err := C.succeed(); err != nil {
					bad[w]++
				}
			}
		}()
	}
	wg.Wait()
	nbad := 0
	for _, b := range bad {
		nbad += b
	}
	check("errno is per thread", nbad == 0, "%d goroutines x %d calls, %d wrong results", workers, calls, nbad)

	if failed {
		os.Exit(1)
	}
}

func errnum(err error) int {
	if e, ok := err.(syscall.Errno); ok {
		return int(e)
	}
	return 0
}
