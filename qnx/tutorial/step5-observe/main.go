// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

// Step 5 is the hub of step 4 with what Go offers for operating it, from
// the standard library:
//
//	/debug/vars         counters (package expvar): updates and queries per
//	                    interface (http, devfile, messages), memory statistics
//	/debug/pprof/       profiles (package net/http/pprof): CPU, heap,
//	                    goroutines, ...
//
// For example, from the development host through an ssh tunnel:
//
//	curl localhost:8380/debug/vars
//	curl -o cpu.prof 'localhost:8380/debug/pprof/profile?seconds=5'
//	go tool pprof -top cpu.prof
//
// SIGQUIT makes the Go runtime print the stack of every goroutine to
// standard error and exit with status 2. This shows what a stuck Go
// program is doing. The paths and the name it registered go away with the
// process, so it can be started again immediately.
//
// Usage:
//
//	step5-observe [-http ADDR] [-dir DIR] [-name NAME]
package main

import (
	"context"
	"expvar"
	"flag"
	"log"
	"net/http"
	_ "net/http/pprof" // registers /debug/pprof/ on http.DefaultServeMux
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Hyeon-moGu/qnx8-go/qnx/tutorial/hub"
	"github.com/Hyeon-moGu/qnx8-go/qnx/tutorial/hub/devfile"
	"github.com/Hyeon-moGu/qnx8-go/qnx/tutorial/hub/hubmsg"
)

// updates and queries are the counters published at /debug/vars. expvar
// registers that page on http.DefaultServeMux. Each counter is a map from
// interface name to count.
var (
	updates = expvar.NewMap("updates")
	queries = expvar.NewMap("queries")
)

// counted is the store as one interface sees it. Every call is counted
// under the name of the interface, then passed on. Embedding hub.Sensors
// gives counted all its methods. The methods defined below replace the
// embedded ones of the same name.
type counted struct {
	hub.Sensors
	via string
}

func (c counted) Set(name string, v float64) (hub.Reading, error) {
	updates.Add(c.via, 1)
	return c.Sensors.Set(name, v)
}

func (c counted) Add(name string, d float64) (hub.Reading, error) {
	updates.Add(c.via, 1)
	return c.Sensors.Add(name, d)
}

func (c counted) Get(name string) (hub.Reading, bool) {
	queries.Add(c.via, 1)
	return c.Sensors.Get(name)
}

func (c counted) All() []hub.Reading {
	queries.Add(c.via, 1)
	return c.Sensors.All()
}

func main() {
	addr := flag.String("http", ":8380", "TCP address of the HTTP interface")
	dir := flag.String("dir", "/dev/hub", "directory of the sensor files")
	name := flag.String("name", hubmsg.Name, "name to attach for message passing")
	flag.Parse()
	log.SetFlags(0)
	log.SetPrefix("hub: ")

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	st := hub.NewStore()
	web := hub.NewHandler(counted{st, "http"})
	web.Handle("/debug/", http.DefaultServeMux) // expvar and pprof
	log.Printf("pid %d", os.Getpid())
	err := hub.Run(ctx,
		func(ctx context.Context) error { return hub.Simulate(ctx, st, time.Second) },
		func(ctx context.Context) error { return hub.ServeHTTP(ctx, *addr, web) },
		func(ctx context.Context) error { return devfile.Serve(ctx, *dir, counted{st, "devfile"}) },
		func(ctx context.Context) error { return hubmsg.ServeName(ctx, *name, counted{st, "messages"}) },
	)
	if err != nil {
		log.Fatal(err)
	}
	log.Print("clean exit")
}
