// Command prof checks CPU profiling of Go code that C-created threads call
// on QNX. A QNX CPU-time timer counts the CPU time of the thread that
// created it, and a thread can hold only one. So the runtime's per-M
// profiling timer must belong to the thread that is using the M. An extra
// M that one C thread gave back when it exited, and that another C thread
// takes later, needs a new timer.
//
// The program runs itself as a child process, so that it can check that
// the runtime printed nothing on standard error. The child takes a CPU
// profile (runtime/pprof) while C threads call Go. First one C thread
// that holds a CPU-time timer it created itself calls Go. Then three
// generations of four C threads each call a Go function that burns 200 ms
// of the thread's CPU time. Each generation has exited before the next
// starts, so the later ones run on extra Ms used before. The goroutine
// IDs of the callbacks show this.
//
// The checks are:
//   - every thread of every generation has samples in the Go function, in
//     proportion to the CPU time it burned. The expected rate is 100
//     samples per CPU second. The count must be within 50 to 150 percent
//     per thread and 70 to 130 percent per generation.
//   - the thread that holds a timer it created has no samples, because
//     QNX allows one CPU-time timer per thread
//   - the runtime printed nothing
//   - after the profile stopped, no SIGPROF timer of the process belongs
//     to a thread that has exited
//   - a new C thread can create a CPU-time timer
//
// It prints one line per check and exits with status 1 if any check
// failed.
package main

/*
#include "prof.h"
*/
import "C"

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"runtime/pprof"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

const (
	gens    = 3   // generations of C threads
	perGen  = 4   // threads per generation
	burnMS  = 200 // CPU time each thread burns in Go
	ownMS   = 100 // CPU time the thread with its own timer burns
	profHz  = 100 // runtime/pprof's rate
	childEn = "QNX8GO_PROF_CHILD"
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
	if os.Getenv(childEn) == "1" {
		child()
	} else {
		parent()
	}
	if failed {
		os.Exit(1)
	}
}

func parent() {
	exe, err := os.Executable()
	if err != nil {
		check("os.Executable", false, "%v", err)
		return
	}
	var stderr bytes.Buffer
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), childEn+"=1")
	cmd.Stdout = os.Stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	check("the child process exited with status 0", err == nil, "%v", errOrNil(err))
	check("the runtime printed nothing on standard error", stderr.Len() == 0, "%d bytes%s", stderr.Len(), quote(stderr.String()))
}

func errOrNil(err error) any {
	if err == nil {
		return "exit status 0"
	}
	return err
}

func quote(s string) string {
	if s == "" {
		return ""
	}
	return ": " + strconv.Quote(s)
}

// goids records the goroutine each callback ran on, by generation and
// thread. A callback runs on the goroutine of the extra M it took, so the
// same ID in two generations means the same M.
var (
	goidMu sync.Mutex
	goids  = map[[2]int]int64{}
)

//export goBurn
func goBurn(gen, thr C.int, ms C.long) {
	pprof.SetGoroutineLabels(pprof.WithLabels(context.Background(),
		pprof.Labels("gen", strconv.Itoa(int(gen)), "thr", strconv.Itoa(int(thr)))))
	id := goid()
	burn(int64(ms) * 1e6)
	pprof.SetGoroutineLabels(context.Background())
	goidMu.Lock()
	goids[[2]int{int(gen), int(thr)}] = id
	goidMu.Unlock()
}

var sink atomic.Uint64

// burn computes until the calling thread has used ns of CPU time.
//
//go:noinline
func burn(ns int64) {
	x := uint64(1)
	start := int64(C.thread_cpu_ns())
	for int64(C.thread_cpu_ns())-start < ns {
		for i := 0; i < 100000; i++ {
			x = x*6364136223846793005 + 1442695040888963407
		}
	}
	sink.Add(x)
}

// goid returns the current goroutine's ID from its traceback header.
func goid() int64 {
	var buf [64]byte
	f := strings.Fields(string(buf[:runtime.Stack(buf[:], false)]))
	if len(f) < 2 {
		return -1
	}
	id, err := strconv.ParseInt(f[1], 10, 64)
	if err != nil {
		return -1
	}
	return id
}

