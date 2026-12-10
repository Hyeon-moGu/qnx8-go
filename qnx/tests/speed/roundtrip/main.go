// roundtrip measures a request and reply exchange between two goroutines
// of one process through the network poller. The request is 32 bytes and
// the reply is "+OK\r\n". It also measures the same exchange where the
// poller is not on both ends of it.
//
//	roundtrip [-n N] [-d DURATION] [-cpuprofile FILE] [-trace FILE] [mode]
//
// One end is the client, which times each round trip. The other end is
// the server, which reads a request and writes the reply. The modes are:
//
//   - goroutines: a TCP connection on 127.0.0.1, both ends goroutines. It
//     runs once with the default GOMAXPROCS and once with GOMAXPROCS=1.
//   - locked: the same, each goroutine locked to its OS thread.
//   - child: the server end in a child process that runs the same program.
//   - raw: no network poller. Each end is a goroutine locked to its thread
//     that uses blocking sockets of package syscall.
//   - pipe: two pipes (os.Pipe), one per direction, both ends goroutines.
//   - unix: a Unix stream socket, both ends goroutines.
//   - pairs1, pairs4, pairs16, pairs64: that many TCP connections at the
//     same time, each with two goroutines, for DURATION. The mode reports
//     round trips per second over all connections and the distribution of
//     the round trip time. A connection that makes no progress for 5 s is
//     reported as stuck with the goroutine stacks, and the program exits
//     with status 3. A missed wake-up shows this way.
//   - stream: a bulk transfer instead of round trips, in which the reader
//     almost always finds data. One goroutine writes 64 KB at a time to a
//     TCP connection for DURATION while another reads with a 64 KB buffer.
//     The mode reports MB per second and the CPU time per MB. It runs once
//     with the default GOMAXPROCS and once with GOMAXPROCS=1.
//   - idle: 16 TCP connections with a goroutine blocked in Read on each
//     end, for 30 s. The mode reports the CPU time the process used
//     meanwhile.
//
// The round-trip result lines end with the CPU time (user and system) that
// the process used per round trip. In child mode, that is the time of the
// parent alone.
//
// Without a mode, every mode except idle runs, each in a new process, and
// the command line of each run is printed before its result.
package main

import (
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"runtime/trace"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

var (
	nflag   = flag.Int("n", 10000, "round trips of the single-connection modes")
	dflag   = flag.Duration("d", 5*time.Second, "duration of the pairs modes")
	cpuprof = flag.String("cpuprofile", "", "write a CPU profile of the measured part to this file")
	trfile  = flag.String("trace", "", "write an execution trace of the measured part to this file")
	peer    = flag.String("peer", "", "internal: connect to this address and serve")
)

func check(err error) {
	if err != nil {
		fmt.Println("error:", err)
		os.Exit(1)
	}
}

var request = make([]byte, 32)

// serve answers each 32-byte request on c with "+OK\r\n" until c fails.
func serve(c io.ReadWriteCloser, lock bool) {
	if lock {
		runtime.LockOSThread()
	}
	defer c.Close()
	b := make([]byte, 32)
	rep := []byte("+OK\r\n")
	for {
		if _, err := io.ReadFull(c, b); err != nil {
			return
		}
		if _, err := c.Write(rep); err != nil {
			return
		}
	}
}

// client makes n round trips on w and r and returns the time of each.
func client(w io.Writer, r io.Reader, n int) []time.Duration {
	rep := make([]byte, 5)
	d := make([]time.Duration, n)
	for i := range d {
		t := time.Now()
		_, err := w.Write(request)
		check(err)
		_, err = io.ReadFull(r, rep)
		check(err)
		d[i] = time.Since(t)
	}
	return d
}

// cpuTime returns the user and system CPU time the process has used.
func cpuTime() time.Duration {
	var ru syscall.Rusage
	check(syscall.Getrusage(syscall.RUSAGE_SELF, &ru))
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}

// cpu is the CPU time the process used during the last measure.
var cpu time.Duration

// measure starts the profiler and the tracer if asked, runs f, and stops
// them. It sets cpu.
func measure(f func()) {
	c0 := cpuTime()
	defer func() { cpu = cpuTime() - c0 }()
	if *cpuprof != "" {
		pf, err := os.Create(*cpuprof)
		check(err)
		defer pf.Close()
		check(pprof.StartCPUProfile(pf))
		defer pprof.StopCPUProfile()
	}
	if *trfile != "" {
		tf, err := os.Create(*trfile)
		check(err)
		defer tf.Close()
		check(trace.Start(tf))
		defer trace.Stop()
	}
	f()
}

func us(d time.Duration) string {
	return fmt.Sprintf("%.1f us", float64(d)/1e3)
}

// report prints the total and the distribution of one connection's round trips.
func report(name string, d []time.Duration, total time.Duration) {
	s := slices.Clone(d)
	slices.Sort(s)
	fmt.Printf("%-10s GOMAXPROCS %d: %d round trips in %.3f s, %.1f us each; median %s, 90th %s, 99th %s, longest %s; CPU %s per round trip\n",
		name, runtime.GOMAXPROCS(0), len(d), total.Seconds(), float64(total)/float64(len(d))/1e3,
		us(s[len(s)/2]), us(s[len(s)*9/10]), us(s[len(s)*99/100]), us(s[len(s)-1]), us(cpu/time.Duration(len(d))))
}

func tcpPair() (net.Conn, net.Conn) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	check(err)
	defer ln.Close()
	c, err := net.Dial("tcp", ln.Addr().String())
	check(err)
	s, err := ln.Accept()
	check(err)
	return c, s
}

