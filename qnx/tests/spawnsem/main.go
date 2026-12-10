// Command spawnsem checks that a child started by syscall.ForkExec, which
// uses posix_spawn on QNX, starts like a forked child. The child must
// have:
//   - descriptors 0-2 closed when ProcAttr.Files is shorter
//   - the parent's initial signal mask
//   - the requested working directory
//
// Run it through the C helper so that SIGUSR1 is blocked in the initial
// mask:
//
//	report block ./spawnsem ./report
//
// A forked child restores that mask, so the expected output is
//
//	files=[0]: SIGUSR1 blocked=1 fd0=open fd1=closed fd2=closed cwd=/
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: spawnsem REPORT-HELPER")
		os.Exit(2)
	}
	helper, err := filepath.Abs(os.Args[1])
	if err != nil {
		panic(err)
	}
	out := filepath.Join(os.TempDir(), fmt.Sprintf("spawnsem-%d.txt", os.Getpid()))
	defer os.Remove(out)
	failed := false
	for _, files := range [][]uintptr{{0}, {0, 1, 2}} {
		os.Remove(out)
		pid, err := syscall.ForkExec(helper, []string{"report", "report", out},
			&syscall.ProcAttr{Dir: "/", Files: files})
		if err != nil {
			fmt.Println("ForkExec:", err)
			os.Exit(1)
		}
		var ws syscall.WaitStatus
		if _, err := syscall.Wait4(pid, &ws, 0, nil); err != nil || ws.ExitStatus() != 0 {
			fmt.Println("wait:", err, ws)
			os.Exit(1)
		}
		b, err := os.ReadFile(out)
		if err != nil {
			panic(err)
		}
		got := string(b)
		want := "SIGUSR1 blocked=1 fd0=open fd1=open fd2=open cwd=/\n"
		if len(files) == 1 {
			want = "SIGUSR1 blocked=1 fd0=open fd1=closed fd2=closed cwd=/\n"
		}
		res := "ok"
		if got != want {
			res = "FAIL, want " + want
			failed = true
		}
		fmt.Printf("files=%v: %s  -> %s\n", files, got[:len(got)-1], res)
	}
	if failed {
		os.Exit(1)
	}
}