func child() {
	fmt.Printf("prof: %s/%s %s, GOMAXPROCS %d, %d CPUs\n", runtime.GOOS, runtime.GOARCH, runtime.Version(), runtime.GOMAXPROCS(0), runtime.NumCPU())

	var prof bytes.Buffer
	if err := pprof.StartCPUProfile(&prof); err != nil {
		check("StartCPUProfile", false, "%v", err)
		return
	}
	own := []C.struct_job{{gen: 0, thr: 0, own: 1, cpu_ms: ownMS}}
	r := C.run_threads(&own[0], 1)
	check("a C thread with a CPU-time timer of its own called Go", r == 0 && own[0].own_err == 0,
		"run_threads %d, its timer_create: %s", r, errnoString(own[0].own_err))
	jobs := make([][]C.struct_job, gens+1)
	for g := 1; g <= gens; g++ {
		jobs[g] = make([]C.struct_job, perGen)
		for t := range jobs[g] {
			jobs[g][t] = C.struct_job{gen: C.int(g), thr: C.int(t), cpu_ms: burnMS}
		}
		if r := C.run_threads(&jobs[g][0], perGen); r != 0 {
			check(fmt.Sprintf("generation %d", g), false, "run_threads: %d", r)
		}
	}
	pprof.StopCPUProfile()

	samples, err := countSamples(prof.Bytes())
	if err != nil {
		check("profile parsed", false, "%v", err)
		return
	}

	// The goroutines of the callbacks, by generation.
	seen := map[int64]bool{goids[[2]int{0, 0}]: true}
	reused := 0
	for g := 1; g <= gens; g++ {
		var ids []int64
		for t := 0; t < perGen; t++ {
			id := goids[[2]int{g, t}]
			ids = append(ids, id)
			if g >= 2 && seen[id] {
				reused++
			}
		}
		for _, id := range ids {
			seen[id] = true
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		fmt.Printf("generation %d: callbacks ran on goroutines %v\n", g, ids)
	}
	check("generations 2 and 3 ran on extra Ms used before", reused == (gens-1)*perGen,
		"%d of %d callbacks on a goroutine seen in an earlier generation", reused, (gens-1)*perGen)

	fmt.Printf("%-10s %-6s %-8s %8s %8s %8s\n", "generation", "thread", "tid", "CPU ms", "samples", "expected")
	o := own[0]
	ownSamples := samples[[2]int{0, 0}]
	fmt.Printf("%-10s %-6d %-8d %8.1f %8d %8.1f\n", "own timer", 0, o.tid, float64(o.cpu_ns)/1e6, ownSamples, 0.0)
	for g := 1; g <= gens; g++ {
		var gotGen int64
		var wantGen float64
		bad := 0
		for t, j := range jobs[g] {
			got := samples[[2]int{g, t}]
			want := float64(j.cpu_ns) / 1e9 * profHz
			fmt.Printf("%-10d %-6d %-8d %8.1f %8d %8.1f\n", g, t, j.tid, float64(j.cpu_ns)/1e6, got, want)
			if j.cpu_ns < burnMS*1e6 || float64(got) < 0.5*want || float64(got) > 1.5*want {
				bad++
			}
			gotGen += got
			wantGen += want
		}
		check(fmt.Sprintf("generation %d: samples in main.burn on every thread", g),
			bad == 0 && float64(gotGen) >= 0.7*wantGen && float64(gotGen) <= 1.3*wantGen,
			"%d samples for %.0f expected, %d of %d threads outside 50-150%%", gotGen, wantGen, bad, perGen)
	}
	check("the thread with a CPU-time timer of its own has no samples (QNX: one CPU-time timer per thread)",
		ownSamples == 0, "%d samples", ownSamples)

	var live, stale, errs C.int
	C.probe_timers(&live, &stale, &errs)
	check("no SIGPROF timer of the process belongs to a thread that has exited", stale == 0 && errs == 0,
		"%d live (disarmed with timer_settime), %d stale (EINVAL), error %s", live, stale, errnoString(errs))
	e := C.fresh_timer()
	check("a new C thread creates a CPU-time timer", e == 0, "timer_create: %s", errnoString(e))
}

func errnoString(e C.int) string {
	if e == 0 {
		return "0"
	}
	return fmt.Sprintf("errno %d", int(e))
}

// countSamples decodes a CPU profile, which is a gzip-compressed
// profile.proto (github.com/google/pprof/proto/profile.proto). It returns
// the number of samples whose stack has main.burn, for each (gen, thr)
// label pair.
func countSamples(data []byte) (map[[2]int]int64, error) {
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(zr)
	if err != nil {
		return nil, err
	}
	type sample struct {
		locs   []uint64
		values []uint64
		labels [][2]uint64 // key and str, string table indexes
	}
	var (
		strs     []string
		samples  []sample
		funcName = map[uint64]uint64{}   // name by function ID
		locFuncs = map[uint64][]uint64{} // function IDs by location ID
	)
	err = fields(b, func(num, typ int, v uint64, d []byte) error {
		switch num {
		case 2: // Sample
			var s sample
			err := fields(d, func(num, typ int, v uint64, d []byte) error {
				switch num {
				case 1:
					s.locs = ints(s.locs, typ, v, d)
				case 2:
					s.values = ints(s.values, typ, v, d)
				case 3:
					var l [2]uint64
					err := fields(d, func(num, typ int, v uint64, d []byte) error {
						if num == 1 || num == 2 {
							l[num-1] = v
						}
						return nil
					})
					s.labels = append(s.labels, l)
					return err
				}
				return nil
			})
			samples = append(samples, s)
			return err
		case 4: // Location
			var id uint64
			var fns []uint64
			err := fields(d, func(num, typ int, v uint64, d []byte) error {
				switch num {
				case 1:
					id = v
				case 4: // Line
					return fields(d, func(num, typ int, v uint64, d []byte) error {
						if num == 1 {
							fns = append(fns, v)
						}
						return nil
					})
				}
				return nil
			})
			locFuncs[id] = fns
			return err
		case 5: // Function
			var id, name uint64
			err := fields(d, func(num, typ int, v uint64, d []byte) error {
				switch num {
				case 1:
					id = v
				case 2:
					name = v
				}
				return nil
			})
			funcName[id] = name
			return err
		case 6: // string_table
			strs = append(strs, string(d))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	str := func(i uint64) string {
		if i < uint64(len(strs)) {
			return strs[i]
		}
		return ""
	}
	counts := map[[2]int]int64{}
	for _, s := range samples {
		gen, thr := -1, -1
		for _, l := range s.labels {
			n, err := strconv.Atoi(str(l[1]))
			if err != nil {
				continue
			}
			switch str(l[0]) {
			case "gen":
				gen = n
			case "thr":
				thr = n
			}
		}
		if gen < 0 || thr < 0 || len(s.values) == 0 {
			continue
		}
		inBurn := false
		for _, loc := range s.locs {
			for _, f := range locFuncs[loc] {
				if str(funcName[f]) == "main.burn" {
					inBurn = true
				}
			}
		}
		if inBurn {
			counts[[2]int{gen, thr}] += int64(s.values[0])
		}
	}
	return counts, nil
}

var errBad = errors.New("malformed profile")

// fields calls fn for each field of the protocol buffer message b. fn gets
// the number and wire type of the field, the value for varint and fixed
// types, and the data for length-delimited ones.
func fields(b []byte, fn func(num, typ int, v uint64, d []byte) error) error {
	for len(b) > 0 {
		key, n := binary.Uvarint(b)
		if n <= 0 {
			return errBad
		}
		b = b[n:]
		num, typ := int(key>>3), int(key&7)
		var v uint64
		var d []byte
		switch typ {
		case 0:
			v, n = binary.Uvarint(b)
			if n <= 0 {
				return errBad
			}
			b = b[n:]
		case 1:
			if len(b) < 8 {
				return errBad
			}
			v, b = binary.LittleEndian.Uint64(b), b[8:]
		case 2:
			l, n := binary.Uvarint(b)
			if n <= 0 || uint64(len(b)-n) < l {
				return errBad
			}
			d, b = b[n:n+int(l)], b[n+int(l):]
		case 5:
			if len(b) < 4 {
				return errBad
			}
			v, b = uint64(binary.LittleEndian.Uint32(b)), b[4:]
		default:
			return errBad
		}
		if err := fn(num, typ, v, d); err != nil {
			return err
		}
	}
	return nil
}

// ints appends the values of a repeated integer field, packed (wire type
// 2) or not.
func ints(dst []uint64, typ int, v uint64, d []byte) []uint64 {
	if typ != 2 {
		return append(dst, v)
	}
	for len(d) > 0 {
		x, n := binary.Uvarint(d)
		if n <= 0 {
			break
		}
		dst = append(dst, x)
		d = d[n:]
	}
	return dst
}
