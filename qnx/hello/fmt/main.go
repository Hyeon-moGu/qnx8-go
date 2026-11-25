// M2 smoke test: fmt and os, which exercise the syscall package
// (write, uname-free hostname via libc gethostname).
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
