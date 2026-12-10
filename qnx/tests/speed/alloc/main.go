// alloc measures what heap growth and heap reuse cost on QNX, where taking
// memory from the system and giving it back are explicit mmap calls.
//
//   - grow: allocate small objects until 256 MB are live, starting from an
//     empty heap. Every span comes from memory the runtime has not used
//     yet.
//   - churn: allocate and drop 64 MB of small objects 20 times with the
//     garbage collector running normally. Spans are reused.
//   - release: debug.FreeOSMemory after dropping everything, then grow
//     again. Every span comes from memory that was returned to the system.
package main

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"time"
)

type obj struct {
	next *obj
	pad  [56]byte
}

func fill(bytes int) *obj {
	var head *obj
	for n := bytes / 64; n > 0; n-- {
		head = &obj{next: head}
	}
	return head
}

var keep *obj

func main() {
	fmt.Printf("%s/%s, GOMAXPROCS %d\n", runtime.GOOS, runtime.GOARCH, runtime.GOMAXPROCS(0))

	t := time.Now()
	keep = fill(256 << 20)
	fmt.Printf("grow to 256 MB of 64-byte objects:        %v\n", time.Since(t).Round(time.Millisecond))

	keep = nil
	runtime.GC()
	t = time.Now()
	for i := 0; i < 20; i++ {
		keep = fill(64 << 20)
		keep = nil
	}
	fmt.Printf("churn, 20 x 64 MB allocated and dropped:  %v\n", time.Since(t).Round(time.Millisecond))

	runtime.GC()
	t = time.Now()
	debug.FreeOSMemory()
	fmt.Printf("debug.FreeOSMemory:                       %v\n", time.Since(t).Round(time.Millisecond))

	t = time.Now()
	keep = fill(256 << 20)
	fmt.Printf("grow to 256 MB again after the release:   %v\n", time.Since(t).Round(time.Millisecond))

	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	fmt.Printf("garbage collections: %d\n", m.NumGC)
}
