// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package slog2_test

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/slogtest"
	"time"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/slog2"
)

var (
	unprivUser = flag.String("unpriv", "1000:1000", "user and group that TestUnprivileged runs the tests as (on -u)")
	showRaw    = flag.Bool("raw", false, "log the output of slog2info")
)

// A line is one message as slog2info -s shows it.
type line struct {
	set    string // the buffer set: its name, a dot, the process ID, maybe a suffix
	buffer string
	code   int
	sev    int
	text   string
}

func (l line) String() string {
	return fmt.Sprintf("%s %s code %d severity %d %q", l.set, l.buffer, l.code, l.sev, l.text)
}

// readBack runs slog2info -b name -s and returns the messages of the
// buffer sets of this process that are called name. slog2info prints each
// message as the time (3 fields), the buffer set, the buffer, the code,
// the severity and the text. It marks some buffer names with '*'. A line
// that does not start with a time continues the text of the message
// before it.
func readBack(t *testing.T, name string) []line {
	t.Helper()
	path, err := exec.LookPath("slog2info")
	if err != nil {
		t.Skip("no slog2info")
	}
	out, err := exec.Command(path, "-b", name, "-s").CombinedOutput()
	if *showRaw {
		t.Logf("$ slog2info -b %s -s\n%s", name, out)
	}
	if err != nil {
		t.Fatalf("slog2info -b %s -s: %v\n%s", name, err, out)
	}
	set := name + "." + strconv.Itoa(os.Getpid())
	var ls []line
	mine := false
	for _, s := range strings.Split(strings.TrimSuffix(string(out), "\n"), "\n") {
		f := strings.Fields(s)
		if len(f) < 7 || len(f[0]) != 3 || strings.Count(f[2], ":") != 2 {
			if mine {
				ls[len(ls)-1].text += "\n" + s
			}
			continue
		}
		mine = f[3] == set || strings.HasPrefix(f[3], set+".")
		if !mine {
			continue
		}
		code, err1 := strconv.Atoi(f[5])
		sev, err2 := strconv.Atoi(f[6])
		if err1 != nil || err2 != nil {
			t.Fatalf("slog2info line %q: no code and severity", s)
		}
		ls = append(ls, line{f[3], strings.TrimSuffix(f[4], "*"), code, sev, after(s, 7)})
	}
	return ls
}

// after returns s without its first n fields and the space after them.
func after(s string, n int) string {
	for range n {
		s = strings.TrimLeft(s, " ")
		i := strings.IndexByte(s, ' ')
		if i < 0 {
			return ""
		}
		s = s[i:]
	}
	return strings.TrimLeft(s, " ")
}

// tagged returns the lines whose text contains tag.
func tagged(ls []line, tag string) []line {
	var r []line
	for _, l := range ls {
		if strings.Contains(l.text, tag) {
			r = append(r, l)
		}
	}
	return r
}

// newTag returns a text that no earlier run wrote.
func newTag() string {
	return fmt.Sprintf("%d.%d", os.Getpid(), time.Now().UnixNano())
}

func register(t *testing.T, name string, v slog2.Severity, bufs ...slog2.BufferConfig) *slog2.BufferSet {
	t.Helper()
	s, err := slog2.Register(name, v, bufs...)
	if err != nil {
		t.Fatalf("Register(%q): %v", name, err)
	}
	return s
}