// pollerMode runs the single-connection modes in which both ends use the
// network poller.
func pollerMode(mode string) {
	var c, s io.ReadWriteCloser
	var cr io.Reader // the client reads here (the reply pipe in pipe mode)
	lock := mode == "locked"
	switch mode {
	case "goroutines", "locked":
		c, s = tcpPair()
	case "unix":
		path := filepath.Join(os.TempDir(), fmt.Sprintf("roundtrip.%d.sock", os.Getpid()))
		os.Remove(path)
		ln, err := net.Listen("unix", path)
		check(err)
		c, err = net.Dial("unix", path)
		check(err)
		s, err = ln.Accept()
		check(err)
		ln.Close()
		os.Remove(path)
	case "pipe":
		reqR, reqW, err := os.Pipe()
		check(err)
		repR, repW, err := os.Pipe()
		check(err)
		c = struct {
			io.Reader
			io.Writer
			io.Closer
		}{repR, reqW, reqW}
		s = struct {
			io.Reader
			io.Writer
			io.Closer
		}{reqR, repW, repW}
		defer reqR.Close()
		defer repR.Close()
	}
	cr = c
	done := make(chan struct{})
	go func() {
		serve(s, lock)
		close(done)
	}()
	if lock {
		runtime.LockOSThread()
	}
	var d []time.Duration
	var total time.Duration
	measure(func() {
		t := time.Now()
		d = client(c, cr, *nflag)
		total = time.Since(t)
	})
	c.Close()
	<-done
	report(mode, d, total)
}

func childMode() {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	check(err)
	cmd := exec.Command(os.Args[0], "-peer", ln.Addr().String())
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	check(cmd.Start())
	s, err := ln.Accept()
	check(err)
	ln.Close()
	var d []time.Duration
	var total time.Duration
	measure(func() {
		t := time.Now()
		d = client(s, s, *nflag)
		total = time.Since(t)
	})
	s.Close()
	cmd.Wait()
	report("child", d, total)
}

// rawMode is the exchange without the network poller. It uses blocking
// sockets made with package syscall. Each end is a goroutine locked to its
// OS thread that blocks in read(2).
func rawMode() {
	ls, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	check(err)
	check(syscall.Bind(ls, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}))
	check(syscall.Listen(ls, 1))
	sa, err := syscall.Getsockname(ls)
	check(err)
	cs, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	check(err)
	check(syscall.Connect(cs, sa))
	ss, _, err := syscall.Accept(ls)
	check(err)
	syscall.Close(ls)
	for _, fd := range []int{cs, ss} {
		check(syscall.SetsockoptInt(fd, syscall.IPPROTO_TCP, syscall.TCP_NODELAY, 1))
	}
	done := make(chan struct{})
	go func() {
		serve(rawConn(ss), true)
		close(done)
	}()
	runtime.LockOSThread()
	var d []time.Duration
	var total time.Duration
	measure(func() {
		t := time.Now()
		d = client(rawConn(cs), rawConn(cs), *nflag)
		total = time.Since(t)
	})
	syscall.Close(cs)
	<-done
	report("raw", d, total)
}

