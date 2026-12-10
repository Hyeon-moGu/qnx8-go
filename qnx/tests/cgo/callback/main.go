// Command callback checks calls from C into Go on QNX. C calls exported Go
// functions on the thread it runs on. The checks cover:
//   - callbacks with and without allocation and garbage collection
//   - Go and C frames nested in turn
//   - a goroutine stack that grows during a callback
//   - strings passed both ways
//   - callbacks from several goroutines at the same time
//
// It prints one line per check and exits with status 1 if any check
// failed.
package main

/*
#include <stdlib.h>

long sumvia(int n);
long allocvia(int n, int gcEvery);
long fact(int n);
unsigned long cthread(void);
int samethread(void);
long deep(int n);
int greet(const char *s);
*/
import "C"

import (
	"fmt"
	"os"
	"runtime"
	"sync"
	"unsafe"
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

//export goAdd
func goAdd(a, b C.int) C.int { return a + b }

// kept holds memory allocated in callbacks, so that the collections run
// in later callbacks have live objects from earlier ones to scan.
var (
	keptMu sync.Mutex
	kept   [][]int
)

//export goAlloc
func goAlloc(i, gcEvery C.int) C.long {
	s := make([]int, 1000+int(i)%100)
	for j := range s {
		s[j] = int(i) + j
	}
	m := map[int]string{int(i): fmt.Sprint(i)}
	keptMu.Lock()
	kept = append(kept, s)
	keptMu.Unlock()
	if gcEvery > 0 && int(i)%int(gcEvery) == 0 {
		runtime.GC()
	}
	if m[int(i)] != fmt.Sprint(i) {
		return -1
	}
	return C.long(s[len(s)-1])
}

//export goFact
func goFact(n C.int) C.long { return C.fact(n) }

//export goThread
func goThread() C.ulong { return C.cthread() }

//export goDeep
func goDeep(n C.int) C.long { return recurse(int(n)) }

//go:noinline
func recurse(n int) C.long {
	var pad [32]int64
	pad[n%32] = int64(n)
	if n == 0 {
		return 0
	}
	return C.long(pad[n%32]) + recurse(n-1)
}

//export goGreet
func goGreet(s *C.char) *C.char { return C.CString("hello, " + C.GoString(s)) }

// allocWant is the sum allocvia(n, ...) returns.
func allocWant(n int) C.long {
	var w C.long
	for i := 0; i < n; i++ {
		w += C.long(i + 1000 + i%100 - 1)
	}
	return w
}

func main() {
	fmt.Printf("callback: %s/%s %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())

	const n = 10000
	s := C.sumvia(n)
	check("C calls Go, no allocation", s == n*(n+1)/2, "sum of %d callbacks = %d", n, s)

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	gc0 := ms.NumGC
	s = C.allocvia(100, 10)
	runtime.ReadMemStats(&ms)
	check("C calls Go, Go allocates and collects in the callback", s == allocWant(100) && ms.NumGC >= gc0+10,
		"sum %d (want %d), %d collections", s, allocWant(100), ms.NumGC-gc0)
	ok := len(kept) == 100
	for i, k := range kept {
		if len(k) != 1000+i%100 || k[0] != i || k[len(k)-1] != i+len(k)-1 {
			ok = false
		}
	}
	check("memory allocated in callbacks survives the collections", ok, "%d slices intact", len(kept))

	f := C.fact(20)
	check("Go and C frames nested 20 deep", f == 2432902008176640000, "fact(20) = %d", f)

	check("the callback runs on the C caller's thread", C.samethread() == 1, "goThread() == pthread_self()")

	d := C.deep(20000)
	check("the goroutine stack grows during a callback", d == 20000*20001/2, "goDeep(20000) = %d", d)

	cs := C.CString("QNX")
	check("strings from C to Go and back", C.greet(cs) == 1, `greet("QNX")`)
	C.free(unsafe.Pointer(cs))

	// Callbacks with allocation and collection from several goroutines,
	// each in a C call on a separate thread.
	kept = nil
	const workers, calls = 8, 50
	results := make([]C.long, workers)
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[w] = C.allocvia(calls, 10)
		}()
	}
	wg.Wait()
	ok = len(kept) == workers*calls
	for _, r := range results {
		if r != allocWant(calls) {
			ok = false
		}
	}
	check("callbacks from 8 goroutines at once, with collections", ok, "results %v, %d slices kept", results, len(kept))

	if failed {
		os.Exit(1)
	}
}