// TestReadBack writes a message of each severity to one buffer and a
// message to a second buffer, and reads them back with slog2info. Then it
// lowers the verbosity to Info, and the messages of severity Debug1 and
// Debug2 must not reach the buffer.
func TestReadBack(t *testing.T) {
	const name = "nto2_readback"
	s := register(t, name, slog2.Debug2, slog2.BufferConfig{Name: "main", Pages: 4}, slog2.BufferConfig{Name: "second", Pages: 2})
	defer s.Close()
	if v, c := s.Verbosity(), s.CVerbosity(); v != slog2.Debug2 || c != slog2.Debug2 {
		t.Errorf("after Register: Verbosity() %v, slog2_get_verbosity %v, want DEBUG2", v, c)
	}
	tag := newTag()
	var want []line
	for sev := slog2.Shutdown; sev <= slog2.Debug2; sev++ {
		l := line{buffer: "main", code: 100 + int(sev), sev: int(sev), text: fmt.Sprintf("readback %s %v", tag, sev)}
		if err := s.Buffer(0).Log(sev, uint16(l.code), l.text); err != nil {
			t.Fatal(err)
		}
		want = append(want, l)
	}
	l := line{buffer: "second", code: 65535, sev: int(slog2.Info), text: "second buffer " + tag + " with  two spaces"}
	if err := s.Buffer(1).Log(slog2.Info, 65535, l.text); err != nil {
		t.Fatal(err)
	}
	want = append(want, l)
	if err := s.SetVerbosity(slog2.Info); err != nil {
		t.Fatal(err)
	}
	if v, c := s.Verbosity(), s.CVerbosity(); v != slog2.Info || c != slog2.Info {
		t.Errorf("after SetVerbosity(Info): Verbosity() %v, slog2_get_verbosity %v, want INFO", v, c)
	}
	for _, sev := range []slog2.Severity{slog2.Debug1, slog2.Debug2, slog2.Info} {
		l := line{buffer: "main", code: 1, sev: int(sev), text: fmt.Sprintf("verbosity info %s %v", tag, sev)}
		if err := s.Buffer(0).Log(sev, 1, l.text); err != nil {
			t.Fatal(err)
		}
		if sev <= slog2.Info {
			want = append(want, l)
		}
	}
	if err := s.Buffer(0).Log(slog2.Info, 1, "nul\x00byte"); !errors.Is(err, syscall.EINVAL) {
		t.Errorf("Log of a text with a NUL byte: %v, want EINVAL", err)
	}

	// readBack finds the lines by the name of the buffer set and the
	// process ID. A set registered after a Close of the last open one has
	// a suffix after them (TestClose).
	got := tagged(readBack(t, name), tag)
	for i := range got {
		t.Logf("slog2info: %v", got[i])
		got[i].set = ""
	}
	checkLines(t, got, want)
}

// checkLines checks that got holds the lines of want, in any order, and
// no others.
func checkLines(t *testing.T, got, want []line) {
	t.Helper()
	n := make(map[line]int)
	for _, l := range got {
		n[l]++
	}
	for _, l := range want {
		if n[l] == 0 {
			t.Errorf("slog2info does not show %v", l)
			continue
		}
		n[l]--
	}
	for l, c := range n {
		if c > 0 {
			t.Errorf("slog2info shows %d times more than written: %v", c, l)
		}
	}
}

// TestNames registers a buffer set whose name holds characters that
// slogger2 replaces, and finds the set and its shared memory object under
// the replaced name.
func TestNames(t *testing.T) {
	const name, shown = "nto2-name x/y z:w.v=u_t", "nto2_name_x_y_z:w.v=u_t"
	s := register(t, name, slog2.Info, slog2.BufferConfig{Name: "buf-1 x", Pages: 1})
	defer s.Close()
	tag := newTag()
	if err := s.Buffer(0).Log(slog2.Info, 2, "names "+tag); err != nil {
		t.Fatal(err)
	}
	got := tagged(readBack(t, shown), tag)
	for _, l := range got {
		t.Logf("slog2info -b %s: %v", shown, l)
	}
	if len(got) != 1 || !strings.HasPrefix(got[0].set, shown+"."+strconv.Itoa(os.Getpid())) {
		t.Errorf("slog2info -b %q shows %v, want one message of buffer set %s.%d", shown, got, shown, os.Getpid())
	}
	ents, err := os.ReadDir("/dev/shmem/slogger2")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), shown+"."+strconv.Itoa(os.Getpid())) {
			t.Logf("/dev/shmem/slogger2/%s", e.Name())
			found = true
		}
	}
	if !found {
		t.Errorf("no object %s.%d in /dev/shmem/slogger2", shown, os.Getpid())
	}
}

// maxText is the length of the longest text that a slog2 message keeps
// on QNX 8.0. Of a longer text, slog2c keeps the first maxText-3 bytes
// followed by "..." and returns success.
const maxText = 511

// TestLongMessage writes messages of growing length and checks what
// slog2info shows of each.
func TestLongMessage(t *testing.T) {
	const name = "nto2_long"
	s := register(t, name, slog2.Info, slog2.BufferConfig{Name: "long", Pages: 16})
	defer s.Close()
	tag := newTag()
	sizes := []int{100, 510, 511, 512, 1000, 4000, 16000}
	msgs := make(map[int]string)
	for _, n := range sizes {
		msg := fmt.Sprintf("long %s %d ", tag, n)
		msg += strings.Repeat("x", n-len(msg))
		msgs[n] = msg
		if err := s.Buffer(0).Log(slog2.Info, uint16(n), msg); err != nil {
			t.Errorf("Log of %d bytes: %v", n, err)
		}
	}
	got := tagged(readBack(t, name), tag)
	for _, n := range sizes {
		shown := ""
		for _, l := range got {
			if l.code == n {
				shown = l.text
			}
		}
		t.Logf("message of %d bytes: slog2info shows %d, ending %q", n, len(shown), shown[max(0, len(shown)-8):])
		want := msgs[n]
		if n > maxText {
			want = want[:maxText-3] + "..."
		}
		if shown != want {
			t.Errorf("message of %d bytes: slog2info shows %d bytes ending %q, want the first %d ending %q", n, len(shown), shown[max(0, len(shown)-8):], len(want), want[len(want)-8:])
		}
	}
}

