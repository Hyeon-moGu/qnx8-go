// Command gostack is the Go program that stackinfo.c starts and inspects
// (see qnx/tests/facts/nostacknote/stackinfo.c for the facts). Go's
// internal linker writes neither a QNX stack note nor PT_GNU_STACK into
// it.
//
// It prints "ready ADDR", where ADDR is the address of the bytes of
// os.Args[0]. The runtime builds os.Args on the argument strings that the
// process starts with, and these lie on the main thread's stack, which
// stackinfo checks. Then it waits for a line on its standard input. Then
// it starts itself again with the arguments "child" and a string of 32
// bytes. The child copies a function that returns 42 into the bytes of
// that argument and calls it. The parent prints one line that starts with
// "exec: yes" when the child exits 42 and "exec: no" when the child
// panics with SIGSEGV.
package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"unsafe"
)

func main() {
	if len(os.Args) == 3 && os.Args[1] == "child" {
		os.Exit(runOnArg(os.Args[2]))
	}
	fmt.Printf("ready %#x\n", uintptr(unsafe.Pointer(unsafe.StringData(os.Args[0]))))
	if _, err := bufio.NewReader(os.Stdin).ReadString('\n'); err != nil {
		os.Exit(2)
	}
	var stderr bytes.Buffer
	cmd := exec.Command(os.Args[0], "child", strings.Repeat("x", 32))
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	var ee *exec.ExitError
	switch {
	case err == nil:
		fmt.Printf("exec: error (the child exited 0)\n")
	case errors.As(err, &ee) && ee.ExitCode() == 42:
		fmt.Printf("exec: yes (the code at %s returned 42)\n", strings.TrimSpace(string(out)))
	case strings.Contains(stderr.String(), "[signal SIGSEGV"):
		fmt.Printf("exec: no (the child jumped to %s and panicked with %s)\n",
			strings.TrimSpace(string(out)), signalLine(stderr.String()))
	default:
		fmt.Printf("exec: error (%v)\n%s", err, stderr.String())
	}
}

// signalLine returns the "[signal ...]" line of a Go panic message.
func signalLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if strings.HasPrefix(l, "[signal ") {
			return strings.Trim(l, "[]")
		}
	}
	return "no signal line"
}

// runOnArg copies a function that returns 42 into the bytes of arg and
// calls it. The bytes lie on the main thread's stack.
func runOnArg(arg string) int {
	var code []byte
	switch runtime.GOARCH {
	case "amd64":
		code = []byte{0xb8, 0x2a, 0, 0, 0, 0xc3} // mov $42, %eax; ret
	case "arm64":
		code = []byte{0x40, 0x05, 0x80, 0x52, 0xc0, 0x03, 0x5f, 0xd6} // mov w0, #42; ret
	default:
		return 3
	}
	b := unsafe.Slice(unsafe.StringData(arg), len(arg))
	// An arm64 instruction must be aligned to 4 bytes.
	off := int((4 - uintptr(unsafe.Pointer(&b[0]))%4) % 4)
	copy(b[off:], code)
	pc := uintptr(unsafe.Pointer(&b[off]))
	fmt.Printf("%#x\n", pc)
	// A func value points to a word that holds the code address.
	fv := &pc
	fn := *(*func() int)(unsafe.Pointer(&fv))
	return fn()
}
