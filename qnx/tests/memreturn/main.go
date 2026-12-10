// memreturn shows whether the Go runtime gives idle heap memory back to
// QNX and can take it again. QNX charges anonymous memory when it is
// mapped and does not overcommit, so a runtime that never returns memory
// keeps its peak heap for the life of the process.
//
// The program allocates and touches a block, drops it, asks the runtime to
// return free memory (debug.FreeOSMemory), and allocates again. After each
// step it prints the system's free memory and the runtime's view
// (HeapSys, HeapReleased). The free memory is st_size of /proc, the
// number that "pidin info" calls FreeMem.
//
// Usage: memreturn [megabytes]
package main

import (
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"syscall"
)

var sink []byte

func freeMB() int64 {
	var st syscall.Stat_t
	if err := syscall.Stat("/proc", &st); err != nil {
		fmt.Println("stat /proc:", err)
		os.Exit(1)
	}
	return st.Size >> 20
}

func main() {
	mb := 256
	if len(os.Args) > 1 {
		n, err := strconv.Atoi(os.Args[1])
		if err != nil || n < 1 {
			fmt.Println("usage: memreturn [megabytes]")
			os.Exit(2)
		}
		mb = n
	}
	// Collect only when asked, so that each step shows one cause.
	debug.SetGCPercent(-1)

	base := freeMB()
	prev := base
	step := func(what string) {
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		free := freeMB()
		fmt.Printf("%-44s free %5d MB (%+5d), HeapSys %4d MB, HeapReleased %4d MB\n",
			what+":", free, free-prev, m.HeapSys>>20, m.HeapReleased>>20)
		prev = free
	}
	touch := func() {
		sink = make([]byte, mb<<20)
		for i := 0; i < len(sink); i += 4096 {
			sink[i] = 1
		}
	}

	fmt.Printf("%s/%s, block of %d MB\n", runtime.GOOS, runtime.GOARCH, mb)
	step("start")
	touch()
	step("allocated and touched the block")
	sink = nil
	runtime.GC()
	step("dropped the block, runtime.GC")
	debug.FreeOSMemory()
	step("debug.FreeOSMemory")
	touch()
	step("allocated and touched the block again")
	sink = nil
	debug.FreeOSMemory()
	step("dropped it, debug.FreeOSMemory")

	fmt.Printf("free memory at the end compared with the start: %+d MB\n", freeMB()-base)
}