// TestHandler logs through log/slog at each level and checks the
// severities and the texts that slog2info shows.
func TestHandler(t *testing.T) {
	const name = "nto2_handler"
	s := register(t, name, slog2.Debug2, slog2.BufferConfig{Name: "slog", Pages: 4})
	defer s.Close()
	h := slog2.NewHandler(s.Buffer(0), &slog2.HandlerOptions{Level: slog.Level(-8), Code: 7})
	log := slog.New(h)
	tag := newTag()
	var want []line
	for _, c := range []struct {
		level slog.Level
		sev   slog2.Severity
	}{
		{slog.LevelDebug - 4, slog2.Debug2},
		{slog.LevelDebug, slog2.Debug1},
		{slog.LevelDebug + 2, slog2.Debug1},
		{slog.LevelInfo, slog2.Info},
		{slog2.LevelNotice, slog2.Notice},
		{slog.LevelWarn, slog2.Warning},
		{slog.LevelError, slog2.Error},
		{slog2.LevelCritical, slog2.Critical},
		{slog.Level(100), slog2.Critical},
	} {
		if got := slog2.SeverityOf(c.level); got != c.sev {
			t.Errorf("SeverityOf(%v) = %v, want %v", c.level, got, c.sev)
		}
		msg := fmt.Sprintf("level %s %v", tag, c.level)
		log.Log(context.Background(), c.level, msg)
		want = append(want, line{buffer: "slog", code: 7, sev: int(c.sev), text: msg})
	}
	log.With("conn", 3).WithGroup("req").Info("served "+tag,
		"path", "/dev/x", slog.Group("t", "ms", 1.5, "ok", true), "who", "two words",
		"empty", "", "q", `a"b`, "err", errors.New("bad thing"), "d", 1500*time.Millisecond,
		slog.Group("none"))
	want = append(want, line{buffer: "slog", code: 7, sev: int(slog2.Info),
		text: `served ` + tag + ` conn=3 req.path=/dev/x req.t.ms=1.5 req.t.ok=true req.who="two words" req.empty="" req.q="a\"b" req.err="bad thing" req.d=1.5s`})
	log.Warn("two\nlines "+tag, "nl", "a\nb")
	want = append(want, line{buffer: "slog", code: 7, sev: int(slog2.Warning), text: "two\nlines " + tag + ` nl="a\nb"`})

	got := tagged(readBack(t, name), tag)
	for i := range got {
		t.Logf("slog2info: %v", got[i])
		got[i].set = ""
	}
	checkLines(t, got, want)

	ctx := context.Background()
	hi := slog2.NewHandler(s.Buffer(0), nil)
	if hi.Enabled(ctx, slog.LevelDebug) || !hi.Enabled(ctx, slog.LevelInfo) {
		t.Errorf("handler with the default level: Enabled(DEBUG) %v, Enabled(INFO) %v", hi.Enabled(ctx, slog.LevelDebug), hi.Enabled(ctx, slog.LevelInfo))
	}
	if err := s.SetVerbosity(slog2.Warning); err != nil {
		t.Fatal(err)
	}
	if h.Enabled(ctx, slog.LevelInfo) || !h.Enabled(ctx, slog.LevelWarn) {
		t.Errorf("buffer set at verbosity WARNING: Enabled(INFO) %v, Enabled(WARN) %v", h.Enabled(ctx, slog.LevelInfo), h.Enabled(ctx, slog.LevelWarn))
	}
}

// recorder is a slog.Handler that writes through a slog2 Handler and
// keeps the text of each record and whether its time was zero.
type recorder struct {
	h    *slog2.Handler
	recs *[]record
}

type record struct {
	text     string
	level    slog.Level
	zeroTime bool
}

func (r recorder) Enabled(ctx context.Context, l slog.Level) bool { return r.h.Enabled(ctx, l) }

