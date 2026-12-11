// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

// Command threadprio checks the scheduling policy and priority of the
// threads that the Go runtime creates while one of its threads runs at a
// priority it received from a client.
//
// A thread that receives a message on a channel made without
// _NTO_CHF_FIXED_PRIORITY runs at the priority of the sender until its
// next receive. The channel of name_attach is such a channel. A thread
// created with default attributes takes the policy and priority of the
// thread that creates it (qnx/tests/facts/threadsig.c, and cprio.c in
// this directory). The runtime creates a new thread (an M) on the thread
// that finds it needs one. That may be any of its threads, for example
// the one that starts the world again after a garbage collection.
//
// The program attaches a name with neutrino.Attach and starts a copy of
// itself with "on -p PRIO", which sends one message to that name. The
// goroutine that receives it is not locked to its thread. It runs a
// garbage collection, starts goroutines that block in read on a pipe one
// at a time without leaving its thread, and then runs rounds of
// goroutines that block in nanosleep for 1 ms. So the
// runtime creates threads, and the thread that received the message
// takes part. pidin then lists the threads of the process. The thread
// that received the message runs at the client's priority until its next
// receive. Every other thread must have the policy and priority that the
// main thread had at the start.
//
// When it runs as root, the program then starts a copy of itself with
// "on -u 1000:1000 -p 64", in mode threads. That copy runs as a user
// other than root at a priority that this user may not set (see
// nonrootPrio). It makes the runtime create threads in the same way,
// without a client, and waits. A runtime that cannot create a thread
// ends it with "runtime: failed to create new OS thread". The program
// lists the threads of the copy with pidin. Every thread must run at
// priority 64, as its main thread does.
//
// The program exits with status 1 if a check fails.
//
// Usage:
//
//	threadprio [PRIO]     the check, with the client at PRIO (default 30)
//	threadprio send NAME  the client: send one message to NAME
//	threadprio threads    the copy that the check starts as a user other
//	                      than root. It ends when its input is closed.
package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino"
)

// blockers is the number of goroutines that block in read, and the
// number of goroutines in each of the rounds that follow.
const (
	blockers = 8
	rounds   = 100
)

// The user and group, and the priority, of the copy in mode threads. A
// process of a user other than root may set priorities up to 63 with the
// default options of procnto. cprio, mode explicit, shows what
// pthread_create and pthread_setschedparam return at nonrootPrio.
const (
	nonrootUser = "1000:1000"
	nonrootPrio = 64
)

func main() {
	if len(os.Args) == 3 && os.Args[1] == "send" {
		send(os.Args[2])
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "threads" {
		os.Exit(runThreads())
	}
	prio := 30
	if len(os.Args) == 2 {
		p, err := strconv.Atoi(os.Args[1])
		if err != nil || p < 1 {
			usage()
		}
		prio = p
	} else if len(os.Args) != 1 {
		usage()
	}
	r := check(prio)
	if os.Getuid() == 0 {
		r |= checkNonroot()
	}
	os.Exit(r)
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: threadprio [PRIO] | threadprio send NAME | threadprio threads")
	os.Exit(2)
}

// send is the client. It sends one message to the server that attached
// name, at the priority that "on -p" gave the process.
func send(name string) {
	co, err := neutrino.Open(name)
	if err != nil {
		fmt.Println("client:", err)
		os.Exit(1)
	}
	defer co.Close()
	if _, err := co.Send([]byte("prio"), nil); err != nil {
		fmt.Println("client:", err)
		os.Exit(1)
	}
}

type thread struct {
	tid   int
	prio  string // priority and policy letter, as pidin prints them
	state string
}

// threads lists the threads of process pid with pidin. The priority
// carries a letter for the policy: f FIFO, r round robin, o other, s
// sporadic.
func threads(pid int) ([]thread, error) {
	out, err := exec.Command("pidin", "-p", strconv.Itoa(pid), "-F", "%b %p %J").Output()
	if err != nil {
		return nil, fmt.Errorf("pidin: %v", err)
	}
	var ts []thread
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Fields(l)
		if len(f) < 3 {
			continue
		}
		tid, err := strconv.Atoi(f[0])
		if err != nil {
			continue // the header
		}
		ts = append(ts, thread{tid, f[1], f[2]})
	}
	if len(ts) == 0 {
		return nil, fmt.Errorf("pidin printed no thread:\n%s", out)
	}
	return ts, nil
}

