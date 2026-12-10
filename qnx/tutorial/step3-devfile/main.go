// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

// Step 3 is the hub of step 2, which also appears in the QNX path name
// space as the directory /dev/hub. A resource manager written in Go
// serves the directory (package devfile):
//
//	cat /dev/hub/sensors
//	cat /dev/hub/temp
//	echo 21.5 > /dev/hub/setpoint
//	ls -l /dev/hub
//	rm /dev/hub/setpoint
//
// HTTP and the files are two views of the same store. A value set through
// one is read back through the other. Both are removed when the program
// exits. It must run as root, because registering a path needs root.
//
// Usage:
//
//	step3-devfile [-http ADDR] [-dir DIR]
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Hyeon-moGu/qnx8-go/qnx/tutorial/hub"
	"github.com/Hyeon-moGu/qnx8-go/qnx/tutorial/hub/devfile"
)

func main() {
	addr := flag.String("http", ":8380", "TCP address of the HTTP interface")
	dir := flag.String("dir", "/dev/hub", "directory of the sensor files")
	flag.Parse()
	log.SetFlags(0)
	log.SetPrefix("hub: ")

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	st := hub.NewStore()
	log.Printf("pid %d", os.Getpid())
	err := hub.Run(ctx,
		func(ctx context.Context) error { return hub.Simulate(ctx, st, time.Second) },
		func(ctx context.Context) error { return hub.ServeHTTP(ctx, *addr, hub.NewHandler(st)) },
		func(ctx context.Context) error { return devfile.Serve(ctx, *dir, st) },
	)
	if err != nil {
		log.Fatal(err)
	}
	log.Print("clean exit")
}