// rawConn is a blocking socket used through package syscall.
type rawConn int

func (fd rawConn) Read(b []byte) (int, error) {
	for {
		n, err := syscall.Read(int(fd), b)
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return 0, err
		}
		if n == 0 {
			return 0, io.EOF
		}
		return n, nil
	}
}

func (fd rawConn) Write(b []byte) (int, error) {
	done := 0
	for done < len(b) {
		n, err := syscall.Write(int(fd), b[done:])
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return done, err
		}
		done += n
	}
	return done, nil
}

func (fd rawConn) Close() error { return syscall.Close(int(fd)) }

// pairsMode runs n connections at the same time for *dflag and watches
// that every one of them makes progress.
func pairsMode(n int) {
	const stuckAfter = 5 * time.Second
	type pair struct {
		c, s     net.Conn
		count    atomic.Int64
		lat      []time.Duration
		lastSeen int64
		lastTime time.Time
	}
	pairs := make([]*pair, n)
	for i := range pairs {
		c, s := tcpPair()
		pairs[i] = &pair{c: c, s: s, lat: make([]time.Duration, 0, 1<<16)}
	}
	var stop atomic.Bool
	var wg sync.WaitGroup
	for _, p := range pairs {
		go serve(p.s, false)
	}
	var total time.Duration
	measure(func() {
		start := time.Now()
		for _, p := range pairs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				rep := make([]byte, 5)
				for !stop.Load() {
					t := time.Now()
					_, err := p.c.Write(request)
					check(err)
					_, err = io.ReadFull(p.c, rep)
					check(err)
					p.lat = append(p.lat, time.Since(t))
					p.count.Add(1)
				}
			}()
		}
		// Watch for a connection that stops making progress.
		tick := time.NewTicker(250 * time.Millisecond)
		end := start.Add(*dflag)
		for now := range tick.C {
			for i, p := range pairs {
				c := p.count.Load()
				if c != p.lastSeen || p.lastTime.IsZero() {
					p.lastSeen, p.lastTime = c, now
					continue
				}
				if now.Sub(p.lastTime) >= stuckAfter {
					fmt.Printf("STUCK: connection %d of %d made no round trip for %v (after %d round trips, %.1f s into the run)\n",
						i, n, now.Sub(p.lastTime).Round(time.Millisecond), c, now.Sub(start).Seconds())
					buf := make([]byte, 1<<22)
					buf = buf[:runtime.Stack(buf, true)]
					os.Stdout.Write(buf)
					os.Exit(3)
				}
			}
			if now.After(end) {
				break
			}
		}
		tick.Stop()
		stop.Store(true)
		wg.Wait()
		total = time.Since(start)
	})
	var all []time.Duration
	slowest := int64(-1)
	for _, p := range pairs {
		all = append(all, p.lat...)
		if c := p.count.Load(); slowest < 0 || c < slowest {
			slowest = c
		}
		p.c.Close()
	}
	slices.Sort(all)
	fmt.Printf("pairs %-4d GOMAXPROCS %d: %d round trips in %.3f s, %.0f per second; median %s, 90th %s, 99th %s, longest %s; fewest on one connection %d; CPU %s per round trip\n",
		n, runtime.GOMAXPROCS(0), len(all), total.Seconds(), float64(len(all))/total.Seconds(),
		us(all[len(all)/2]), us(all[len(all)*9/10]), us(all[len(all)*99/100]), us(all[len(all)-1]), slowest,
		us(cpu/time.Duration(len(all))))
}

