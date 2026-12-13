// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package resmgr_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/resmgr"
)

var (
	pollClient  = flag.String("pollclient", "", "path of qnx/tests/neutrino/pollclient built for this target")
	notifyFacts = flag.String("notifyfacts", "", "path to read from for TestNotifyFactsClient (run by notifyfacts.c)")
	pollStress  = flag.Duration("pollstress", 3*time.Second, "duration of TestPollStress")
)

// lineLog is a Pollable log of lines. In the default mode every open
// reads every line added after it was opened. With consume set, the lines
// form one queue and each goes to one reader. Reads return whole lines,
// and writes add the lines written. The first read of each open fails
// with ErrWouldBlock if firstWouldBlock is set.
type lineLog struct {
	consume         bool
	firstWouldBlock bool

	mu      sync.Mutex
	lines   [][]byte
	head    int // consume: the next line to give out
	changed chan struct{}

	opens, closes, polls atomic.Int64
}

func newLineLog() *lineLog { return &lineLog{changed: make(chan struct{})} }

func (q *lineLog) add(line string) {
	q.mu.Lock()
	q.lines = append(q.lines, []byte(line+"\n"))
	close(q.changed)
	q.changed = make(chan struct{})
	q.mu.Unlock()
}

func (q *lineLog) Open(ctx context.Context, req *resmgr.OpenRequest) (resmgr.File, error) {
	q.opens.Add(1)
	q.mu.Lock()
	defer q.mu.Unlock()
	return &logReader{q: q, next: len(q.lines), fresh: q.firstWouldBlock}, nil
}

func (q *lineLog) Stat(ctx context.Context) (resmgr.Info, error) {
	return resmgr.Info{Mode: os.ModeCharDevice | 0666}, nil
}

type logReader struct {
	q     *lineLog
	next  int
	fresh bool
}

func (r *logReader) ready() bool {
	if r.q.consume {
		return r.q.head < len(r.q.lines)
	}
	return r.next < len(r.q.lines)
}

func (r *logReader) Poll() (resmgr.Events, <-chan struct{}) {
	r.q.polls.Add(1)
	r.q.mu.Lock()
	defer r.q.mu.Unlock()
	if r.ready() {
		return resmgr.Readable | resmgr.Writable, r.q.changed
	}
	return resmgr.Writable, r.q.changed
}

func (r *logReader) Read(ctx context.Context, p []byte, off int64) (int, error) {
	r.q.mu.Lock()
	defer r.q.mu.Unlock()
	if r.fresh {
		r.fresh = false
		return 0, resmgr.ErrWouldBlock
	}
	n := 0
	for r.ready() {
		at := &r.next
		if r.q.consume {
			at = &r.q.head
		}
		l := r.q.lines[*at]
		if n+len(l) > len(p) {
			break
		}
		n += copy(p[n:], l)
		*at++
		if r.q.consume {
			break // one line per read, so each line goes to one reader
		}
	}
	if n == 0 {
		return 0, resmgr.ErrWouldBlock
	}
	return n, nil
}

func (r *logReader) Write(ctx context.Context, p []byte, off int64) (int, error) {
	for l := range strings.Lines(string(p)) {
		r.q.add(strings.TrimSuffix(l, "\n"))
	}
	return len(p), nil
}

func (r *logReader) Close() error {
	r.q.closes.Add(1)
	return nil
}

// serveLog registers q at /dev/nto2-NAME-PID with a tracer and serves it
// until the test ends. At the end every open must have been closed.
func serveLog(t *testing.T, name string, q *lineLog, receivers int) (string, *tracer) {
	return serveCounted(t, name, q, q, receivers)
}

// serveCounted serves h, which counts its opens and closes in q.
func serveCounted(t *testing.T, name string, h resmgr.Handler, q *lineLog, receivers int) (string, *tracer) {
	t.Helper()
	path := fmt.Sprintf("/dev/nto2-%s-%d", name, os.Getpid())
	tr := new(tracer)
	srv, err := resmgr.Register(path, h, &resmgr.Options{Trace: tr.add})
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, receivers)
	for range receivers {
		go func() { served <- srv.Serve() }()
	}
	t.Cleanup(func() {
		deadline := time.Now().Add(5 * time.Second)
		for q.opens.Load() != q.closes.Load() && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if o, c := q.opens.Load(), q.closes.Load(); o != c {
			t.Errorf("%d opens, %d closes", o, c)
		}
		if err := srv.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
		for range receivers {
			if err := <-served; err != nil {
				t.Errorf("Serve: %v", err)
			}
		}
	})
	return path, tr
}

