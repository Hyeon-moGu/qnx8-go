// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package resmgr_test

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

var (
	stressTime    = flag.Duration("stress", 3*time.Second, "duration of TestDirStress")
	stressClients = flag.Int("stressclients", 16, "client processes of TestDirStress")
)

const (
	stressFiles   = 16 // f00..f15 in the root, never removed
	stressSubs    = 8  // d/e00..d/e07, never removed
	stressServers = 4  // goroutines that receive
)

// TestDirStress serves a directory tree with four receiving goroutines to
// client processes for the duration -stress. The clients read and write
// files, list directories, and create and remove entries. Meanwhile the
// server adds and removes entries itself. Every process gets SIGURG, the
// Go runtime's preemption signal, as fast as one goroutine can send it.
// The test checks these rules:
//
//   - Every read returns a whole version of the file.
//   - Every write arrives whole.
//   - Every listing holds each permanent entry once and nothing else
//     twice.
//   - Every client ends in time.
//   - Every open is closed.
func TestDirStress(t *testing.T) {
	tr := newMemTree()
	var badWrites, goodWrites atomic.Int64
	tr.onWrite = func(name string, data []byte) {
		if checkContent(name, data) {
			goodWrites.Add(1)
		} else {
			badWrites.Add(1)
		}
	}
	for i := range stressFiles {
		name := fmt.Sprintf("f%02d", i)
		tr.add(name, false, string(stressContent(name, 0)))
	}
	for i := range stressSubs {
		name := fmt.Sprintf("e%02d", i)
		tr.add("d/"+name, false, string(stressContent(name, 0)))
	}
	_, dir := serveTree(t, "stress", tr, stressServers, nil)

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	var bg sync.WaitGroup
	// The server adds a new entry every 2 ms and removes the one it added
	// ten entries before.
	var made atomic.Int64
	bg.Go(func() {
		for n := 0; ctx.Err() == nil; n++ {
			name := fmt.Sprintf("t%d", n)
			tr.add(name, false, string(stressContent(name, 0)))
			made.Add(1)
			if n >= 10 {
				tr.remove(fmt.Sprintf("t%d", n-10))
			}
			time.Sleep(2 * time.Millisecond)
		}
	})

	clients := make([]*exec.Cmd, *stressClients)
	outs := make([]*strings.Builder, *stressClients)
	for i := range clients {
		cmd := exec.Command(os.Args[0], "-test.run=^$")
		cmd.Env = append(os.Environ(), fmt.Sprintf("NTO2_STRESS_CLIENT=%s|%d|%s", dir, i, *stressTime))
		outs[i] = new(strings.Builder)
		cmd.Stdout = outs[i]
		cmd.Stderr = outs[i]
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		clients[i] = cmd
	}
	// The signal flood, to this process and to every client.
	var signals atomic.Int64
	pids := []int{os.Getpid()}
	for _, c := range clients {
		pids = append(pids, c.Process.Pid)
	}
	bg.Go(func() {
		for ctx.Err() == nil {
			for _, pid := range pids {
				if syscall.Kill(pid, syscall.SIGURG) == nil {
					signals.Add(1)
				}
			}
		}
	})

	done := make(chan int, len(clients))
	for i, c := range clients {
		go func() {
			c.Wait()
			done <- i
		}()
	}
	limit := time.After(*stressTime + 30*time.Second)
	ended := 0
	for ended < len(clients) {
		select {
		case <-done:
			ended++
		case <-limit:
			for i, c := range clients {
				if c.ProcessState == nil {
					t.Errorf("client %d still running %v after the end of the test: stuck", i, 30*time.Second)
					c.Process.Kill()
				}
			}
			stop()
			bg.Wait()
			t.FailNow()
		}
	}
	stop()
	bg.Wait()

	var total stressCounts
	for i, c := range clients {
		out := outs[i].String()
		var cnt stressCounts
		line := out[strings.LastIndex(strings.TrimRight(out, "\n"), "\n")+1:]
		if !c.ProcessState.Success() || !cnt.parse(line) {
			t.Errorf("client %d: %v\n%s", i, c.ProcessState, out)
			continue
		}
		total.add(cnt)
	}
	t.Logf("%d clients, %v, %d receiving goroutines, %d SIGURG sent: %s; the server made %d entries and removed all but ten; %d writes arrived whole, %d did not",
		len(clients), *stressTime, stressServers, signals.Load(), total.String(), made.Load(), goodWrites.Load(), badWrites.Load())
	if total.badReads != 0 || total.badLists != 0 || badWrites.Load() != 0 || total.errs != 0 {
		t.Errorf("wrong content or errors: %d reads, %d listings, %d writes, %d errors", total.badReads, total.badLists, badWrites.Load(), total.errs)
	}
	// serveTree's cleanup checks that every open was closed.
}

// stressCounts are what one client did.
type stressCounts struct {
	reads, missing, badReads, writes, lists, badLists, creates, errs int
}

var stressFields = []string{"reads", "missing", "badreads", "writes", "lists", "badlists", "creates", "errors"}

func (c *stressCounts) fields() []*int {
	return []*int{&c.reads, &c.missing, &c.badReads, &c.writes, &c.lists, &c.badLists, &c.creates, &c.errs}
}

func (c *stressCounts) String() string {
	var b strings.Builder
	for i, f := range c.fields() {
		fmt.Fprintf(&b, "%s%s %d", map[bool]string{true: ", "}[i > 0], stressFields[i], *f)
	}
	return b.String()
}

