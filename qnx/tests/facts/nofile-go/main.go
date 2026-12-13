// Command nofile-go prints the RLIMIT_NOFILE limits that a Go program has
// after its start, and the limits that its children get. It also measures
// what starting a child costs on the two paths of package syscall on qnx.
// The first path is posix_spawn. The second is fork and exec, which
// package syscall uses when posix_spawn cannot express the request
// (spawn_qnx.go, canSpawn). posix_spawn cannot set a resource limit for
// the child. So on qnx package syscall does not raise the soft
// RLIMIT_NOFILE at start, as it does on other systems, and no exec has to
// take the fork path to give the original limit back.
//
// The child is qnx/tests/facts/nofile.c, which prints its limits. The
// program starts it with os/exec in two ways. The first is as is, on the
// path that canSpawn chooses. The second has a SysProcAttr.Credential of
// the current user and group, which posix_spawn cannot express, so fork
// is used. The program prints the line of the child for each way. Then it
// starts the child N times each way and prints the median, mean and 90th
// percentile of the time per start. It does this first with the heap the
// program has at start, and then with a live heap of 128 MB. QNX does not
// overcommit, so fork must commit a copy of the private writable memory
// of the parent.
//
// Run it once as is, and once with a soft limit below the hard one, for
// example "ulimit -S -n 500" and -soft 500. The program then has the soft
// limit 500 after its start, and the child started as is goes through
// posix_spawn.
//
// The fact checked is that both children get the limits that the program
// was started with. These are the hard limit and the soft limit given
// with -soft. Without -soft, the soft limit is the one the program has
// after its start. It must then equal the hard limit, which means that Go
// has not raised it. The program exits 1 if a child reports other limits
// or a start fails. It exits 2 if it cannot tell the soft limit it was
// started with. The times are printed for information.
//
// Usage: nofile-go [-soft N] CHILD [N]
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func child(path, label string, fork bool) *exec.Cmd {
	c := exec.Command(path, label)
	if fork {
		c.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{
			Uid: uint32(os.Getuid()), Gid: uint32(os.Getgid()), NoSetGroups: true,
		}}
	}
	return c
}

func measure(path string, n int, fork bool) string {
	d := make([]time.Duration, 0, n)
	for i := 0; i < n+5; i++ {
		c := child(path, "x", fork)
		t := time.Now()
		if err := c.Run(); err != nil {
			return fmt.Sprintf("failed: %v", err)
		}
		if i >= 5 { // the first five warm up
			d = append(d, time.Since(t))
		}
	}
	slices.Sort(d)
	var sum time.Duration
	for _, x := range d {
		sum += x
	}
	us := func(x time.Duration) float64 { return float64(x) / 1e3 }
	return fmt.Sprintf("median %.0f us, mean %.0f us, p90 %.0f us (%d starts)",
		us(d[len(d)/2]), us(sum/time.Duration(len(d))), us(d[len(d)*9/10]), len(d))
}

var heap [][]byte

func main() {
	soft := flag.Int64("soft", -1, "the soft RLIMIT_NOFILE the program was started with")
	flag.Parse()
	if flag.NArg() < 1 {
		fmt.Fprintln(os.Stderr, "usage: nofile-go [-soft N] CHILD [N]")
		os.Exit(2)
	}
	path := flag.Arg(0)
	n := 200
	if flag.NArg() > 1 {
		n, _ = strconv.Atoi(flag.Arg(1))
	}
	var lim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim); err != nil {
		fmt.Println("Getrlimit:", err)
		os.Exit(1)
	}
	fmt.Printf("Go program after start: RLIMIT_NOFILE soft %d hard %d\n", lim.Cur, lim.Max)
	want := uint64(*soft)
	if *soft < 0 {
		if lim.Cur != lim.Max {
			fmt.Println("result: the soft limit is below the hard one after the start; give the one the program was started with (-soft)")
			os.Exit(2)
		}
		want = lim.Cur
	}
	bad := false
	for _, fork := range []bool{false, true} {
		label := "child started as is"
		if fork {
			label = "child started with a Credential (fork)"
		}
		out, err := child(path, label, fork).Output()
		if err != nil {
			fmt.Printf("%s: %v\n", label, err)
			os.Exit(1)
		}
		fmt.Print(string(out))
		var cs, ch uint64
		i := strings.Index(string(out), "RLIMIT_NOFILE ")
		if i < 0 {
			bad = true
			continue
		}
		if _, err := fmt.Sscanf(string(out[i:]), "RLIMIT_NOFILE soft %d hard %d", &cs, &ch); err != nil || cs != want || ch != lim.Max {
			bad = true
		}
	}
	if bad {
		fmt.Printf("result: a child did not get soft %d hard %d, the limits the program was started with\n", want, lim.Max)
		os.Exit(1)
	}
	fmt.Printf("result: both children got soft %d hard %d, the limits the program was started with\n", want, lim.Max)
	for _, h := range []int{0, 128} {
		for i := 0; i < h; i++ {
			b := make([]byte, 1<<20)
			for j := 0; j < len(b); j += 4096 {
				b[j] = 1
			}
			heap = append(heap, b)
		}
		fmt.Printf("live heap %d MB:\n", h)
		for _, fork := range []bool{false, true} {
			s := measure(path, n, fork)
			if fork {
				fmt.Printf("  with Credential: %s\n", s)
			} else {
				fmt.Printf("  as is:           %s\n", s)
			}
			if strings.HasPrefix(s, "failed") {
				fmt.Println("result: a start failed")
				os.Exit(1)
			}
		}
	}
}
