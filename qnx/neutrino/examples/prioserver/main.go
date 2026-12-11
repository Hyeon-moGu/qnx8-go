// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

// Prioserver is a QNX message-passing server that receives on a thread of
// raised priority and logs through log/slog to slog2. Its receive loop
// runs in sched.Run, on a goroutine locked to its thread, at policy FIFO
// and the priority of -prio. The channel has neutrino.ServerFlags, so the
// thread keeps that priority when a client of lower priority sends to it.
// The clients are -clients goroutines of the same process, which send -n
// messages each at the priority the process started with. The server logs
// a line when it starts and a summary when it has received every message.
// With -v it also logs each message, with severity DEBUG1. The log is the
// slog2 buffer set prioserver:
//
//	slog2info -b prioserver
//
// Usage:
//
//	prioserver [-prio N] [-clients N] [-n N] [-v]
package main

import (
	"flag"
	"fmt"
	"log"
	"log/slog"
	"os"
	"sync"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino"
	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/sched"
	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/slog2"
)

func main() {
	prio := flag.Int("prio", 30, "FIFO priority of the receiving thread")
	clients := flag.Int("clients", 4, "number of client goroutines")
	n := flag.Int("n", 25, "messages each client sends")
	verbose := flag.Bool("v", false, "log every message")
	flag.Parse()
	log.SetFlags(0)
	log.SetPrefix("prioserver: ")

	set, err := slog2.Register("prioserver", slog2.Debug1, slog2.BufferConfig{Name: "main", Pages: 8})
	if err != nil {
		log.Fatal(err)
	}
	level := slog.LevelInfo
	if *verbose {
		level = slog.LevelDebug
	}
	slog.SetDefault(slog.New(slog2.NewHandler(set.Buffer(0), &slog2.HandlerOptions{Level: level})))

	ch, err := neutrino.NewChannel(neutrino.ServerFlags)
	if err != nil {
		log.Fatal(err)
	}
	start, err := sched.Get()
	if err != nil {
		log.Fatal(err)
	}
	slog.Info("started", "pid", os.Getpid(), "chid", ch.ID(), "policy", start.Policy, "priority", start.Priority)

	var wg sync.WaitGroup
	for range *clients {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := neutrino.Connect(neutrino.LocalNode, os.Getpid(), ch.ID())
			if err != nil {
				log.Fatal(err)
			}
			defer c.Close()
			for range *n {
				if _, err := c.Send([]byte("ping"), nil); err != nil {
					log.Fatal(err)
				}
			}
		}()
	}

	// The receive loop. Messages from clients in this process arrive with
	// their thread's priority in m.Info.Priority. The server thread runs at
	// p.Current, which ChannelFixedPriority keeps at -prio.
	served, lowest, highest := 0, 0, 0
	buf := make([]byte, 64)
	var m neutrino.Message
	err = sched.Run(sched.FIFO, *prio, func() {
		for served < *clients**n {
			if _, err := ch.Receive(buf, &m); err != nil {
				log.Fatal(err)
			}
			if m.IsPulse() {
				continue // disconnect pulses of clients that are done
			}
			p, err := sched.Get()
			if err != nil {
				log.Fatal(err)
			}
			if served == 0 || p.Current < lowest {
				lowest = p.Current
			}
			highest = max(highest, p.Current)
			served++
			slog.Debug("message", "client_tid", m.Info.TID, "client_priority", m.Info.Priority, "server_priority", p.Current, "cpu", sched.CPU())
			m.Reply(0, nil)
		}
	})
	if err != nil {
		log.Fatal(err)
	}
	wg.Wait()
	slog.Info("served", "messages", served, "clients", *clients, "server_policy", sched.FIFO, "server_priority_lowest", lowest, "server_priority_highest", highest)
	ch.Close()
	set.Close()
	fmt.Printf("prioserver: pid %d served %d messages from %d clients at FIFO priority %d to %d; log in slog2 buffer set prioserver\n", os.Getpid(), served, *clients, lowest, highest)
}