// count returns the number of trace lines that contain all of words.
func count(lines []string, words ...string) int {
	n := 0
	for _, l := range lines {
		ok := true
		for _, w := range words {
			ok = ok && strings.Contains(l, w)
		}
		if ok {
			n++
		}
	}
	return n
}

// TestNotifyFactsClient is not a test. notifyfacts.c runs it to show what
// the Go runtime's poller sends to a C framework server. It reads with a
// deadline that expires, then waits for data.
func TestNotifyFactsClient(t *testing.T) {
	if *notifyFacts == "" {
		t.Skip("for notifyfacts.c only")
	}
	f, err := os.OpenFile(*notifyFacts, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	f.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	t0 := time.Now()
	n, err := f.Read(buf)
	t.Logf("Read with a 300 ms deadline: %d, %v after %v", n, err, time.Since(t0).Round(time.Millisecond))
	f.SetReadDeadline(time.Now().Add(3 * time.Second))
	t0 = time.Now()
	n, err = f.Read(buf)
	t.Logf("Read with a 3 s deadline: %d %q, %v after %v", n, buf[:max(n, 0)], err, time.Since(t0).Round(time.Millisecond))
	f.Close()
}

// TestPollC waits for a Go-served path with poll(), select() and a
// blocking read in C. Data that arrives 200 ms after the client's open
// wakes the client. With no data, poll and select time out.
func TestPollC(t *testing.T) {
	if *pollClient == "" {
		t.Skip("no -pollclient")
	}
	q := newLineLog()
	path, tr := serveLog(t, "pollc", q, 1)
	run := func(addAfter time.Duration, args ...string) string {
		t.Helper()
		if addAfter > 0 {
			// An open reads the lines added after it. So the time
			// starts at the client's open, however long the client
			// process takes to start.
			opens := q.opens.Load()
			go func() {
				for end := time.Now().Add(time.Minute); q.opens.Load() == opens && time.Now().Before(end); {
					time.Sleep(time.Millisecond)
				}
				time.Sleep(addAfter)
				q.add("hello")
			}()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		out, err := exec.CommandContext(ctx, *pollClient, args...).CombinedOutput()
		if err != nil {
			t.Errorf("pollclient %v: %v\n%s", args, err, out)
		}
		t.Logf("pollclient %s: %s", strings.Join(args[:1], " "), strings.TrimSpace(string(out)))
		return string(out)
	}
	ms := func(out, key string) int {
		i := strings.Index(out, key)
		if i < 0 {
			return -1
		}
		v, _ := strconv.Atoi(strings.Fields(out[i+len(key):])[0])
		return v
	}
	for _, mode := range []string{"poll", "select"} {
		out := run(0, mode, path, "300")
		if !strings.Contains(out, mode+" -> 0") || ms(out, "after ") < 290 || ms(out, "after ") > 1300 {
			t.Errorf("%s with no data: %q, want a timeout after 300 ms", mode, out)
		}
		// The 200 ms start at the client's open. The client counts
		// from its call, a little later. The read that follows the
		// wake-up must find the line.
		out = run(200*time.Millisecond, mode, path, "2000")
		if !strings.Contains(out, mode+" -> 1") || !strings.Contains(out, `"hello"`) || ms(out, "after ") < 100 || ms(out, "after ") > 1200 {
			t.Errorf("%s with data after 200 ms: %q, want woken after about 200 ms", mode, out)
		}
	}
	out := run(200*time.Millisecond, "read", path)
	if !strings.Contains(out, `"hello"`) || ms(out, "after ") < 100 {
		t.Errorf("blocking read with data after 200 ms: %q", out)
	}
	lines := tr.take()
	t.Logf("the server saw %d notify messages (%d POLLARM armed, %d deliveries, %d disarms)", count(lines, "notify "),
		count(lines, "POLLARM", "armed"), count(lines, "notify deliver"), count(lines, "disarmed"))
}

func init() {
	if a := os.Getenv("NTO2_DEADLINE_CLIENT"); a != "" {
		os.Exit(deadlineClient(a))
	}
	if a := os.Getenv("NTO2_POLL_READER"); a != "" {
		os.Exit(pollReader(a))
	}
}

// deadlineClient opens path with package os and reads with a 300 ms
// deadline that expires. It then prints "waiting" and reads with a 5 s
// deadline.
func deadlineClient(path string) int {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		fmt.Println("open:", err)
		return 1
	}
	defer f.Close()
	buf := make([]byte, 64)
	f.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	t0 := time.Now()
	n, err := f.Read(buf)
	fmt.Printf("first: %d %v %d\n", n, errors.Is(err, os.ErrDeadlineExceeded), time.Since(t0).Milliseconds())
	fmt.Println("waiting")
	f.SetReadDeadline(time.Now().Add(5 * time.Second))
	t0 = time.Now()
	n, err = f.Read(buf)
	fmt.Printf("second: %q %v %d\n", buf[:n], err, time.Since(t0).Milliseconds())
	return 0
}

// checkDeadline checks the output of deadlineClient, or of the same steps
// made in the test's process.
func checkDeadline(t *testing.T, first, second string) {
	t.Helper()
	f := strings.Fields(first)
	if len(f) != 4 || f[1] != "0" || f[2] != "true" {
		t.Errorf("Read with a 300 ms deadline: %q, want 0 bytes and os.ErrDeadlineExceeded", first)
	} else if ms, _ := strconv.Atoi(f[3]); ms < 290 || ms > 1300 {
		t.Errorf("the deadline expired after %d ms, want about 300", ms)
	}
	s := strings.Fields(second)
	if len(s) != 4 || s[1] != `"data\n"` || s[2] != "<nil>" {
		t.Errorf("Read after data was added: %q", second)
	} else if ms, _ := strconv.Atoi(s[3]); ms < 150 || ms > 1500 {
		t.Errorf("data added after 200 ms was read after %d ms", ms)
	}
}

// TestReadDeadline reads a Go-served path from another process with
// package os, which registers it with the runtime's poller. It checks
// that a deadline expires and that data that arrives wakes the reader.
func TestReadDeadline(t *testing.T) {
	q := newLineLog()
	path, tr := serveLog(t, "deadline", q, 1)
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "NTO2_DEADLINE_CLIENT="+path)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(out)
	var lines []string
	for sc.Scan() {
		lines = append(lines, sc.Text())
		if sc.Text() == "waiting" {
			time.Sleep(200 * time.Millisecond)
			q.add("data")
		}
	}
	if err := cmd.Wait(); err != nil || len(lines) != 3 {
		t.Fatalf("client: %v: %q", err, lines)
	}
	checkDeadline(t, lines[0], lines[2])
	trace := tr.take()
	t.Logf("client: %q; the server saw a POLL %d times, a POLLARM %d times, made %d deliveries; devctls: %q",
		lines, count(trace, "notify POLL "), count(trace, "notify POLLARM"), count(trace, "notify deliver"),
		slices.DeleteFunc(slices.Clone(trace), func(s string) bool { return !strings.Contains(s, "devctl") }))
	if count(trace, "notify POLL ") == 0 || count(trace, "notify deliver", ": ok") == 0 {
		t.Errorf("the runtime's poller did not use the server: %q", trace)
	}
}

