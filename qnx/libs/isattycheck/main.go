//go:build qnx

// Command isattycheck checks github.com/mattn/go-isatty on QNX. A pseudo
// terminal is a terminal. A pipe, a regular file and /dev/null are not.
//
// Usage: isattycheck [-stdout terminal|other]
//
// With -stdout, standard output must be a terminal (terminal) or must not
// be one (other). Each check prints one line. The last line is PASS or
// FAIL, and the exit status is 1 on failure.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/creack/pty"
	"github.com/mattn/go-isatty"
)

var failed bool

func check(what string, fd uintptr, want bool) {
	got := isatty.IsTerminal(fd)
	res := "ok"
	if got != want {
		res = "FAIL"
		failed = true
	}
	fmt.Printf("%-34s IsTerminal %-5v want %-5v %s\n", what+":", got, want, res)
}

func main() {
	stdout := flag.String("stdout", "", "what standard output must be: terminal or other")
	flag.Parse()

	ptm, pts, err := pty.Open()
	if err != nil {
		fmt.Println("pty.Open:", err)
		os.Exit(1)
	}
	check("pseudo terminal "+pts.Name(), pts.Fd(), true)
	pts.Close()
	ptm.Close()

	r, w, err := os.Pipe()
	if err != nil {
		fmt.Println("os.Pipe:", err)
		os.Exit(1)
	}
	check("pipe, read end", r.Fd(), false)
	check("pipe, write end", w.Fd(), false)
	r.Close()
	w.Close()

	f, err := os.CreateTemp("", "isattycheck")
	if err != nil {
		fmt.Println("os.CreateTemp:", err)
		os.Exit(1)
	}
	check("regular file", f.Fd(), false)
	f.Close()
	os.Remove(f.Name())

	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		fmt.Println("open /dev/null:", err)
		os.Exit(1)
	}
	check("/dev/null", null.Fd(), false)
	null.Close()

	switch *stdout {
	case "terminal":
		check("standard output", os.Stdout.Fd(), true)
	case "other":
		check("standard output", os.Stdout.Fd(), false)
	case "":
	default:
		fmt.Println("-stdout must be terminal or other")
		os.Exit(2)
	}

	if failed {
		fmt.Println("FAIL")
		os.Exit(1)
	}
	fmt.Println("PASS")
}
