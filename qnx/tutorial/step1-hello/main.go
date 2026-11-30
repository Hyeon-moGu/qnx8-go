// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Step 1 is the smallest Go program worth running on QNX: it says where it
// runs. Build it on the development host and copy the binary to the
// target; the binary is static and needs nothing else there:
//
//	GOOS=qnx GOARCH=amd64 CGO_ENABLED=0 go build -o hello ./step1-hello
//
// GOOS and GOARCH select the target (GOARCH=arm64 for aarch64le), and
// CGO_ENABLED=0 says that no C compiler takes part: the qnx port reaches
// the C library through its own assembly stubs, so the SDP is not needed
// to build Go programs.
package main

import (
	"fmt"
	"os"
	"runtime"
)

func main() {
	// os.Hostname returns the node name, as uname -n prints it.
	node, err := os.Hostname()
	if err != nil {
		fmt.Fprintln(os.Stderr, "hello:", err)
		os.Exit(1)
	}
	fmt.Printf("hello from %s/%s, built with %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())
	fmt.Printf("node %s, %d CPUs\n", node, runtime.NumCPU())
}