func check(prio int) int {
	ts, err := threads(os.Getpid())
	if err != nil {
		fmt.Println(err)
		return 1
	}
	start := ""
	for _, t := range ts {
		if t.tid == 1 {
			start = t.prio
		}
	}
	fmt.Printf("main thread at the start: %s, threads: %d\n", start, len(ts))

	name := fmt.Sprintf("qnx8go-threadprio-%d", os.Getpid())
	ch, err := neutrino.Attach(name)
	if err != nil {
		fmt.Println(err)
		return 1
	}
	defer ch.Close()

	// The blockers read from p[0]. Closing p[1] ends their reads.
	p := make([]int, 2)
	if err := syscall.Pipe(p); err != nil {
		fmt.Println("pipe:", err)
		return 1
	}

	received := make(chan error, 1)
	go func() {
		buf := make([]byte, 64)
		var m neutrino.Message
		for {
			if _, err := ch.Receive(buf, &m); err != nil {
				received <- err
				return
			}
			if !m.IsPulse() {
				break
			}
		}
		m.Reply(0, nil)
		// This thread now runs at the client's priority.
		if err := makeThreads(p[0]); err != nil {
			received <- err
			return
		}
		received <- nil
		var b [1]byte
		syscall.Read(p[0], b[:])
	}()

	self, err := os.Executable()
	if err != nil {
		fmt.Println(err)
		return 1
	}
	out, err := exec.Command("on", "-p", strconv.Itoa(prio), self, "send", name).CombinedOutput()
	if err != nil {
		fmt.Printf("client: %v\n%s", err, out)
		return 1
	}
	if err := <-received; err != nil {
		fmt.Println("server:", err)
		return 1
	}
	// Give the last blockers time to reach their reads.
	time.Sleep(300 * time.Millisecond)
	ts, err = threads(os.Getpid())
	syscall.Close(p[1])
	if err != nil {
		fmt.Println(err)
		return 1
	}

	fmt.Printf("a client started with on -p %d sent one message. Then: runtime.GC, %d goroutines blocked in read, %d rounds of %d goroutines in nanosleep.\n",
		prio, blockers, rounds, blockers)
	var differ []thread
	for _, t := range ts {
		note := ""
		if t.prio != start {
			differ = append(differ, t)
			note = " (not at the main thread's start)"
		}
		fmt.Printf("  thread %d: %s %s%s\n", t.tid, t.prio, t.state, note)
	}
	fmt.Printf("threads: %d, not at %s: %d\n", len(ts), start, len(differ))
	// The one thread that may differ is the one that received the
	// message, at the client's priority.
	if len(differ) != 1 || strings.TrimRight(differ[0].prio, "frosu") != strconv.Itoa(prio) {
		fmt.Println("FAIL")
		return 1
	}
	fmt.Printf("thread %d runs at the client's priority, as the receiver of its message. Every other thread is at %s.\n", differ[0].tid, start)
	fmt.Println("PASS")
	return 0
}

// makeThreads makes the runtime create threads, with the calling
// goroutine's thread among those that start them. The garbage collection
// makes the runtime start its mark workers and stop and start the world
// from here. The blockers then block in read on fd. The goroutines of the
// rounds block in nanosleep for 1 ms.
func makeThreads(fd int) error {
	runtime.GC()
	// Start the blockers one at a time. Waiting for each in a loop, not
	// on a channel, keeps this goroutine on its thread.
	var started atomic.Int32
	for i := int32(0); i < blockers; i++ {
		go func() {
			started.Add(1)
			var b [1]byte
			syscall.Read(fd, b[:])
		}()
		deadline := time.Now().Add(5 * time.Second)
		for started.Load() <= i {
			if time.Now().After(deadline) {
				return fmt.Errorf("blocker %d did not start within 5 s", i)
			}
		}
	}
	// In each round, goroutines block in nanosleep and this goroutine
	// waits for them. The threads, this one among them, look for work and
	// start one another meanwhile.
	for r := 0; r < rounds; r++ {
		var wg sync.WaitGroup
		for i := 0; i < blockers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				syscall.Nanosleep(&syscall.Timespec{Nsec: 1e6}, nil)
			}()
		}
		wg.Wait()
	}
	return nil
}