// TestReadDeadlineSelf does the same in one process, which serves the
// path and reads it with GOMAXPROCS=1. This deadlocks unless the runtime
// releases its P while it waits for the answer to an ionotify message.
func TestReadDeadlineSelf(t *testing.T) {
	if !inChild("TestReadDeadlineSelf") {
		out := runChild(t, "TestReadDeadlineSelf", 20*time.Second, "GOMAXPROCS=1")
		t.Logf("%s", out)
		return
	}
	if n := runtime.GOMAXPROCS(0); n != 1 {
		t.Fatalf("GOMAXPROCS %d, want 1", n)
	}
	q := newLineLog()
	path, _ := serveLog(t, "deadline-self", q, 1)
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	buf := make([]byte, 64)
	f.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	t0 := time.Now()
	n, err := f.Read(buf)
	first := fmt.Sprintf("first: %d %v %d", n, errors.Is(err, os.ErrDeadlineExceeded), time.Since(t0).Milliseconds())
	go func() {
		time.Sleep(200 * time.Millisecond)
		q.add("data")
	}()
	f.SetReadDeadline(time.Now().Add(5 * time.Second))
	t0 = time.Now()
	n, err = f.Read(buf)
	second := fmt.Sprintf("second: %q %v %d", buf[:n], err, time.Since(t0).Milliseconds())
	t.Logf("in the serving process, GOMAXPROCS=1: %s; %s", first, second)
	checkDeadline(t, first, second)
}

