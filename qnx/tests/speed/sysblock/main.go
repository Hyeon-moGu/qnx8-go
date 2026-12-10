// sysblock measures how quickly the scheduler gives the P of a goroutine
// that blocks in a system call to the other goroutines. The system calls
// measured do not go through the network poller. Such calls are those on
// regular files, pipes and devices opened without O_NONBLOCK, and message
// passing.
//
//   - block: N goroutines each call syscall.Read on the read end of a
//     pipe. The pipe is made with syscall.Pipe directly, so that the
//     descriptor stays blocking. The program reports the time from
//     starting the first goroutine until the last one has entered the
//     call. It also reports the time from the first of N one-byte writes
//     until the last reader has returned, and the number of threads the
//     process created. All readers share one pipe because QNX limits a
//     process to 1000 descriptors by default.
//   - latency: a goroutine starts another goroutine, which goes to the run
//     queue of the first goroutine's P. The first goroutine then blocks
//     immediately in syscall.Read. The program reports the time until the
//     other goroutine runs, over 20 samples. It measures once with the
//     other Ps idle and once with every other P kept busy by a CPU-bound
//     goroutine. In the busy case only the P of the blocked goroutine can
//     run the new one. The busy case is not measured when there are more
//     Ps than CPUs. Before sample k the goroutine spins for k*50 us, so
//     that the 20 samples start at evenly spread points of a 1 ms clock
//     tick instead of all just after one.
//   - call cost: one-byte writes to /dev/null, which give the cost of a
//     short call through the same entry point.
//
// "sysblock idle" instead reports the CPU time used in 30 s by the process
// doing nothing but receive from a ticker once a second.
package main

import (
	"fmt"
	"os"
	"runtime"
	"runtime/pprof"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

func pipe() (r, w int) {
	var p [2]int
	if err := syscall.Pipe(p[:]); err != nil {
		fmt.Println("pipe:", err)
		os.Exit(1)
	}
	return p[0], p[1]
}

func read1(fd int) {
	var b [1]byte
	for {
		n, err := syscall.Read(fd, b[:])
		if err == syscall.EINTR {
			continue
		}
		if n != 1 || err != nil {
			fmt.Println("read:", n, err)
			os.Exit(1)
		}
		return
	}
}

func write1(fd int) {
	for {
		n, err := syscall.Write(fd, []byte{1})
		if err == syscall.EINTR {
			continue
		}
		if n != 1 || err != nil {
			fmt.Println("write:", n, err)
			os.Exit(1)
		}
		return
	}
}

func block(n int) {
	r, w := pipe()
	defer syscall.Close(r)
	defer syscall.Close(w)

	entered := make([]time.Duration, n)
	returned := make([]time.Duration, n)
	var count atomic.Int32
	all := make(chan struct{})
	var wg sync.WaitGroup
	var release atomic.Int64 // nanoseconds since start

	threads := pprof.Lookup("threadcreate").Count()
	start := time.Now()
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			entered[i] = time.Since(start)
			if int(count.Add(1)) == n {
				close(all)
			}
			read1(r)
			returned[i] = time.Since(start) - time.Duration(release.Load())
		}()
	}
	<-all
	// The last reader recorded its time just before entering read. Give
	// it time to get there.
	time.Sleep(20 * time.Millisecond)
	threads = pprof.Lookup("threadcreate").Count() - threads

	release.Store(int64(time.Since(start)))
	for range n {
		write1(w)
	}
	writes := time.Since(start) - time.Duration(release.Load())
	wg.Wait()

	fmt.Printf("block N=%-4d  all in read after %s  all returned %s after the first write (writes took %s)  threads created %d\n",
		n, ms(slices.Max(entered)), ms(slices.Max(returned)), ms(writes), threads)
}

// ms formats d in milliseconds (plain ASCII, fixed width).
func ms(d time.Duration) string {
	return fmt.Sprintf("%10.3f ms", float64(d)/1e6)
}

func spin(stop *atomic.Bool) {
	for !stop.Load() {
	}
}

func latency(busy bool) {
	r, w := pipe()
	defer syscall.Close(r)
	defer syscall.Close(w)

	var stop atomic.Bool
	var spinners sync.WaitGroup
	what := "other Ps idle"
	if busy {
		what = "other Ps busy"
		for range runtime.GOMAXPROCS(0) - 1 {
			spinners.Go(func() { spin(&stop) })
		}
		time.Sleep(20 * time.Millisecond)
	}

	d := make([]time.Duration, 20)
	for k := range d {
		ran := make(chan time.Duration, 1)
		done := make(chan struct{})
		go func() {
			for s := time.Now(); time.Since(s) < time.Duration(k)*50*time.Microsecond; {
			}
			t0 := time.Now()
			go func() { ran <- time.Since(t0) }()
			read1(r)
			close(done)
		}()
		d[k] = <-ran
		write1(w)
		<-done
	}
	stop.Store(true)
	spinners.Wait()

	slices.Sort(d)
	var sum time.Duration
	for _, x := range d {
		sum += x
	}
	fmt.Printf("latency, %s, x%d: mean %s  median %s  smallest %s  largest %s\n",
		what, len(d), ms(sum/time.Duration(len(d))), ms(d[len(d)/2]), ms(d[0]), ms(d[len(d)-1]))
}

// callcost reports the cost of one short call through the blocking entry
// point, a one-byte write to /dev/null.
func callcost() {
	fd, err := syscall.Open("/dev/null", syscall.O_WRONLY, 0)
	if err != nil {
		fmt.Println("open /dev/null:", err)
		os.Exit(1)
	}
	defer syscall.Close(fd)
	const n = 20000
	t := time.Now()
	for range n {
		write1(fd)
	}
	fmt.Printf("write of 1 byte to /dev/null x%d: %.2f us per call\n", n, float64(time.Since(t))/n/1e3)
}

// idle reports the CPU time the process uses in 30 s while it does
// nothing but receive from a ticker once a second (sysblock idle).
func idle() {
	var before, after syscall.Rusage
	syscall.Getrusage(syscall.RUSAGE_SELF, &before)
	t := time.NewTicker(time.Second)
	for range 30 {
		<-t.C
	}
	t.Stop()
	syscall.Getrusage(syscall.RUSAGE_SELF, &after)
	cpu := func(r *syscall.Rusage) time.Duration {
		return time.Duration(r.Utime.Nano() + r.Stime.Nano())
	}
	fmt.Printf("idle for 30 s with a 1 s ticker: user+system CPU time %s\n", ms(cpu(&after)-cpu(&before)))
}

func main() {
	fmt.Printf("%s/%s, GOMAXPROCS %d, NumCPU %d\n", runtime.GOOS, runtime.GOARCH, runtime.GOMAXPROCS(0), runtime.NumCPU())
	if len(os.Args) > 1 && os.Args[1] == "idle" {
		idle()
		return
	}
	for _, n := range []int{10, 100, 1000} {
		block(n)
	}
	latency(false)
	if runtime.GOMAXPROCS(0) <= runtime.NumCPU() {
		latency(true)
	} else {
		// With more Ps than CPUs the spinning goroutines would compete
		// with the measured ones for the CPUs.
		fmt.Println("latency, other Ps busy: not measured (GOMAXPROCS > NumCPU)")
	}
	callcost()
}
