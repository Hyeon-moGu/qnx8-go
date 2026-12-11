// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command gcload collects garbage on every P for the given number of
// seconds (default 12) and prints what the collector did. It is a pure
// Go program.
package main

import (
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/Hyeon-moGu/qnx8-go/qnx/tests/rtlatency/load"
)

func main() {
	secs := 12
	if len(os.Args) > 1 {
		n, err := strconv.Atoi(os.Args[1])
		if err != nil || n <= 0 {
			fmt.Fprintln(os.Stderr, "usage: gcload [SECONDS]")
			os.Exit(2)
		}
		secs = n
	}
	fmt.Println("gcload:", load.Run(time.Duration(secs)*time.Second))
}
