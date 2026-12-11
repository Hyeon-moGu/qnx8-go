// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package load keeps every P of a Go program busy with allocation, so
// that the garbage collector runs all the time.
package load

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"sync"
	"time"
)

type node struct {
	next *node
	buf  [64]byte
}

// Run allocates on GOMAXPROCS goroutines for d and returns a line with
// the number of collections and the stop-the-world pauses in that time.
// Each goroutine keeps a list of 100,000 nodes alive and replaces it
// piece by piece, so that the collector has pointers to follow.
func Run(d time.Duration) string {
	debug.SetGCPercent(25)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	stop := time.Now().Add(d)
	n := runtime.GOMAXPROCS(0)
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var head *node
			for i := 0; time.Now().Before(stop); i++ {
				for range 1000 {
					head = &node{next: head}
				}
				if i%100 == 99 {
					head = nil
				}
			}
		}()
	}
	wg.Wait()
	runtime.ReadMemStats(&after)
	gcs := after.NumGC - before.NumGC
	var max uint64
	for i := uint32(0); i < gcs && i < uint32(len(after.PauseNs)); i++ {
		if p := after.PauseNs[(after.NumGC-i+255)%256]; p > max {
			max = p
		}
	}
	return fmt.Sprintf("GOMAXPROCS=%d, %d collections in %v, %.0f MB allocated, stop-the-world pauses: total %.1f ms, longest of the last %d %.0f us",
		n, gcs, d, float64(after.TotalAlloc-before.TotalAlloc)/(1<<20),
		float64(after.PauseTotalNs-before.PauseTotalNs)/1e6, min(gcs, 256), float64(max)/1e3)
}