func (r recorder) Handle(ctx context.Context, rec slog.Record) error {
	*r.recs = append(*r.recs, record{r.h.Format(rec), rec.Level, rec.Time.IsZero()})
	return r.h.Handle(ctx, rec)
}

func (r recorder) WithAttrs(as []slog.Attr) slog.Handler {
	return recorder{r.h.WithAttrs(as).(*slog2.Handler), r.recs}
}

func (r recorder) WithGroup(name string) slog.Handler {
	return recorder{r.h.WithGroup(name).(*slog2.Handler), r.recs}
}

// parse turns the text of a record into the map that slogtest expects.
// The message is the text up to the first space. Each attribute is a
// space, the key with the names of its groups, '=' and the value, which
// may be quoted.
func parse(text string) (map[string]any, error) {
	m := make(map[string]any)
	msg, rest, _ := strings.Cut(text, " ")
	if strings.Contains(msg, "=") {
		msg, rest = "", text
	}
	m[slog.MessageKey] = msg
	for rest != "" {
		key, v, ok := strings.Cut(rest, "=")
		if !ok {
			return nil, fmt.Errorf("no '=' in %q", rest)
		}
		var val string
		if strings.HasPrefix(v, `"`) {
			q, err := strconv.QuotedPrefix(v)
			if err != nil {
				return nil, err
			}
			val, _ = strconv.Unquote(q)
			v = v[len(q):]
		} else {
			val, v, _ = strings.Cut(v, " ")
			v = " " + v
		}
		rest = strings.TrimPrefix(v, " ")
		names := strings.Split(key, ".")
		g := m
		for _, n := range names[:len(names)-1] {
			sub, ok := g[n].(map[string]any)
			if !ok {
				sub = make(map[string]any)
				g[n] = sub
			}
			g = sub
		}
		g[names[len(names)-1]] = val
	}
	return m, nil
}

// TestSlogtest runs the tests of testing/slogtest on a Handler and checks
// that slog2info shows the text of each record.
func TestSlogtest(t *testing.T) {
	const name = "nto2_slogtest"
	s := register(t, name, slog2.Info, slog2.BufferConfig{Name: "slogtest", Pages: 4})
	defer s.Close()
	var recs []record
	h := recorder{slog2.NewHandler(s.Buffer(0), &slog2.HandlerOptions{Code: 9}), &recs}
	start := len(readBack(t, name))
	err := slogtest.TestHandler(h, func() []map[string]any {
		var ms []map[string]any
		for _, r := range recs {
			m, err := parse(r.text)
			if err != nil {
				t.Fatalf("%q: %v", r.text, err)
			}
			m[slog.LevelKey] = slog2.SeverityOf(r.level).String()
			if !r.zeroTime {
				m[slog.TimeKey] = "set by slog2"
			}
			ms = append(ms, m)
		}
		return ms
	})
	if err != nil {
		t.Error(err)
	}
	got := readBack(t, name)[start:]
	if len(got) != len(recs) {
		t.Fatalf("slog2info shows %d messages, the handler wrote %d", len(got), len(recs))
	}
	for i, r := range recs {
		want := line{got[i].set, "slogtest", 9, int(slog2.SeverityOf(r.level)), r.text}
		if got[i] != want {
			t.Errorf("message %d: slog2info shows %v, want %v", i, got[i], want)
		}
	}
	t.Logf("%d records of slogtest, all shown by slog2info", len(recs))
}

// TestConcurrent logs from 8 goroutines through one Handler while
// another goroutine changes the verbosity of the buffer set. Every
// message must arrive once.
func TestConcurrent(t *testing.T) {
	const name = "nto2_concurrent"
	const writers, each = 8, 200
	s := register(t, name, slog2.Info, slog2.BufferConfig{Name: "many", Pages: 64})
	defer s.Close()
	log := slog.New(slog2.NewHandler(s.Buffer(0), nil))
	tag := newTag()
	var wg sync.WaitGroup
	stop := make(chan struct{})
	go func() {
		for v := slog2.Info; ; v ^= slog2.Info ^ slog2.Debug2 {
			select {
			case <-stop:
				return
			default:
			}
			if err := s.SetVerbosity(v); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	for g := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l := log.With("g", g)
			for i := range each {
				l.Info(tag, "i", i)
			}
		}()
	}
	wg.Wait()
	close(stop)
	seen := make(map[string]int)
	for _, l := range tagged(readBack(t, name), tag) {
		seen[l.text]++
	}
	missing := 0
	for g := range writers {
		for i := range each {
			k := fmt.Sprintf("%s g=%d i=%d", tag, g, i)
			if seen[k] != 1 {
				missing++
				if missing < 10 {
					t.Errorf("%q shown %d times", k, seen[k])
				}
			}
			delete(seen, k)
		}
	}
	for k, n := range seen {
		t.Errorf("unexpected message %q (%d times)", k, n)
	}
	t.Logf("%d goroutines wrote %d messages each, %d missing", writers, each, missing)
}

