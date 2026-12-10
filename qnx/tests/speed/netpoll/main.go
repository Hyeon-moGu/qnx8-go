// netpoll measures how the network poller's cost per wake-up grows with
// the number of descriptors it watches. It also measures how soon the
// poller notices I/O when every P is busy.
//
//   - pingpong: one TCP connection on 127.0.0.1 exchanges 1-byte messages
//     for 2 s, each side blocking in Read. Meanwhile N other connections
//     are open with a goroutine blocked in Read on both ends, for N = 0,
//     10, 100 and 900. The program prints round trips per second for each
//     N.
//   - busy: GOMAXPROCS goroutines spin while one goroutine waits in Read
//     on a pipe. Another goroutine writes one byte to the pipe every
//     30 ms, 30 times. The program prints the median and the longest time
//     from the write to the return of the reader.
//
// N = 900 needs about 1,820 descriptors, so raise the limit first
// (ulimit -n 4096).
package main

import (
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

func check(err error) {
	if err != nil {
		fmt.Println("error:", err)
		os.Exit(1)
	}
}

func pair(l net.Listener) (net.Conn, net.Conn) {
	c, err := net.Dial("tcp", l.Addr().String())
	check(err)
	s, err := l.Accept()
	check(err)
	return c, s
}

// pingpong returns the round trips per second of one connection while n
// idle connections have a reader blocked on each end.
func pingpong(l net.Listener, n int, dur time.Duration) float64 {
	var idle []net.Conn
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		c, s := pair(l)
		idle = append(idle, c, s)
	}
	for _, c := range idle {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var b [1]byte
			c.Read(b[:])
		}()
	}
	c, s := pair(l)
	go func() {
		var b [1]byte
		for {
			if _, err := io.ReadFull(s, b[:]); err != nil {
				return
			}
			if _, err := s.Write(b[:]); err != nil {
				return
			}
		}
	}()
	var b [1]byte
	rtts := 0
	start := time.Now()
	for time.Since(start) < dur {
		_, err := c.Write(b[:])
		check(err)
		_, err = io.ReadFull(c, b[:])
		check(err)
		rtts++
	}
	rate := float64(rtts) / time.Since(start).Seconds()
	c.Close()
	s.Close()
	for _, c := range idle {
		c.Close()
	}
	wg.Wait()
	return rate
}

var sink atomic.Uint64

// busy returns the times from a 1-byte write to a pipe until the return
// of the goroutine blocked in Read on it, with every P running a spinning
// goroutine.
func busy(n int) []time.Duration {
	r, w, err := os.Pipe()
	check(err)
	var stop atomic.Bool
	var spin sync.WaitGroup
	for i := 0; i < runtime.GOMAXPROCS(0); i++ {
		spin.Add(1)
		go func() {
			defer spin.Done()
			x := uint64(1)
			for !stop.Load() {
				for j := 0; j < 1000; j++ {
					x = x*6364136223846793005 + 1442695040888963407
				}
			}
			sink.Add(x)
		}()
	}
	var wrote atomic.Int64
	got := make(chan time.Duration)
	go func() {
		var b [1]byte
		for range n {
			_, err := r.Read(b[:])
			check(err)
			got <- time.Duration(time.Now().UnixNano() - wrote.Load())
		}
	}()
	var lat []time.Duration
	for range n {
		time.Sleep(30 * time.Millisecond)
		wrote.Store(time.Now().UnixNano())
		_, err := w.Write([]byte{1})
		check(err)
		lat = append(lat, <-got)
	}
	stop.Store(true)
	spin.Wait()
	r.Close()
	w.Close()
	slices.Sort(lat)
	return lat
}

func main() {
	fmt.Printf("%s/%s, GOMAXPROCS %d\n", runtime.GOOS, runtime.GOARCH, runtime.GOMAXPROCS(0))
	l, err := net.Listen("tcp", "127.0.0.1:0")
	check(err)
	for _, n := range []int{0, 10, 100, 900} {
		fmt.Printf("pingpong, %3d idle connections: %8.0f round trips/s\n", n, pingpong(l, n, 2*time.Second))
	}
	l.Close()
	lat := busy(30)
	fmt.Printf("busy: write to reader return, 30 samples: median %v, longest %v\n",
		lat[len(lat)/2].Round(10*time.Microsecond), lat[len(lat)-1].Round(10*time.Microsecond))
}