// idleMode reports the CPU time used in 30 s by a process whose
// goroutines all wait in Read on idle TCP connections.
func idleMode() {
	var conns []net.Conn
	for range 16 {
		c, s := tcpPair()
		conns = append(conns, c, s)
	}
	for _, c := range conns {
		go func() {
			var b [1]byte
			c.Read(b[:])
		}()
	}
	time.Sleep(100 * time.Millisecond)
	var before, after syscall.Rusage
	check(syscall.Getrusage(syscall.RUSAGE_SELF, &before))
	time.Sleep(30 * time.Second)
	check(syscall.Getrusage(syscall.RUSAGE_SELF, &after))
	cpu := func(r *syscall.Rusage) time.Duration {
		return time.Duration(r.Utime.Nano() + r.Stime.Nano())
	}
	fmt.Printf("idle       GOMAXPROCS %d: 32 goroutines in Read on 16 idle connections for 30 s: user+system CPU time %.3f ms\n",
		runtime.GOMAXPROCS(0), float64(cpu(&after)-cpu(&before))/1e6)
	for _, c := range conns {
		c.Close()
	}
}

// streamMode measures a bulk transfer, where the reader almost always
// finds data. One goroutine writes 64 KB at a time to a TCP connection on
// 127.0.0.1 for *dflag while another reads it with a 64 KB buffer.
func streamMode() {
	c, s := tcpPair()
	var stop atomic.Bool
	go func() {
		b := make([]byte, 64<<10)
		for !stop.Load() {
			if _, err := c.Write(b); err != nil {
				break
			}
		}
		c.Close()
	}()
	b := make([]byte, 64<<10)
	var bytes, reads int64
	var total time.Duration
	measure(func() {
		start := time.Now()
		for time.Since(start) < *dflag {
			n, err := s.Read(b)
			check(err)
			bytes += int64(n)
			reads++
		}
		total = time.Since(start)
	})
	stop.Store(true)
	io.Copy(io.Discard, s)
	s.Close()
	mb := float64(bytes) / (1 << 20)
	fmt.Printf("stream     GOMAXPROCS %d: %.0f MB in %.3f s, %.1f MB/s, %d reads of %.0f bytes on average; CPU %s per MB\n",
		runtime.GOMAXPROCS(0), mb, total.Seconds(), mb/total.Seconds(), reads, float64(bytes)/float64(reads),
		us(time.Duration(float64(cpu)/mb)))
}

// all runs every mode in a new process of this program.
func all() {
	type run struct {
		env  string
		args []string
	}
	n := strconv.Itoa(*nflag)
	runs := []run{
		{"", []string{"-n", n, "goroutines"}},
		{"GOMAXPROCS=1", []string{"-n", n, "goroutines"}},
		{"", []string{"-n", n, "locked"}},
		{"", []string{"-n", n, "child"}},
		{"", []string{"-n", n, "raw"}},
		{"", []string{"-n", n, "pipe"}},
		{"", []string{"-n", n, "unix"}},
	}
	for _, p := range []string{"1", "4", "16", "64"} {
		runs = append(runs, run{"", []string{"-d", dflag.String(), "pairs" + p}})
	}
	runs = append(runs,
		run{"", []string{"-d", dflag.String(), "stream"}},
		run{"GOMAXPROCS=1", []string{"-d", dflag.String(), "stream"}})
	failed := false
	for _, r := range runs {
		cmd := exec.Command(os.Args[0], r.args...)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		cmd.Env = os.Environ()
		if r.env != "" {
			cmd.Env = append(cmd.Env, r.env)
		}
		fmt.Printf("$ %s\n", strings.TrimSpace(r.env+" "+filepath.Base(os.Args[0])+" "+strings.Join(r.args, " ")))
		if err := cmd.Run(); err != nil {
			fmt.Println("error:", err)
			failed = true
		}
	}
	if failed {
		os.Exit(1)
	}
}

func main() {
	flag.Parse()
	if *peer != "" {
		c, err := net.Dial("tcp", *peer)
		check(err)
		serve(c, false)
		return
	}
	switch mode := flag.Arg(0); mode {
	case "":
		all()
	case "goroutines", "locked", "pipe", "unix":
		pollerMode(mode)
	case "child":
		childMode()
	case "raw":
		rawMode()
	case "idle":
		idleMode()
	case "stream":
		streamMode()
	default:
		n, err := strconv.Atoi(strings.TrimPrefix(mode, "pairs"))
		if !strings.HasPrefix(mode, "pairs") || err != nil || n < 1 {
			fmt.Println("unknown mode", mode)
			os.Exit(2)
		}
		pairsMode(n)
	}
}