func (c *stressCounts) parse(line string) bool {
	f := strings.Fields(strings.NewReplacer(",", "").Replace(line))
	if len(f) != 2*len(stressFields) {
		return false
	}
	for i, p := range c.fields() {
		v, err := strconv.Atoi(f[2*i+1])
		if err != nil || f[2*i] != stressFields[i] {
			return false
		}
		*p = v
	}
	return true
}

func (c *stressCounts) add(d stressCounts) {
	for i, p := range c.fields() {
		*p += *d.fields()[i]
	}
}

// stressClient is a client process of TestDirStress. arg is
// "DIR|ID|DURATION". It prints the first errors it meets and then its
// counts. It exits 1 if anything was wrong.
func stressClient(arg string) int {
	parts := strings.Split(arg, "|")
	dir := parts[0]
	id := parts[1]
	d, _ := time.ParseDuration(parts[2])
	out := bufio.NewWriter(os.Stdout)
	defer out.Flush()
	var c stressCounts
	report := func(what string, err error) {
		if c.errs+c.badReads+c.badLists < 5 {
			fmt.Fprintf(out, "client %s: %s: %v\n", id, what, err)
		}
	}
	permanent := func(prefix string, n int) []string {
		var l []string
		for i := range n {
			l = append(l, fmt.Sprintf("%s%02d", prefix, i))
		}
		return l
	}
	rootPerm := append(permanent("f", stressFiles), "d")
	subPerm := permanent("e", stressSubs)
	// checkList checks one pass of a listing.
	checkList := func(where string, names []string, perm []string) {
		c.lists++
		seen := make(map[string]bool)
		for _, n := range names {
			if seen[n] {
				c.badLists++
				report(where, fmt.Errorf("%s listed twice", n))
			}
			seen[n] = true
		}
		for _, n := range perm {
			if !seen[n] {
				c.badLists++
				report(where, fmt.Errorf("%s missing from %v", n, names))
			}
		}
	}
	rnd := rand.New(rand.NewPCG(uint64(os.Getpid()), 1))
	creates := 0
	for deadline := time.Now().Add(d); time.Now().Before(deadline); {
		switch op := rnd.IntN(10); {
		case op < 4: // read a file
			var name, p string
			switch rnd.IntN(3) {
			case 0:
				name = fmt.Sprintf("f%02d", rnd.IntN(stressFiles))
				p = dir + "/" + name
			case 1:
				name = fmt.Sprintf("e%02d", rnd.IntN(stressSubs))
				p = dir + "/d/" + name
			default: // a server entry that may be gone
				ents, err := os.ReadDir(dir)
				if err != nil {
					c.errs++
					report("readdir", err)
					continue
				}
				name = ents[rnd.IntN(len(ents))].Name()
				if name == "d" || strings.HasPrefix(name, "c") {
					continue // another client's entry may not be written yet
				}
				p = dir + "/" + name
			}
			b, err := os.ReadFile(p)
			switch {
			case errors.Is(err, os.ErrNotExist) && !strings.HasPrefix(name, "f") && !strings.HasPrefix(name, "e"):
				c.missing++
			case err != nil:
				c.errs++
				report("read "+name, err)
			case !checkContent(name, b):
				c.badReads++
				report("read "+name, fmt.Errorf("wrong content %q", b))
			default:
				c.reads++
			}
		case op < 6: // write a new version, in three writes
			name := fmt.Sprintf("f%02d", rnd.IntN(stressFiles))
			data := stressContent(name, rnd.IntN(1000))
			f, err := os.OpenFile(dir+"/"+name, os.O_WRONLY|os.O_TRUNC, 0)
			if err != nil {
				c.errs++
				report("open for writing", err)
				continue
			}
			k := len(data) / 3
			for _, part := range [][]byte{data[:k], data[k : 2*k], data[2*k:]} {
				if _, err := f.Write(part); err != nil {
					c.errs++
					report("write", err)
				}
			}
			if err := f.Close(); err != nil {
				c.errs++
				report("close", err)
			}
			c.writes++
		case op < 8: // list, all in one read or a few names per read
			where, perm := dir, rootPerm
			if rnd.IntN(2) == 0 {
				where, perm = dir+"/d", subPerm
			}
			f, err := os.Open(where)
			if err != nil {
				c.errs++
				report("open dir", err)
				continue
			}
			n := -1
			if rnd.IntN(2) == 0 {
				n = 3
			}
			var names []string
			for {
				l, err := f.Readdirnames(n)
				names = append(names, l...)
				if n < 0 || err == io.EOF {
					break
				}
				if err != nil {
					c.errs++
					report("readdir", err)
					break
				}
			}
			f.Close()
			checkList(where, names, perm)
		default: // create an entry for this client, check it and remove it
			name := fmt.Sprintf("c%s-%d", id, creates)
			creates++
			p := dir + "/" + name
			if err := os.WriteFile(p, stressContent(name, 1), 0644); err != nil {
				c.errs++
				report("create", err)
				continue
			}
			if b, err := os.ReadFile(p); err != nil || !checkContent(name, b) {
				c.badReads++
				report("read own", fmt.Errorf("%q %v", b, err))
			}
			if err := os.Remove(p); err != nil {
				c.errs++
				report("remove", err)
			}
			if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
				c.errs++
				report("stat after remove", err)
			}
			c.creates++
		}
	}
	names, err := os.ReadDir(dir)
	if err == nil && slices.ContainsFunc(names, func(e os.DirEntry) bool { return strings.HasPrefix(e.Name(), "c"+id+"-") }) {
		c.errs++
		report("own entries left", nil)
	}
	fmt.Fprintln(out, c.String())
	if c.badReads+c.badLists+c.errs != 0 {
		return 1
	}
	return 0
}