// checkNonroot starts a copy of the program in mode threads as
// nonrootUser at nonrootPrio, prints its output, and lists its threads
// once it is ready. The copy cannot run pidin itself, because fork and
// posix_spawn fail with EPERM in a process at a priority that its user
// may not set. Closing the copy's standard input ends it.
func checkNonroot() int {
	self, err := os.Executable()
	if err != nil {
		fmt.Println(err)
		return 1
	}
	args := []string{"-u", nonrootUser, "-p", strconv.Itoa(nonrootPrio), self, "threads"}
	fmt.Printf("\n$ on %s\n", strings.Join(args, " "))
	cmd := exec.Command("on", args...)
	r, w, err := os.Pipe()
	if err != nil {
		fmt.Println(err)
		return 1
	}
	cmd.Stdout, cmd.Stderr = w, w
	in, err := cmd.StdinPipe()
	if err != nil {
		fmt.Println(err)
		return 1
	}
	if err := cmd.Start(); err != nil {
		fmt.Println(err)
		return 1
	}
	w.Close()
	out := bufio.NewScanner(r)
	pid := 0
	for pid == 0 && out.Scan() {
		fmt.Println(out.Text())
		if s, ok := strings.CutPrefix(out.Text(), "ready "); ok {
			pid, _ = strconv.Atoi(s)
		}
	}
	var ts []thread
	if pid != 0 {
		ts, err = threads(pid)
	}
	in.Close()
	for out.Scan() {
		fmt.Println(out.Text())
	}
	werr := cmd.Wait()
	if werr != nil {
		fmt.Println("threads:", werr)
	}
	if pid == 0 || err != nil || werr != nil {
		if err != nil {
			fmt.Println(err)
		}
		fmt.Println("FAIL")
		return 1
	}

	start := ""
	for _, t := range ts {
		if t.tid == 1 {
			start = t.prio
		}
	}
	fmt.Printf("process %d: runtime.GC, %d goroutines blocked in read, %d rounds of %d goroutines in nanosleep. Its threads:\n", pid, blockers, rounds, blockers)
	differ := 0
	for _, t := range ts {
		note := ""
		if t.prio != start {
			differ++
			note = " (not at the main thread's priority)"
		}
		fmt.Printf("  thread %d: %s %s%s\n", t.tid, t.prio, t.state, note)
	}
	fmt.Printf("threads: %d, main thread at %s, not at %s: %d\n", len(ts), start, start, differ)
	if strings.TrimRight(start, "frosu") != strconv.Itoa(nonrootPrio) || differ != 0 || len(ts) <= blockers {
		fmt.Println("FAIL")
		return 1
	}
	fmt.Printf("Every thread runs at %s.\n", start)
	fmt.Println("PASS")
	return 0
}

// runThreads is mode threads. It makes the runtime create threads, prints
// "ready" and its process ID, and waits until its standard input is
// closed.
func runThreads() int {
	fmt.Printf("uid %d, gid %d\n", os.Getuid(), os.Getgid())
	p := make([]int, 2)
	if err := syscall.Pipe(p); err != nil {
		fmt.Println("pipe:", err)
		return 1
	}
	if err := makeThreads(p[0]); err != nil {
		fmt.Println(err)
		return 1
	}
	// Give the last blockers time to reach their reads.
	time.Sleep(300 * time.Millisecond)
	fmt.Printf("ready %d\n", os.Getpid())
	io.Copy(io.Discard, os.Stdin)
	syscall.Close(p[1])
	return 0
}
