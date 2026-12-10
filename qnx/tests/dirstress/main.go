// Command dirstress is a stress test for directory listing on QNX. Many
// goroutines list a fixed directory tree, through os.Root's fs.FS and
// through os.ReadDir. Meanwhile others create, list and remove unrelated
// directories, which churns descriptor numbers. Any listing that differs
// from the expected one is printed.
//
// Usage: dirstress [seconds]
package main

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func main() {
	secs := 10
	if len(os.Args) > 1 {
		secs, _ = strconv.Atoi(os.Args[1])
	}
	base, err := os.MkdirTemp("", "dirstress")
	must(err)
	defer os.RemoveAll(base)

	tree := filepath.Join(base, "tree")
	must(os.MkdirAll(filepath.Join(tree, "DIR"), 0o755))
	must(os.MkdirAll(filepath.Join(tree, "s_target"), 0o755))
	must(os.Symlink("s_target", filepath.Join(tree, "target")))
	want := []string{"DIR", "s_target", "target"}

	var walks, bad atomic.Int64
	var mu sync.Mutex
	report := func(how string, got []string) {
		bad.Add(1)
		mu.Lock()
		defer mu.Unlock()
		if bad.Load() <= 10 {
			fmt.Fprintf(os.Stderr, "MISMATCH (%s): got %q\n", how, got)
		}
	}

	// On qnx the runtime leaves SIGCHLD at its default action unless the
	// program asks for it. Ask, so that every child that exits runs the
	// runtime's handler on some thread.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGCHLD)

	deadline := time.Now().Add(time.Duration(secs) * time.Second)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for time.Now().Before(deadline) {
				var got []string
				if g%2 == 0 {
					root, err := os.OpenRoot(tree)
					must(err)
					fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
						must(err)
						if p != "." {
							got = append(got, p)
						}
						return nil
					})
					root.Close()
				} else {
					ents, err := os.ReadDir(tree)
					must(err)
					for _, e := range ents {
						got = append(got, e.Name())
					}
				}
				walks.Add(1)
				if !slices.Equal(got, want) {
					report(map[bool]string{true: "Root walk", false: "ReadDir"}[g%2 == 0], got)
				}
			}
		}(g)
	}
	// Churn with other directories, which are opened, listed, closed and
	// removed.
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; time.Now().Before(deadline); i++ {
				d := filepath.Join(base, fmt.Sprintf("churn-%d-%d", g, i))
				must(os.MkdirAll(filepath.Join(d, "x", "y"), 0o755))
				_, err := os.ReadDir(d)
				must(err)
				must(os.RemoveAll(d))
			}
		}(g)
	}
	// CPU-bound loops and allocation churn make the runtime send
	// preemption signals (SIGURG) and run the garbage collector.
	var sink atomic.Pointer[[]byte]
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			x := 0
			for time.Now().Before(deadline) {
				for i := 0; i < 1e6; i++ {
					x += i
				}
				b := make([]byte, 64<<10)
				sink.Store(&b)
			}
			_ = x
		}()
	}
	// Child processes. SIGCHLD arrives at arbitrary threads and interrupts
	// blocking calls. QNX has no SA_RESTART.
	for g := 0; g < 2; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for time.Now().Before(deadline) {
				exec.Command("/proc/boot/echo").Run()
			}
		}()
	}
	wg.Wait()
	fmt.Printf("walks=%d mismatches=%d\n", walks.Load(), bad.Load())
}
