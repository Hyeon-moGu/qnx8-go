// Package main is a Go library for C programs on QNX. It is built with
// -buildmode=c-archive, and with -buildmode=c-shared where that mode is
// supported. The build writes the library and a header with the
// declarations of the exported functions. The C programs next to this
// directory call them.
//
// The exported functions cover:
//   - arguments and results of the usual C types, also two results
//   - strings passed both ways
//   - a C function pointer that Go calls back
//   - work that allocates and collects garbage, for calls from several C
//     threads at the same time
//   - os.Args and the environment as Go sees them
//   - package net: a TCP connection over the loopback interface
//   - the signals of the runtime: a nil dereference that becomes a Go
//     panic, CPU profiling with SIGPROF, and a collection that needs the
//     preemption signal
//   - a panic that nothing recovers
package main

/*
#include <stddef.h>
#include <stdint.h>

typedef int (*golib_intfn)(int);
*/
import "C"

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"io"
	"net"
	"os"
	"runtime"
	"runtime/pprof"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

func main() {}

//export GoAddInt
func GoAddInt(a, b C.int) C.int { return a + b }

//export GoAddChar
func GoAddChar(a C.schar, b C.uchar) C.short { return C.short(a) + C.short(b) }

//export GoMulLong
func GoMulLong(a C.long, b C.ulong) C.longlong { return C.longlong(a) * C.longlong(b) }

//export GoAddUint64
func GoAddUint64(a C.uint64_t, b C.uint32_t) C.uint64_t { return a + C.uint64_t(b) }

//export GoHalfFloat
func GoHalfFloat(a C.float) C.float { return a / 2 }

//export GoMulDouble
func GoMulDouble(a, b C.double) C.double { return a * b }

// GoDivMod has two results. C receives them as a struct.
//
//export GoDivMod
func GoDivMod(a, b C.long) (C.long, C.long) { return a / b, a % b }

// GoMany takes more arguments than there are argument registers.
//
//export GoMany
func GoMany(a C.int, b C.long, c C.double, d C.int, e C.long, f C.double, g C.int, h C.long, i C.double, j C.int) C.double {
	return C.double(a) + C.double(b) + c + C.double(d) + C.double(e) + f + C.double(g) + C.double(h) + i + C.double(j)
}

//export GoStrLen
func GoStrLen(s *C.char) C.size_t { return C.size_t(len(C.GoString(s))) }

// GoUpper returns a new C string. The caller frees it.
//
//export GoUpper
func GoUpper(s *C.char) *C.char { return C.CString(strings.ToUpper(C.GoString(s))) }

// GoFill writes n bytes of value b at p, memory that C owns.
//
//export GoFill
func GoFill(p unsafe.Pointer, n C.size_t, b C.uchar) {
	buf := unsafe.Slice((*byte)(p), int(n))
	for i := range buf {
		buf[i] = byte(b)
	}
}

// GoSumCallback calls the C function f for 1..n and returns the sum of
// its results. f may call Go again.
//
//export GoSumCallback
func GoSumCallback(f C.golib_intfn, n C.int) C.long {
	var sum C.long
	for i := C.int(1); i <= n; i++ {
		sum += C.long(callIntfn(f, i))
	}
	return sum
}

//export GoArgc
func GoArgc() C.int { return C.int(len(os.Args)) }

// GoArg returns os.Args[i] as a new C string, or NULL.
//
//export GoArg
func GoArg(i C.int) *C.char {
	if i < 0 || int(i) >= len(os.Args) {
		return nil
	}
	return C.CString(os.Args[i])
}

// GoGetenv returns the value of the environment variable as a new C
// string, or NULL if Go does not see the variable.
//
//export GoGetenv
func GoGetenv(name *C.char) *C.char {
	v, ok := os.LookupEnv(C.GoString(name))
	if !ok {
		return nil
	}
	return C.CString(v)
}

// GoEcho sends msg over a TCP connection on the loopback interface to a
// goroutine that sends it back, and returns what came back as a new C
// string. It returns NULL on any error. A program that links a Go
// library that uses package net is linked with -lsocket.
//
//export GoEcho
func GoEcho(msg *C.char) *C.char {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		io.Copy(c, c)
	}()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		return nil
	}
	defer c.Close()
	out := []byte(C.GoString(msg))
	if _, err := c.Write(out); err != nil {
		return nil
	}
	in := make([]byte, len(out))
	if _, err := io.ReadFull(c, in); err != nil {
		return nil
	}
	return C.CString(string(in))
}

// kept holds memory allocated by GoWork, so that the collections have
// live objects of earlier calls to scan.
var (
	keptMu sync.Mutex
	kept   [][]byte
)