// TestManyReaders blocks 64 goroutines in Read on 64 opens of one path
// whose lines form a queue, then adds 64 lines one at a time. Each line
// must wake one reader.
func TestManyReaders(t *testing.T) {
	q := newLineLog()
	q.consume = true
	path, tr := serveLog(t, "readers", q, 2)
	const n = 64
	files := make([]*os.File, n)
	for i := range files {
		f, err := os.OpenFile(path, os.O_RDONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		files[i] = f
		t.Cleanup(func() { f.Close() }) // also ends a Read still waiting after a failure
	}
	var returned atomic.Int32
	got := make(chan string, n)
	var wg sync.WaitGroup
	for _, f := range files {
		wg.Go(func() {
			buf := make([]byte, 64)
			k, err := f.Read(buf)
			returned.Add(1)
			if err != nil {
				got <- "error: " + err.Error()
			} else {
				got <- string(buf[:k])
			}
		})
	}
	time.Sleep(200 * time.Millisecond)
	if r := returned.Load(); r != 0 {
		t.Fatalf("%d reads returned before any line was added", r)
	}
	var seen []string
	for i := range n {
		q.add(fmt.Sprint(i))
		select {
		case s := <-got:
			seen = append(seen, strings.TrimSpace(s))
		case <-time.After(5 * time.Second):
			t.Fatalf("line %d woke no reader within 5 s (%d returned)", i, returned.Load())
		}
		if r := returned.Load(); r != int32(i+1) {
			t.Fatalf("after %d lines, %d reads returned", i+1, r)
		}
	}
	wg.Wait()
	for _, f := range files {
		f.Close()
	}
	slices.SortFunc(seen, func(a, b string) int { x, _ := strconv.Atoi(a); y, _ := strconv.Atoi(b); return x - y })
	for i, s := range seen {
		if s != fmt.Sprint(i) {
			t.Fatalf("lines read: %v", seen)
		}
	}
	trace := tr.take()
	t.Logf("64 readers blocked in Read, woken one by one by 64 lines: %d POLLARMs, %d deliveries, %d of them failed",
		count(trace, "notify POLLARM"), count(trace, "notify deliver"), count(trace, "notify deliver")-count(trace, "notify deliver", ": ok"))
}

// TestSelfOpenResmgr and TestSelfOpenGCResmgr are TestSelfOpen and
// TestSelfOpenGC (selfopen_qnx_test.go) with the path served by package
// resmgr instead of the minimal server of notify_qnx_test.go. The path is
// a character device whose first read of each open fails with EAGAIN, so
// that the poller arms it. Its arm finds input immediately.
func TestSelfOpenResmgr(t *testing.T) {
	if !inChild("TestSelfOpenResmgr") {
		out := runChild(t, "TestSelfOpenResmgr", 10*time.Second, "GOMAXPROCS=1")
		t.Logf("%s", out)
		return
	}
	if n := runtime.GOMAXPROCS(0); n != 1 {
		t.Fatalf("GOMAXPROCS %d, want 1", n)
	}
	path, tr := serveHello(t)
	for range 20 {
		readSelf(t, path)
	}
	trace := tr.take()
	t.Logf("20 opens and reads served by package resmgr in this process: %d notification probes, %d arms", count(trace, "notify POLL "), count(trace, "notify POLLARM"))
	if count(trace, "notify POLL ") != 20 || count(trace, "notify POLLARM") == 0 {
		t.Errorf("the poller did not ask the server")
	}
}

func TestSelfOpenGCResmgr(t *testing.T) {
	if !inChild("TestSelfOpenGCResmgr") {
		out := runChild(t, "TestSelfOpenGCResmgr", 20*time.Second, "GOMAXPROCS=4")
		t.Logf("%s", out)
		return
	}
	path, tr := serveHello(t)
	var stop atomic.Bool
	gcs := make(chan int)
	go func() {
		n := 0
		for !stop.Load() {
			runtime.GC()
			n++
		}
		gcs <- n
	}()
	opens := 0
	for t0 := time.Now(); time.Since(t0) < 2*time.Second; opens++ {
		readSelf(t, path)
	}
	stop.Store(true)
	t.Logf("%d opens and reads served by package resmgr in this process (%d arms) during %d runtime.GC calls", opens, count(tr.take(), "notify POLLARM"), <-gcs)
}

// serveHello serves a lineLog that holds "hello" for every open, whose
// first read fails with EAGAIN.
func serveHello(t *testing.T) (string, *tracer) {
	q := newLineLog()
	return serveCounted(t, "hello", &helloLog{q}, q, 1)
}

// helloLog is a lineLog whose opens start before the line "hello", and
// whose reads then end with io.EOF.
type helloLog struct{ *lineLog }

func (h *helloLog) Open(ctx context.Context, req *resmgr.OpenRequest) (resmgr.File, error) {
	h.opens.Add(1)
	q := newLineLog()
	q.add("hello")
	q.lines[0] = []byte("hello")
	return &helloReader{logReader{q: q, fresh: true}, h.lineLog}, nil
}

type helloReader struct {
	logReader
	parent *lineLog
}

func (r *helloReader) Read(ctx context.Context, p []byte, off int64) (int, error) {
	n, err := r.logReader.Read(ctx, p, off)
	if errors.Is(err, resmgr.ErrWouldBlock) && !r.fresh && r.next == 1 {
		return 0, io.EOF // all was read, so this is the end
	}
	return n, err
}

func (r *helloReader) Close() error {
	r.parent.closes.Add(1)
	return nil
}

// pollReader is a reader process of TestPollStress. arg is
// "PATH|DEADLINE". pollReader reads PATH with package os until the record
// "end", and each Read has the deadline. It then prints its counts as
// pollclient stress does. The output is a summary line, followed by one
// line for every Read that held it more than 100 ms beyond what it waited
// for:
//
//	wait read START MS timeout|data
//
// START is in Unix nanoseconds. For a Read that timed out, only the time
// beyond its deadline counts. For any other Read, its whole time counts.
func pollReader(arg string) int {
	path, ds, _ := strings.Cut(arg, "|")
	d, _ := time.ParseDuration(ds)
	f, err := os.OpenFile(path, os.O_RDONLY, 0)
	if err != nil {
		fmt.Println("open:", err)
		return 1
	}
	defer f.Close()
	buf := make([]byte, 4096)
	var rest []byte
	first, last, n, gaps, timeouts, late := int64(-1), int64(-1), 0, 0, 0, 0
	var longest time.Duration
	var waits []string
	for {
		f.SetReadDeadline(time.Now().Add(d))
		t0 := time.Now()
		k, err := f.Read(buf)
		el := time.Since(t0)
		longest = max(longest, el)
		timedOut := errors.Is(err, os.ErrDeadlineExceeded)
		held, result := el, "data"
		if timedOut {
			held, result = el-d, "timeout"
		}
		if held > 100*time.Millisecond {
			waits = append(waits, fmt.Sprintf("wait read %d %d %s", t0.UnixNano(), el.Milliseconds(), result))
		}
		if timedOut {
			timeouts++
			if el > d+time.Second {
				late++
			}
			continue
		}
		if err != nil {
			fmt.Println("read:", err)
			return 1
		}
		rest = append(rest, buf[:k]...)
		for {
			i := bytes.IndexByte(rest, '\n')
			if i < 0 {
				break
			}
			line := string(rest[:i])
			rest = rest[i+1:]
			if line == "end" {
				fmt.Printf("goreader: records %d first %d last %d gaps %d timeouts %d late %d longest read %d ms\n",
					n, first, last, gaps, timeouts, late, longest.Milliseconds())
				for _, w := range waits {
					fmt.Println(w)
				}
				if gaps != 0 {
					return 1
				}
				return 0
			}
			v, _ := strconv.ParseInt(line, 10, 64)
			if first < 0 {
				first = v
			} else if v != last+1 {
				gaps++
			}
			last = v
			n++
		}
	}
}

// TestPollStress serves one path to many readers for the duration
// -pollstress. The path is a log that gains a record at random intervals.
// The readers are 8 C clients blocked in poll() and 8 Go reader processes
// blocked in Read with deadlines. Four more readers, two of each kind,
// are killed at random times while they wait. Meanwhile every process
// gets SIGURG as fast as one goroutine can send it. The test checks
// these rules:
//
//   - Every surviving reader reads every record from its first on.
//   - Every open is closed.
//   - No event is delivered after its client went.
//   - No reader waits past its timeout or deadline by more than a second,
//     unless a reader of the other kind was held as long over the same
//     time.
//
// On a QEMU target whose host is loaded, the whole guest stops for
// seconds now and then. The server, the writer and the readers of both
// kinds all wait. A wait that spans the stop ends either with a timeout
// or with the data that the writer adds when it runs again. Which of the
// two happens is a race. pollclient and pollReader count the timeout as
// late, and the data not. A stop may also be split over two calls of one
// reader and fall within one call of another.
//
// So each reader reports every call that held it. A late wait must be
// matched by a reader of the other kind held, in calls that overlap it,
// for at least its lateness less a second. A late Go reader with no C
// reader in poll() held as long points at the Go wake-up path, that is
// the runtime's poller and timers. A late C reader with no Go reader held
// as long points at the C library's poll().
func TestPollStress(t *testing.T) {
	if *pollClient == "" {
		t.Skip("no -pollclient")
	}
	q := newLineLog()
	path, tr := serveLog(t, "pollstress", q, 4)
	type client struct {
		cmd    *exec.Cmd
		out    *strings.Builder
		victim bool
		kind   string
	}
	var clients []*client
	start := func(kind string, victim bool) {
		var cmd *exec.Cmd
		if kind == "c" {
			cmd = exec.Command(*pollClient, "stress", path, "300")
		} else {
			cmd = exec.Command(os.Args[0], "-test.run=^$")
			cmd.Env = append(os.Environ(), "NTO2_POLL_READER="+path+"|300ms")
		}
		c := &client{cmd: cmd, out: new(strings.Builder), victim: victim, kind: kind}
		cmd.Stdout, cmd.Stderr = c.out, c.out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		clients = append(clients, c)
	}
	for i := range 20 {
		kind := "c"
		if i%2 == 1 {
			kind = "go"
		}
		start(kind, i >= 16)
	}
	// Every client has opened the path before the first record.
	for deadline := time.Now().Add(20 * time.Second); q.opens.Load() < int64(len(clients)); {
		if time.Now().After(deadline) {
			t.Fatalf("only %d of %d clients opened the path", q.opens.Load(), len(clients))
		}
		time.Sleep(10 * time.Millisecond)
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	var signals atomic.Int64
	var bg sync.WaitGroup
	pids := []int{os.Getpid()}
	for _, c := range clients {
		pids = append(pids, c.cmd.Process.Pid)
	}
	bg.Go(func() {
		for ctx.Err() == nil {
			for _, pid := range pids {
				if syscall.Kill(pid, syscall.SIGURG) == nil {
					signals.Add(1)
				}
			}
		}
	})
	rnd := rand.New(rand.NewPCG(uint64(os.Getpid()), 2))
	kills := make(map[*client]time.Duration)
	for _, c := range clients {
		if c.victim {
			kills[c] = *pollStress/5 + time.Duration(rnd.Int64N(int64(*pollStress*3/5)))
		}
	}
	records := 0
	t0 := time.Now()
	for time.Since(t0) < *pollStress {
		time.Sleep(time.Duration(rnd.IntN(20)) * time.Millisecond)
		q.add(fmt.Sprint(records))
		records++
		for c, at := range kills {
			if time.Since(t0) >= at {
				c.cmd.Process.Kill()
				delete(kills, c)
			}
		}
	}
	q.add("end")
	done := make(chan *client, len(clients))
	for _, c := range clients {
		go func() {
			c.cmd.Wait()
			done <- c
		}()
	}
	limit := time.After(30 * time.Second)
	for range clients {
		select {
		case <-done:
		case <-limit:
			for _, c := range clients {
				if c.cmd.ProcessState == nil {
					t.Errorf("a %s client is still running 30 s after the last record: stuck", c.kind)
					c.cmd.Process.Kill()
				}
			}
			stop()
			bg.Wait()
			t.FailNow()
		}
	}
	stop()
	bg.Wait()
	// A wait is a call of a reader that held it more than 100 ms past what
	// it waited for. The call is a poll or read of a C client, or a Read
	// of a Go reader. held and end bound that part, in Unix nanoseconds.
	// For a call that timed out, the part starts at its timeout or
	// deadline. For any other call, it is the whole call. A wait is late
	// if it timed out more than a second after its timeout or deadline.
	const timeout = 300 * time.Millisecond
	type wait struct {
		kind      string
		pid       int
		held, end int64
		late      bool
		line      string
	}
	var waits []wait
	var survivors, totalReads int
	for _, c := range clients {
		if c.victim {
			continue
		}
		survivors++
		out := c.out.String()
		f := strings.Fields(out)
		if !c.cmd.ProcessState.Success() || len(f) < 13 || f[1] != "records" {
			t.Errorf("%s client: %v\n%s", c.kind, c.cmd.ProcessState, out)
			continue
		}
		n, _ := strconv.Atoi(f[2])
		first, _ := strconv.Atoi(f[4])
		last, _ := strconv.Atoi(f[6])
		if last != records-1 || n != last-first+1 {
			t.Errorf("%s client read %d records, %d to %d, of %d: %s", c.kind, n, first, last, records, out)
		}
		totalReads += n
		for _, l := range strings.Split(out, "\n") {
			// wait poll|read START MS RESULT
			w := strings.Fields(l)
			if len(w) != 5 || w[0] != "wait" {
				continue
			}
			start, _ := strconv.ParseInt(w[2], 10, 64)
			ms, _ := strconv.ParseInt(w[3], 10, 64)
			el := time.Duration(ms) * time.Millisecond
			held := start
			timedOut := (w[1] == "poll" && w[4] == "0") || w[4] == "timeout"
			if timedOut {
				held += int64(timeout)
			}
			waits = append(waits, wait{c.kind, c.cmd.Process.Pid, held, start + int64(el), timedOut && el > timeout+time.Second, c.kind + " client: " + l})
		}
	}
	// Each late wait must be matched by a reader of the other kind held, in
	// calls that overlap the late part, for its lateness less a second.
	var lates, nwaits [2]int
	var longestHeld [2]time.Duration
	for _, w := range waits {
		k := 0
		if w.kind == "go" {
			k = 1
		}
		nwaits[k]++
		longestHeld[k] = max(longestHeld[k], time.Duration(w.end-w.held))
		if !w.late {
			continue
		}
		lates[k]++
		need := time.Duration(w.end-w.held) - time.Second
		heldBy := make(map[int]time.Duration)
		for _, o := range waits {
			if o.kind != w.kind && o.end > w.held && o.held < w.end {
				heldBy[o.pid] += time.Duration(min(w.end, o.end) - max(w.held, o.held))
			}
		}
		var most time.Duration
		for _, h := range heldBy {
			most = max(most, h)
		}
		if most < need {
			t.Errorf("%s: %v past its timeout, while no reader of the other kind was held more than %v over that time", w.line, need+time.Second, most)
		}
	}
	t.Logf("calls that held a reader more than 100 ms past what it waited for: %d of C clients, the longest held %v; %d of Go readers, the longest held %v; late (a timeout more than 1 s past it): %d of C clients, %d of Go readers, each matched by readers of the other kind",
		nwaits[0], longestHeld[0], nwaits[1], longestHeld[1], lates[0], lates[1])
	trace := tr.take()
	deliveries := count(trace, "notify deliver")
	failed := deliveries - count(trace, "notify deliver", ": ok")
	t.Logf("%v, %d records at random intervals, %d SIGURG sent; %d surviving readers (8 poll() in C, 8 Read with a 300 ms deadline in Go) read %d records, every one in order; 4 killed while they waited; %d notify messages, %d events delivered, %d deliveries failed (a client that had gone before its disconnect pulse was handled)",
		*pollStress, records, signals.Load(), survivors, totalReads, count(trace, "notify "), deliveries-failed, failed)
	// serveLog's cleanup checks that every open was closed.
}
