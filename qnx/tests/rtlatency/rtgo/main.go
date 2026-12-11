// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

// Command rtgo runs the real-time thread of rtprobe.c inside a Go
// program that collects garbage on every P. The thread is a C thread
// with the policy SCHED_FIFO. A goroutine starts it through cgo and
// waits for it in C. The collector stops goroutines, and it does not
// stop a thread that runs C code.
//
// Usage: rtgo [-p PRIORITY] [-u PERIOD_US] [-s SECONDS] [-t TOLERANCE_NS]
package main

/*
int rtprobe_run(const char *label, int priority, long period_us, long seconds, long tolerance_ns);
*/
import "C"

import (
	"flag"
	"fmt"
	"os"
	"syscall"
	"time"

	"github.com/Hyeon-moGu/qnx8-go/qnx/tests/rtlatency/load"
)

func main() {
	prio := flag.Int("p", 60, "priority of the real-time thread")
	period := flag.Int("u", 1000, "period in microseconds")
	secs := flag.Int("s", 10, "seconds to measure")
	tol := flag.Int("t", 0, "timer tolerance in nanoseconds, 0 for the default")
	flag.Parse()

	// The load starts first and ends last.
	done := make(chan string)
	go func() { done <- load.Run(time.Duration(*secs+2) * time.Second) }()
	time.Sleep(time.Second)
	rc := C.rtprobe_run(C.CString("a C thread of a Go program that collects garbage"), C.int(*prio), C.long(*period), C.long(*secs), C.long(*tol))
	if rc != 0 {
		fmt.Fprintln(os.Stderr, "rtgo:", syscall.Errno(rc))
		os.Exit(1)
	}
	fmt.Println("rtgo:", <-done)
}
