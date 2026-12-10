// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

// Step 4 makes the hub a QNX server that C programs talk to with native
// message passing. Besides HTTP and the files in /dev/hub, it attaches the
// name sensorhub (/dev/name/local/sensorhub) and answers the messages
// defined in hubmsg.h. A C client finds the hub with name_open and then
// talks to it in three ways:
//
//   - It sets or reads a sensor with one MsgSend.
//   - It reports events with a pulse.
//   - It watches a sensor. The hub then sends the client a pulse with
//     MsgDeliverEvent whenever the sensor changes, through any interface.
//
// In this directory, client.c sets, reads and watches sensors. The program
// load.c measures how many MsgSend round trips per second the Go server
// answers. Build them with the SDP:
//
//	qcc -Vgcc_ntox86_64 -Wall -Wextra -o hubclient client.c
//	qcc -Vgcc_ntox86_64 -Wall -Wextra -o hubload load.c
//
// Usage:
//
//	step4-messages [-http ADDR] [-dir DIR] [-name NAME]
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
	"github.com/Hyeon-moGu/qnx8-go/qnx/tutorial/hub/hubmsg"
)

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
	log.Printf("pid %d", os.Getpid())
	err := hub.Run(ctx,
		func(ctx context.Context) error { return hub.Simulate(ctx, st, time.Second) },
		func(ctx context.Context) error { return hub.ServeHTTP(ctx, *addr, hub.NewHandler(st)) },
		func(ctx context.Context) error { return devfile.Serve(ctx, *dir, st) },
		func(ctx context.Context) error { return hubmsg.ServeName(ctx, *name, st) },
	)
	if err != nil {
		log.Fatal(err)
	}
	log.Print("clean exit")
}
