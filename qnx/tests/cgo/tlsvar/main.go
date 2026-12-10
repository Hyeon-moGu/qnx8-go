// Command tlsvar checks C thread-local variables next to the Go runtime's
// thread-local slot for g on QNX. The C objects (tls1.c, tls2.c) define
// initialized and zero __thread variables, one aligned to 64 bytes.
//
// The program reads its ELF file to find where the C linker put these
// variables and runtime.tlsg (amd64) or runtime.tls_g (arm64). It checks
// that those offsets from the thread pointer are the ones the C code
// sees, and that g's slot overlaps none of them. Then it runs goroutines
// locked to threads. Each goroutine does the following:
//   - checks the initial values in its thread
//   - writes its own values
//   - does allocation, scheduling and collections in Go
//   - checks that its values and the word in g's slot are unchanged
//
// It prints one line per check and exits with status 1 if any check
// failed.
package main

/*
#include "tls.h"
*/
import "C"

import (
	"debug/elf"
	"fmt"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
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

func alignUp(n, a uint64) uint64 {
	if a == 0 {
		return n
	}
	return (n + a - 1) &^ (a - 1)
}

func main() {
	fmt.Printf("tlsvar: %s/%s %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())

	exe, err := os.Executable()
	if err != nil {
		check("os.Executable", false, "%v", err)
		os.Exit(1)
	}
	f, err := elf.Open(exe)
	if err != nil {
		check("open own ELF file", false, "%v", err)
		os.Exit(1)
	}
	var tls *elf.Prog
	for _, p := range f.Progs {
		if p.Type == elf.PT_TLS {
			tls = p
		}
	}
	syms, err := f.Symbols()
	if tls == nil || err != nil {
		check("PT_TLS and symbol table", false, "PT_TLS %v, symbols: %v", tls != nil, err)
		os.Exit(1)
	}
	type tsym struct{ value, size uint64 }
	tsyms := map[string]tsym{}
	for _, s := range syms {
		if elf.ST_TYPE(s.Info) == elf.STT_TLS {
			tsyms[s.Name] = tsym{s.Value, s.Size}
		}
	}
	// The offset from the thread pointer of a TLS symbol of the
	// executable, from its offset in the TLS segment.
	tpoff := func(v uint64) int64 {
		if runtime.GOARCH == "amd64" {
			// In TLS variant II, the block ends at the thread pointer.
			return int64(v) - int64(alignUp(tls.Memsz, tls.Align))
		}
		// In TLS variant I, a 16-byte TCB comes first, then the aligned
		// block.
		return int64(alignUp(16, tls.Align) + v)
	}

	var co C.struct_tv_offsets
	C.tv_offsets(&co)
	cvars := []struct {
		name string
		c    C.intptr_t
	}{
		{"tv_init", co.tv_init}, {"tv_zero", co.tv_zero}, {"tv_big", co.tv_big},
		{"tv_seen", co.tv_seen}, {"tv2_init", co.tv2_init}, {"tv2_zero", co.tv2_zero},
	}
	ok := true
	layout := ""
	for _, v := range cvars {
		s, found := tsyms[v.name]
		if !found || tpoff(s.value) != int64(v.c) {
			ok = false
		}
		layout += fmt.Sprintf(" %s %d", v.name, int64(v.c))
	}
	check("the C variables are where the ELF file says", ok,
		"PT_TLS memsz %d align %d; offsets from the thread pointer:%s", tls.Memsz, tls.Align, layout)

	gname := "runtime.tlsg"
	if runtime.GOARCH == "arm64" {
		gname = "runtime.tls_g"
	}
	gs, found := tsyms[gname]
	goff := tpoff(gs.value)
	ok = found && gs.size == 8
	for _, v := range cvars {
		s := tsyms[v.name]
		lo := tpoff(s.value)
		if goff < lo+int64(s.size) && lo < goff+8 {
			ok = false
		}
	}
	check("g's slot overlaps no C variable", ok, "%s at %d from the thread pointer", gname, goff)
	if failed {
		os.Exit(1)
	}

	// The main goroutine keeps its thread, so that no worker below runs
	// on a thread where C has already written its variables. The
	// workers are locked to threads and run in two waves. A goroutine
	// that exits locked ends its thread, so the second wave runs on new
	// threads.
	runtime.LockOSThread()
	const workers, rounds = 8, 20
	var firstCalls, firstOK, badValues, badSlot atomic.Int64
	slots := make([]uintptr, 2*workers)
	if C.tv_first() == 1 {
		firstOK.Add(1)
	}
	firstCalls.Add(1)
	for wave := range 2 {
		var wg sync.WaitGroup
		for w := range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				runtime.LockOSThread()
				id := C.long(1 + wave*workers + w)
				firstCalls.Add(1)
				if C.tv_first() == 1 {
					firstOK.Add(1)
				}
				C.tv_write(id * 0x10101)
				slot := uintptr(C.tv_slot(C.intptr_t(goff)))
				slots[wave*workers+w] = slot
				var keep [][]byte
				for r := range rounds {
					keep = append(keep, make([]byte, 1<<14))
					runtime.Gosched()
					time.Sleep(time.Millisecond)
					if r%5 == 0 {
						runtime.GC()
					}
					if C.tv_check(id*0x10101) != 1 {
						badValues.Add(1)
					}
					if uintptr(C.tv_slot(C.intptr_t(goff))) != slot {
						badSlot.Add(1)
					}
				}
				_ = keep
			}()
		}
		wg.Wait()
	}
	check("every thread starts with the initial values and zeros", firstOK.Load() == firstCalls.Load(),
		"%d of %d threads (the main goroutine's and %d new ones)", firstOK.Load(), firstCalls.Load(), 2*workers)
	check("each thread keeps its own values while others write theirs and Go runs", badValues.Load() == 0,
		"%d threads x %d rounds, %d wrong", 2*workers, rounds, badValues.Load())
	distinct := map[uintptr]bool{}
	ok = badSlot.Load() == 0
	for _, s := range slots {
		if s == 0 || s%8 != 0 {
			ok = false
		}
		distinct[s] = true
	}
	check("g's slot holds one stable pointer per thread", ok && len(distinct) == len(slots),
		"%d changes, %d distinct values in %d threads", badSlot.Load(), len(distinct), len(slots))

	if failed {
		os.Exit(1)
	}
}
