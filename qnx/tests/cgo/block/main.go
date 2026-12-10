// Command block checks goroutines in blocking and concurrent C calls on
// QNX. It runs with GOMAXPROCS=1, so every check depends on the runtime
// handing the P over. The checks are:
//   - one goroutine blocked in read(2) on a pipe in C while others run and
//     the garbage collector completes
//   - one goroutine sleeping in C while a ticker keeps firing
//   - many goroutines in C calls at the same time, for which the runtime
//     starts threads through runtime/cgo
//   - C code that uses 128 KB of stack on those threads
//
// It prints one line per check and exits with status 1 if any check
// failed.
package main

/*
#include <pthread.h>
#include <string.h>
#include <time.h>
#include <unistd.h>

// blockread reads one byte from fd and returns it, or -1.
static int blockread(int fd) {
	unsigned char c;
	return read(fd, &c, 1) == 1 ? c : -1;
}

// csleep sleeps for ms milliseconds.
static int csleep(int ms) {
	struct timespec ts;
	ts.tv_sec = ms / 1000;
	ts.tv_nsec = (long)(ms % 1000) * 1000000;
	return nanosleep(&ts, NULL);
}

static pthread_mutex_t mu = PTHREAD_MUTEX_INITIALIZER;
static pthread_cond_t cv = PTHREAD_COND_INITIALIZER;
static int arrived;

// rendezvous waits until n callers are in it at the same time, or for at
// most 10 s. It returns the calling thread's ID if all n arrived, else 0.
static unsigned long rendezvous(int n) {
	struct timespec deadline;
	int all;

	clock_gettime(CLOCK_REALTIME, &deadline);
	deadline.tv_sec += 10;
	pthread_mutex_lock(&mu);
	if (++arrived >= n)
		pthread_cond_broadcast(&cv);
	while (arrived < n)
		if (pthread_cond_timedwait(&cv, &mu, &deadline) != 0)
			break;
	all = arrived >= n;
	pthread_mutex_unlock(&mu);
	return all ? (unsigned long)pthread_self() : 0;
}

static int inc(int x) { return x + 1; }

// bigstack fills n bytes of its stack frame and returns their sum.
static long bigstack(int n) {
	volatile char buf[n];
	long s = 0;
	int i;
	memset((char *)buf, 1, n);
	for (i = 0; i < n; i++)
		s += buf[i];
	return s;
}

// defaultstack returns the stack size of a thread created with default
// attributes, which runtime/cgo uses.
static long defaultstack(void) {
	pthread_attr_t attr;
	size_t size = 0;
	pthread_attr_init(&attr);
	pthread_attr_getstacksize(&attr, &size);
	pthread_attr_destroy(&attr);
	return (long)size;
}
*/
import "C"

import (
	"fmt"
	"os"
	"runtime"
	"runtime/pprof"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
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
	fmt.Printf("block: %s/%s %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())
	runtime.GOMAXPROCS(1)
	threads := pprof.Lookup("threadcreate")
	threads0 := threads.Count()

	// A goroutine blocked in read(2) in C.
	var p [2]int
	if err := syscall.Pipe(p[:]); err != nil {
		check("pipe", false, "%v", err)
		os.Exit(1)
	}
	var done atomic.Bool
	got := make(chan C.int)
	go func() {
		r := C.blockread(C.int(p[0]))
		done.Store(true)
		got <- r
	}()
	time.Sleep(50 * time.Millisecond)
	var count atomic.Int64
	stop := make(chan bool)
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
				count.Add(1)
				runtime.Gosched()
			}
		}
	}()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	gc0 := ms.NumGC
	for range 3 {
		runtime.GC()
	}
	time.Sleep(100 * time.Millisecond)
	runtime.ReadMemStats(&ms)
	blocked := !done.Load()
	n := count.Load()
	close(stop)
	check("other goroutines run while one is blocked in read(2) in C", blocked && n > 1000, "still blocked %v, %d loops of another goroutine", blocked, n)
	check("the garbage collector completes while a goroutine is in C", blocked && ms.NumGC >= gc0+3, "%d collections", ms.NumGC-gc0)
	syscall.Write(p[1], []byte{42})
	select {
	case r := <-got:
		check("the C read returns when data arrives", r == 42, "read %d", r)
	case <-time.After(10 * time.Second):
		check("the C read returns when data arrives", false, "no return after 10 s")
	}

	// A goroutine sleeping in C while a ticker fires.
	start := time.Now()
	slept := make(chan bool)
	go func() {
		C.csleep(300)
		slept <- true
	}()
	tick := time.NewTicker(10 * time.Millisecond)
	ticks := 0
loop:
	for {
		select {
		case <-tick.C:
			ticks++
		case <-slept:
			break loop
		}
	}
	tick.Stop()
	el := time.Since(start)
	check("a ticker fires while a goroutine sleeps 300 ms in C", ticks >= 10 && el >= 300*time.Millisecond, "%d ticks in %v", ticks, el.Round(time.Millisecond))

	// Many goroutines blocked in C at the same time. Each needs a separate
	// thread, which the runtime starts through runtime/cgo.
	const workers = 32
	ids := make([]C.ulong, workers)
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ids[w] = C.rendezvous(workers)
		}()
	}
	wg.Wait()
	distinct := map[C.ulong]bool{}
	for _, id := range ids {
		if id != 0 {
			distinct[id] = true
		}
	}
	created := threads.Count() - threads0
	check("32 goroutines blocked in C at the same time, each on its own thread", len(distinct) == workers,
		"%d distinct threads met in C; the runtime has started %d threads since main began", len(distinct), created)

	// Many goroutines calling a short C function at the same time.
	const shortWorkers, shortCalls = 100, 10000
	var wrong atomic.Int64
	calls0 := runtime.NumCgoCall()
	for range shortWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < shortCalls; i++ {
				if C.inc(C.int(i)) != C.int(i+1) {
					wrong.Add(1)
				}
			}
		}()
	}
	wg.Wait()
	nc := runtime.NumCgoCall() - calls0
	check("100 goroutines x 10000 short C calls", wrong.Load() == 0 && nc >= shortWorkers*shortCalls, "%d calls, %d wrong results", nc, wrong.Load())

	// C code with large stack frames, on the main thread and on threads
	// started for goroutines.
	ds := C.defaultstack()
	const frame = 128 << 10
	ok := C.bigstack(frame) == frame
	var bad atomic.Int64
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			runtime.LockOSThread()
			if C.bigstack(frame) != frame {
				bad.Add(1)
			}
		}()
	}
	wg.Wait()
	check("C code uses 128 KB of stack", ok && bad.Load() == 0, "main thread and 16 locked threads; default thread stack %d bytes", ds)

	if failed {
		os.Exit(1)
	}
}
