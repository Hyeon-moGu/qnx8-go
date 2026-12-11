// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

// Command cpucount-go prints runtime.NumCPU() and the default GOMAXPROCS.
// On QNX they follow the runmask of the main thread, which "on -C" sets.
// sysconf(_SC_NPROCESSORS_ONLN) does not follow it
// (qnx/tests/facts/threadsig.c). The helper readmask prints the runmask
// and shows how the runtime reads it.
//
// Usage:
//
//	cpucount-go [WANT]
//
// With WANT, the program exits with status 1 unless runtime.NumCPU() and
// GOMAXPROCS are both WANT.
package main

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
)

func main() {
	n, procs := runtime.NumCPU(), runtime.GOMAXPROCS(0)
	fmt.Printf("runtime.NumCPU() %d, GOMAXPROCS %d\n", n, procs)
	if len(os.Args) < 2 {
		return
	}
	want, err := strconv.Atoi(os.Args[1])
	if err != nil {
		fmt.Println(err)
		os.Exit(2)
	}
	if n != want || procs != want {
		fmt.Printf("FAIL: want %d\n", want)
		os.Exit(1)
	}
}