// TestClose checks the calls on a closed buffer set, and registers a set
// of the same name again.
func TestClose(t *testing.T) {
	const name = "nto2_close"
	tag := newTag()
	s := register(t, name, slog2.Info, slog2.BufferConfig{Name: "first", Pages: 1})
	h := slog2.NewHandler(s.Buffer(0), nil)
	if err := s.Buffer(0).Log(slog2.Info, 1, "before close "+tag); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := s.Buffer(0).Log(slog2.Info, 1, "after close "+tag); err != slog2.ErrClosed {
		t.Errorf("Log after Close: %v", err)
	}
	if err := h.Handle(context.Background(), slog.NewRecord(time.Now(), slog.LevelInfo, "after close", 0)); err != slog2.ErrClosed {
		t.Errorf("Handle after Close: %v", err)
	}
	if err := s.SetVerbosity(slog2.Debug1); err != slog2.ErrClosed {
		t.Errorf("SetVerbosity after Close: %v", err)
	}
	if err := s.Close(); err != slog2.ErrClosed {
		t.Errorf("second Close: %v", err)
	}
	s2 := register(t, name, slog2.Info, slog2.BufferConfig{Name: "second", Pages: 1})
	if err := s2.Buffer(0).Log(slog2.Info, 2, "registered again "+tag); err != nil {
		t.Fatal(err)
	}
	got := tagged(readBack(t, name), tag)
	for _, l := range got {
		t.Logf("slog2info: %v", l)
	}
	if len(got) != 2 || got[0].text != "before close "+tag || got[1].text != "registered again "+tag {
		t.Errorf("slog2info shows %v, want the message before Close and the one after the new Register", got)
	}
	ents, err := os.ReadDir("/dev/shmem/slogger2")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), name+"."+strconv.Itoa(os.Getpid())) {
			t.Logf("/dev/shmem/slogger2/%s", e.Name())
		}
	}
	if err := s2.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestRegisterErrors checks the arguments that Register refuses.
func TestRegisterErrors(t *testing.T) {
	five := make([]slog2.BufferConfig, 5)
	for i := range five {
		five[i] = slog2.BufferConfig{Name: "b" + strconv.Itoa(i), Pages: 1}
	}
	one := slog2.BufferConfig{Name: "b", Pages: 1}
	for _, c := range []struct {
		what string
		name string
		v    slog2.Severity
		bufs []slog2.BufferConfig
	}{
		{"no buffer", "nto2_err", slog2.Info, nil},
		{"five buffers", "nto2_err", slog2.Info, five},
		{"verbosity 8", "nto2_err", slog2.Severity(8), []slog2.BufferConfig{one}},
		{"NUL in the name", "nto2\x00err", slog2.Info, []slog2.BufferConfig{one}},
		{"NUL in a buffer name", "nto2_err", slog2.Info, []slog2.BufferConfig{{Name: "b\x00", Pages: 1}}},
		{"0 pages", "nto2_err", slog2.Info, []slog2.BufferConfig{{Name: "b", Pages: 0}}},
	} {
		s, err := slog2.Register(c.name, c.v, c.bufs...)
		if !errors.Is(err, syscall.EINVAL) {
			t.Errorf("Register with %s: %v, want EINVAL", c.what, err)
			if err == nil {
				s.Close()
			}
		}
	}
}

// TestUnprivileged runs the other tests again as a user other than root,
// when the test runs as root and the target has the "on" utility.
func TestUnprivileged(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("runs only as root")
	}
	on, err := exec.LookPath("on")
	if err != nil {
		t.Skip("no on utility")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-u", *unprivUser, self, "-test.v", "-test.run", "^Test(ReadBack|Names|Handler|Slogtest|Concurrent|Close)$"}
	out, err := exec.Command(on, args...).CombinedOutput()
	t.Logf("$ on %s\n%s", strings.Join(args, " "), out)
	if err != nil {
		t.Fatalf("as user %s: %v", *unprivUser, err)
	}
}