// GoWork allocates in a loop and returns the sum of 1..n computed from
// the allocated objects. Every 64th call asks for a collection, and
// each call also hands part of the work to a goroutine.
//
//export GoWork
func GoWork(id, n C.int) C.long {
	parts := make([]*int64, 0, int(n))
	for i := 1; i <= int(n); i++ {
		v := new(int64)
		*v = int64(i)
		parts = append(parts, v)
	}
	b := make([]byte, 512+int(id))
	keptMu.Lock()
	kept = append(kept, b)
	if len(kept) > 256 {
		kept = kept[128:]
	}
	keptMu.Unlock()
	if workCalls.Add(1)%64 == 0 {
		runtime.GC()
	}
	half := len(parts) / 2
	ch := make(chan int64)
	go func() {
		var s int64
		for _, p := range parts[:half] {
			s += *p
		}
		ch <- s
	}()
	var sum int64
	for _, p := range parts[half:] {
		sum += *p
	}
	sum += <-ch
	return C.long(sum)
}

var workCalls atomic.Int64

// GoNumGC returns the number of completed collections.
//
//export GoNumGC
func GoNumGC() C.uint {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return C.uint(ms.NumGC)
}

// GoSpin runs Go code until *flag is not zero and returns the number of
// loop iterations. C sets the flag from a signal handler.
//
//export GoSpin
func GoSpin(flag *C.int) C.long {
	var n C.long
	for atomic.LoadInt32((*int32)(unsafe.Pointer(flag))) == 0 {
		n++
	}
	return n
}

// GoNilDeref dereferences a nil pointer and recovers. It returns 1 if
// the fault arrived as a Go panic with a runtime error.
//
//export GoNilDeref
func GoNilDeref() (ok C.int) {
	defer func() {
		if e, is := recover().(runtime.Error); is && strings.Contains(e.Error(), "nil pointer dereference") {
			ok = 1
		}
	}()
	var p *int
	return C.int(*p)
}

// GoProfile uses the CPU for about ms milliseconds under the CPU
// profiler and returns the number of samples in the profile, or -1.
//
//export GoProfile
func GoProfile(ms C.int) C.int {
	var buf bytes.Buffer
	if err := pprof.StartCPUProfile(&buf); err != nil {
		return -1
	}
	end := time.Now().Add(time.Duration(ms) * time.Millisecond)
	x := 1.0
	for time.Now().Before(end) {
		for i := 0; i < 100000; i++ {
			x = x*1.0000001 + 0.5
		}
	}
	sink = x
	pprof.StopCPUProfile()
	return C.int(profileSamples(buf.Bytes()))
}

// profileSamples returns the number of samples in a CPU profile, which
// is a compressed protocol buffer (message Profile of pprof). Field 2 of
// the profile is a Sample. Field 2 of a Sample is a value, and its first
// value is the number of samples with that stack. It returns -1 if it
// cannot read the profile.
func profileSamples(gz []byte) int {
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return -1
	}
	b, err := io.ReadAll(zr)
	if err != nil {
		return -1
	}
	total := 0
	ok := eachField(b, func(num, _ uint64, sample []byte) {
		if num != 2 || sample == nil {
			return
		}
		first := true
		eachField(sample, func(num, v uint64, packed []byte) {
			if num != 2 || !first {
				return
			}
			first = false
			if packed != nil {
				v, _ = binary.Uvarint(packed)
			}
			total += int(v)
		})
	})
	if !ok {
		return -1
	}
	return total
}

// eachField calls f for every field of the protocol buffer message b
// that is a number or has a length, and skips the others. A number comes
// in v with data nil, the bytes of a field with a length in data. It
// reports whether b is well formed.
func eachField(b []byte, f func(num, v uint64, data []byte)) bool {
	for len(b) > 0 {
		tag, k := binary.Uvarint(b)
		if k <= 0 {
			return false
		}
		b = b[k:]
		switch tag & 7 {
		case 0:
			v, k := binary.Uvarint(b)
			if k <= 0 {
				return false
			}
			f(tag>>3, v, nil)
			b = b[k:]
		case 1:
			if len(b) < 8 {
				return false
			}
			b = b[8:]
		case 2:
			n, k := binary.Uvarint(b)
			if k <= 0 || uint64(len(b)-k) < n {
				return false
			}
			f(tag>>3, 0, b[k:k+int(n):k+int(n)])
			b = b[k+int(n):]
		case 5:
			if len(b) < 4 {
				return false
			}
			b = b[4:]
		default:
			return false
		}
	}
	return true
}

var sink float64

// GoPreempt starts a goroutine that loops without a function call and
// then runs a collection. The collection can stop that goroutine only
// with the preemption signal. It returns the milliseconds the collection
// took.
//
//export GoPreempt
func GoPreempt() C.long {
	var stop atomic.Bool
	done := make(chan struct{})
	started := make(chan struct{})
	go func() {
		close(started)
		for !stop.Load() {
		}
		close(done)
	}()
	<-started
	time.Sleep(20 * time.Millisecond)
	t := time.Now()
	runtime.GC()
	d := time.Since(t)
	stop.Store(true)
	<-done
	return C.long(d.Milliseconds())
}

// GoPanic panics. Nothing recovers.
//
//export GoPanic
func GoPanic() {
	panic("panic in an exported Go function")
}
