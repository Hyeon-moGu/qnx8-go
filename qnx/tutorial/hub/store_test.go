// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package hub

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sync"
	"testing"
	"time"
)

func TestValidName(t *testing.T) {
	for _, name := range []string{"temp", "a", "oil-pressure", "zone_2", "fifteen-chars-x"} {
		if !ValidName(name) {
			t.Errorf("ValidName(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"", "Temp", "a/b", "..", "a b", "sixteen-chars-xx", "café"} {
		if ValidName(name) {
			t.Errorf("ValidName(%q) = true, want false", name)
		}
	}
}

func TestSetGetAdd(t *testing.T) {
	s := NewStore()
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }

	if _, ok := s.Get("temp"); ok {
		t.Fatal("Get of a sensor that was never set: ok")
	}
	if _, err := s.Set("temp", 21.5); err != nil {
		t.Fatal(err)
	}
	r, err := s.Set("temp", 22.25)
	if err != nil {
		t.Fatal(err)
	}
	want := Reading{Name: "temp", Value: 22.25, Time: now, Updates: 2}
	if r != want {
		t.Errorf("Set = %+v, want %+v", r, want)
	}
	if got, ok := s.Get("temp"); !ok || got != want {
		t.Errorf("Get = %+v, %v, want %+v", got, ok, want)
	}
	if r, err := s.Add("events", 3); err != nil || r.Value != 3 || r.Updates != 1 {
		t.Errorf("Add to a new sensor = %+v, %v", r, err)
	}
	if r, err := s.Add("events", 2); err != nil || r.Value != 5 || r.Updates != 2 {
		t.Errorf("Add = %+v, %v", r, err)
	}
	if _, err := s.Set("Bad Name", 1); err != ErrName {
		t.Errorf("Set with a bad name: %v, want ErrName", err)
	}
	for _, v := range []float64{math.NaN(), math.Inf(1)} {
		if _, err := s.Set("temp", v); err != ErrValue {
			t.Errorf("Set(%v): %v, want ErrValue", v, err)
		}
	}
	if _, err := s.Add("temp", math.MaxFloat64); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add("temp", math.MaxFloat64); err != ErrValue {
		t.Errorf("Add that overflows: %v, want ErrValue", err)
	}
}

func TestAllSorted(t *testing.T) {
	s := NewStore()
	for _, name := range []string{"b", "c", "a"} {
		if _, err := s.Set(name, 1); err != nil {
			t.Fatal(err)
		}
	}
	var names []string
	for _, r := range s.All() {
		names = append(names, r.Name)
	}
	if !slices.Equal(names, []string{"a", "b", "c"}) {
		t.Errorf("All in order %v", names)
	}
}

func TestNamesAdded(t *testing.T) {
	s := NewStore()
	names, added := s.Names()
	if len(names) != 0 {
		t.Fatalf("Names of an empty store: %v", names)
	}
	if _, err := s.Set("temp", 1); err != nil {
		t.Fatal(err)
	}
	select {
	case <-added:
	default:
		t.Fatal("channel not closed after a sensor was created")
	}
	names, added = s.Names()
	if !slices.Equal(names, []string{"temp"}) {
		t.Fatalf("Names = %v", names)
	}
	if _, err := s.Set("temp", 2); err != nil { // an update, not a new sensor
		t.Fatal(err)
	}
	select {
	case <-added:
		t.Fatal("channel closed by an update")
	default:
	}
}

func TestRemove(t *testing.T) {
	s := NewStore()
	if _, err := s.Set("temp", 1); err != nil {
		t.Fatal(err)
	}
	if !s.Remove("temp") {
		t.Fatal("Remove of an existing sensor: false")
	}
	if _, ok := s.Get("temp"); ok {
		t.Error("Get after Remove: ok")
	}
	if names, _ := s.Names(); len(names) != 0 {
		t.Errorf("Names after Remove = %v", names)
	}
	if s.Remove("temp") {
		t.Error("second Remove: true")
	}
	if r, err := s.Set("temp", 2); err != nil || r.Updates != 1 {
		t.Errorf("Set after Remove = %+v, %v: a new sensor", r, err)
	}
}

func TestWatch(t *testing.T) {
	s := NewStore()
	var got []Reading
	stop := s.Watch(func(r Reading) {
		got = append(got, r)
		s.Get(r.Name) // the store may be used from the callback
	})
	s.Set("temp", 1)
	s.Add("temp", 2)
	s.Set("other", 5)
	if _, err := s.Set("temp", math.NaN()); err == nil {
		t.Fatal("Set(NaN) succeeded")
	}
	stop()
	s.Set("temp", 9)
	if len(got) != 3 || got[0].Value != 1 || got[1].Value != 3 || got[1].Updates != 2 || got[2].Name != "other" {
		t.Errorf("watched %+v, want temp 1, temp 3 (update 2), other 5", got)
	}
}

// TestConcurrent updates and reads the store from many goroutines; run
// it with -race (on a system that has the race detector) to check the
// locking.
func TestConcurrent(t *testing.T) {
	s := NewStore()
	const writers, n = 8, 1000
	var wg sync.WaitGroup
	for w := range writers {
		wg.Go(func() {
			for i := range n {
				if _, err := s.Add("count", 1); err != nil {
					t.Error(err)
					return
				}
				if _, err := s.Set(fmt.Sprintf("w%d", w), float64(i)); err != nil {
					t.Error(err)
					return
				}
			}
		})
		wg.Go(func() {
			for range n {
				s.Get("count")
				s.All()
				s.Names()
			}
		})
	}
	wg.Wait()
	if r, _ := s.Get("count"); r.Value != writers*n || r.Updates != writers*n {
		t.Errorf("count = %+v, want %d", r, writers*n)
	}
}

func TestSimulate(t *testing.T) {
	s := NewStore()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- Simulate(ctx, s, time.Millisecond) }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		r, ok := s.Get("temp")
		if ok && r.Updates >= 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("simulator did not update temp three times")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	names, _ := s.Names()
	if !slices.Equal(names, Simulated) {
		t.Errorf("sensors %v, want %v", names, Simulated)
	}
}
