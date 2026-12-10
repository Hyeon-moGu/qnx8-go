// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Step 2 is the sensor hub as an HTTP service. It keeps the latest
// reading of every sensor in memory (package hub), feeds three simulated
// sensors, and serves the readings as JSON:
//
//	curl localhost:8380/sensors
//	curl localhost:8380/sensors/temp
//	curl -X PUT -d '{"value": 21.5}' localhost:8380/sensors/setpoint
//
// SIGTERM or SIGINT shuts it down gracefully, so requests in progress are
// finished before it exits. The slay and kill commands send SIGTERM, and
// Ctrl-C sends SIGINT.
//
// Usage:
//
//	step2-http [-http ADDR]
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
)

func main() {
	addr := flag.String("http", ":8380", "TCP address of the HTTP interface")
	flag.Parse()
	log.SetFlags(0)
	log.SetPrefix("hub: ")

	// ctx is cancelled when SIGTERM or SIGINT arrives. A context carries
	// a cancellation signal to every part of the program that is given
	// it. defer runs stop when main returns.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	st := hub.NewStore()
	log.Printf("pid %d", os.Getpid())
	// hub.Run starts each function in a goroutine. A goroutine is a
	// function that runs concurrently with the rest of the program, and
	// the Go runtime schedules goroutines onto a few OS threads. A
	// goroutine needs only a few KB of stack, so a server can have
	// thousands of them.
	err := hub.Run(ctx,
		func(ctx context.Context) error { return hub.Simulate(ctx, st, time.Second) },
		func(ctx context.Context) error { return hub.ServeHTTP(ctx, *addr, hub.NewHandler(st)) },
	)
	if err != nil {
		log.Fatal(err) // prints and exits with status 1
	}
	log.Print("clean exit")
}
