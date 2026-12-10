// Package check holds the code that the showcase clients share:
//
//   - payloads that can be verified from their sequence number alone
//   - a tally of what a receiver saw
//   - latency statistics
//   - the result lines
package check

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"os"
	"slices"
	"sync"
	"time"
)

// Payload returns size bytes for sequence number seq. The first 8 bytes
// hold seq in big-endian order, and a xorshift stream seeded by seq fills
// the rest. size must be at least 8.
func Payload(seq uint64, size int) []byte {
	b := make([]byte, size)
	binary.BigEndian.PutUint64(b, seq)
	x := seq*0x9E3779B97F4A7C15 + 1
	for i := 8; i < size; i++ {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		b[i] = byte(x)
	}
	return b
}

// Seq returns the sequence number a payload carries, 0 if it is too short.
func Seq(b []byte) uint64 {
	if len(b) < 8 {
		return 0
	}
	return binary.BigEndian.Uint64(b)
}

// Valid reports whether b is the payload for the sequence number that b
// carries.
func Valid(b []byte, size int) bool {
	if len(b) != size {
		return false
	}
	want := Payload(Seq(b), size)
	return string(want) == string(b)
}

// Tally counts what one receiver saw of a stream of payloads numbered in
// order from 1. It keeps these counts and sums:
//
//   - the payloads received
//   - the payloads duplicated or out of order
//   - the payloads missing, which are the gaps in the sequence numbers
//   - the payloads corrupted
//   - a running CRC-32 over the payloads in arrival order
type Tally struct {
	mu        sync.Mutex
	Size      int
	Received  int
	Dup       int // sequence number not above the highest seen
	Lost      int // gaps in the sequence numbers seen so far
	Corrupt   int
	Last      uint64
	CRC       uint32
	FirstSeen time.Time
	LastSeen  time.Time
}

// Add records one payload.
func (t *Tally) Add(b []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	if t.Received == 0 {
		t.FirstSeen = now
	}
	t.LastSeen = now
	t.Received++
	t.CRC = crc32.Update(t.CRC, crc32.IEEETable, b)
	if !Valid(b, t.Size) {
		t.Corrupt++
		return
	}
	s := Seq(b)
	switch {
	case s <= t.Last:
		t.Dup++
	case s > t.Last+1:
		t.Lost += int(s - t.Last - 1)
		t.Last = s
	default:
		t.Last = s
	}
}

// Count returns the number of payloads received so far.
func (t *Tally) Count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.Received
}

// SentCRC is the CRC-32 of payloads 1..n of the given size.
func SentCRC(n, size int) uint32 {
	var c uint32
	for i := 1; i <= n; i++ {
		c = crc32.Update(c, crc32.IEEETable, Payload(uint64(i), size))
	}
	return c
}

// Wait waits until count() reaches n, or until it has not changed for
// idle. It returns how long it waited.
func Wait(count func() int, n int, idle time.Duration) time.Duration {
	start := time.Now()
	last, lastChange := -1, time.Now()
	for {
		c := count()
		if c >= n {
			return time.Since(start)
		}
		if c != last {
			last, lastChange = c, time.Now()
		} else if time.Since(lastChange) > idle {
			return time.Since(start)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Latencies summarises round-trip times.
func Latencies(d []time.Duration) string {
	if len(d) == 0 {
		return "no samples"
	}
	s := slices.Clone(d)
	slices.Sort(s)
	p := func(q float64) time.Duration { return s[int(q*float64(len(s)-1))] }
	return fmt.Sprintf("min %v median %v p99 %v max %v", s[0].Round(time.Microsecond),
		p(0.5).Round(time.Microsecond), p(0.99).Round(time.Microsecond), s[len(s)-1].Round(time.Microsecond))
}

// Result prints one result line, "name: details: PASS" or "... FAIL",
// and remembers a failure.
func Result(name string, ok bool, format string, args ...any) {
	verdict := "PASS"
	if !ok {
		verdict = "FAIL"
		failed = append(failed, name)
	}
	fmt.Printf("%s: %s: %s\n", name, fmt.Sprintf(format, args...), verdict)
}

var (
	failed    []string
	exitHooks []func()
)

// OnExit registers f to run when Exit or Fatal ends the program, the last
// registered first.
func OnExit(f func()) { exitHooks = append(exitHooks, f) }

// Failed reports whether a result so far was a failure.
func Failed() bool { return len(failed) > 0 }

// Exit ends the program. The exit status is 0 if every result passed and
// 1 otherwise.
func Exit() {
	for i := len(exitHooks) - 1; i >= 0; i-- {
		exitHooks[i]()
	}
	exitHooks = nil
	if len(failed) > 0 {
		fmt.Printf("# failed: %v\n", failed)
		os.Exit(1)
	}
	fmt.Println("# all checks passed")
	os.Exit(0)
}

// Fatal prints a failure that stops the program.
func Fatal(name string, err error) {
	Result(name, false, "%v", err)
	Exit()
}
