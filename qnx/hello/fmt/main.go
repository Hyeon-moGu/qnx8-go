// This program is a smoke test of scripts/hello-go-check.sh. It uses fmt
// and os, which exercise the syscall package. They call write, and the
// host name comes from gethostname in libc rather than from uname.
package main

import (
	"fmt"
	"os"
	"runtime"
)

func main() {
	fmt.Printf("hello from Go on QNX (fmt): GOOS=%s GOARCH=%s %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())
	host, err := os.Hostname()
	fmt.Println("hostname:", host, err)
}
