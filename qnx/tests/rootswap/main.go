// Rootswap shows what os.Root reaches when a directory inside the root is
// replaced while the Root is in use. R/sub/f holds "inside", and out/f
// holds "outside". out is not below R. The program runs three steps:
//  1. root = os.OpenRoot(R) and sub = root.OpenRoot("sub"). R/sub is
//     renamed away and replaced by a symbolic link to ../out. Then
//     sub.Open("f") runs.
//  2. The link is replaced by a new real directory R/sub, and
//     sub.Open("f") runs again.
//  3. A race. One goroutine swaps R/sub between a real directory and a
//     symbolic link to ../out. Two others call root.Open("sub/f") for the
//     given time and count what they read.
//
// Usage: rootswap [seconds]
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func read(open func() (*os.File, error)) string {
	f, err := open()
	if err != nil {
		return "error: " + err.Error()
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		return "read error: " + err.Error()
	}
	return fmt.Sprintf("read %q", b)
}

func main() {
	secs := 5
	if len(os.Args) > 1 {
		secs, _ = strconv.Atoi(os.Args[1])
	}
	base, err := os.MkdirTemp("", "rootswap")
	must(err)
	defer os.RemoveAll(base)
	R := filepath.Join(base, "R")
	sub := filepath.Join(R, "sub")
	must(os.MkdirAll(sub, 0o755))
	must(os.WriteFile(filepath.Join(sub, "f"), []byte("inside"), 0o644))
	must(os.Mkdir(filepath.Join(base, "out"), 0o755))
	must(os.WriteFile(filepath.Join(base, "out", "f"), []byte("outside"), 0o644))

	root, err := os.OpenRoot(R)
	must(err)
	defer root.Close()
	sroot, err := root.OpenRoot("sub")
	must(err)
	fmt.Printf("1. root = OpenRoot(R), sub = root.OpenRoot(\"sub\"), nothing replaced: sub.Open(\"f\") %s\n",
		read(func() (*os.File, error) { return sroot.Open("f") }))

	must(os.Rename(sub, filepath.Join(R, "sub.old")))
	must(os.Symlink("../out", sub))
	fmt.Printf("1. R/sub renamed to R/sub.old, R/sub now a symbolic link to ../out: sub.Open(\"f\") %s\n",
		read(func() (*os.File, error) { return sroot.Open("f") }))
	fmt.Printf("1. same state: root.Open(\"sub/f\") %s\n",
		read(func() (*os.File, error) { return root.Open("sub/f") }))

	must(os.Remove(sub))
	must(os.Mkdir(sub, 0o755))
	must(os.WriteFile(filepath.Join(sub, "f"), []byte("new"), 0o644))
	fmt.Printf("2. R/sub now a new directory with f containing \"new\": sub.Open(\"f\") %s\n",
		read(func() (*os.File, error) { return sroot.Open("f") }))
	sroot.Close()

	// The race. R/sub is a real directory, and its f holds "inside".
	// R/dir and R/lnk hold the other two states while they are not at
	// R/sub.
	must(os.WriteFile(filepath.Join(sub, "f"), []byte("inside"), 0o644))
	must(os.Symlink("../out", filepath.Join(R, "lnk")))
	dir, lnk := filepath.Join(R, "dir"), filepath.Join(R, "lnk")
	var stop atomic.Bool
	var swaps int64
	var wg sync.WaitGroup
	wg.Go(func() {
		for !stop.Load() {
			must(os.Rename(sub, dir))
			must(os.Rename(lnk, sub))
			must(os.Rename(sub, lnk))
			must(os.Rename(dir, sub))
			swaps++
		}
	})
	var inside, outside, other, errLink, errNotExist, errOther atomic.Int64
	var firstErr sync.Map
	for range 2 {
		wg.Go(func() {
			for !stop.Load() {
				f, err := root.Open("sub/f")
				if err != nil {
					switch {
					case errors.Is(err, os.ErrNotExist):
						errNotExist.Add(1)
					case isEscape(err):
						errLink.Add(1)
					default:
						errOther.Add(1)
						firstErr.LoadOrStore(err.Error(), true)
					}
					continue
				}
				b, err := io.ReadAll(f)
				f.Close()
				switch {
				case err != nil:
					errOther.Add(1)
					firstErr.LoadOrStore(err.Error(), true)
				case string(b) == "inside":
					inside.Add(1)
				case string(b) == "outside":
					outside.Add(1)
				default:
					other.Add(1)
				}
			}
		})
	}
	time.Sleep(time.Duration(secs) * time.Second)
	stop.Store(true)
	wg.Wait()
	fmt.Printf("3. %d s, %d swaps of R/sub between a directory and a link to ../out; root.Open(\"sub/f\") by 2 goroutines:\n", secs, swaps)
	fmt.Printf("3.   read \"inside\" %d, read \"outside\" (outside R) %d, read anything else %d\n",
		inside.Load(), outside.Load(), other.Load())
	fmt.Printf("3.   errors: path escapes from parent %d, not exist %d, other %d\n",
		errLink.Load(), errNotExist.Load(), errOther.Load())
	firstErr.Range(func(k, _ any) bool {
		fmt.Printf("3.   other error: %s\n", k)
		return true
	})
}

func isEscape(err error) bool {
	var pe *os.PathError
	return errors.As(err, &pe) && pe.Err != nil && pe.Err.Error() == "path escapes from parent"
}
