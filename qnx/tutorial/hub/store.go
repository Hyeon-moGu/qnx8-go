// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package hub is the core of the sensor hub of the tutorial. It holds an
// in-memory store of the latest reading of named sensors, the HTTP
// interface to it and a simulator that feeds it. It is plain Go and
// builds and tests on any system. The QNX interfaces, the path name space
// and message passing, are in the packages devfile and hubmsg below it.
package hub

import (
	"cmp"
	"errors"
	"math"
	"slices"
	"sync"
	"time"
)

// A Reading is the latest value of one sensor. The field tags give the
// names used in JSON.
type Reading struct {
	Name    string    `json:"name"`
	Value   float64   `json:"value"`
	Time    time.Time `json:"time"`    // when the value was set
	Updates uint64    `json:"updates"` // how many times it was set
}

// Sensors is what the interfaces of the hub need from the store. These
// interfaces are HTTP, the files in /dev/hub and QNX messages. A Go
// interface is a set of methods. Any type that has them can be used where
// a Sensors is expected. *Store is the real one, and step 5 wraps it in a
// type that also counts the calls.
type Sensors interface {
	// Set sets the value of a sensor, creating it if needed.
	Set(name string, value float64) (Reading, error)
	// Add adds delta to the value of a sensor, creating it if needed.
	Add(name string, delta float64) (Reading, error)
	// Get returns the reading of a sensor, and ok is false if there is
	// none.
	Get(name string) (r Reading, ok bool)
	// All returns every reading, sorted by name.
	All() []Reading
	// Names returns the names of the sensors, sorted, and a channel that
	// is closed when a sensor is created after the call.
	Names() (names []string, added <-chan struct{})
	// Remove removes a sensor, and ok is false if there was none.
	Remove(name string) (ok bool)
	// Watch calls fn with the new reading after every Set and Add, until
	// stop is called. fn is called by the goroutine that made the
	// change, after the store's lock is released. fn must not block.
	Watch(fn func(Reading)) (stop func())
}

// Errors returned by Set and Add.
var (
	ErrName  = errors.New("hub: sensor names are 1 to 15 characters a-z, 0-9, '-' and '_'")
	ErrValue = errors.New("hub: value is not a finite number")
)

// NameMax is the longest sensor name. It is chosen so that a name fits in
// the fixed-size field of the QNX message format (hubmsg.h).
const NameMax = 15

// ValidName reports whether name can be a sensor name. The names appear
// as file names in /dev/hub and in URLs, so only a small set of
// characters is allowed.
func ValidName(name string) bool {
	if len(name) == 0 || len(name) > NameMax {
		return false
	}
	for _, c := range []byte(name) {
		if !('a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// A Store holds the latest reading of every sensor. Its methods may be
// called from any number of goroutines at the same time, because a mutex
// protects the map. The zero value is not usable. Create a Store with
// NewStore.
type Store struct {
	mu       sync.Mutex
	sensors  map[string]*Reading
	added    chan struct{} // closed and replaced when a sensor is created
	now      func() time.Time
	watchers map[int]func(Reading)
	nextW    int
}

// NewStore returns an empty store.
func NewStore() *Store {
	return &Store{
		sensors:  make(map[string]*Reading),
		added:    make(chan struct{}),
		now:      time.Now,
		watchers: make(map[int]func(Reading)),
	}
}

// Set implements Sensors.
func (s *Store) Set(name string, value float64) (Reading, error) {
	return s.update(name, func(float64) float64 { return value })
}

// Add implements Sensors.
func (s *Store) Add(name string, delta float64) (Reading, error) {
	return s.update(name, func(old float64) float64 { return old + delta })
}

func (s *Store) update(name string, f func(old float64) float64) (Reading, error) {
	if !ValidName(name) {
		return Reading{}, ErrName
	}
	// The watchers are called after the lock is released, so that they
	// may use the store themselves.
	r, watchers, err := s.change(name, f)
	if err != nil {
		return Reading{}, err
	}
	for _, w := range watchers {
		w(r)
	}
	return r, nil
}

func (s *Store) change(name string, f func(old float64) float64) (Reading, []func(Reading), error) {
	// Lock, and unlock when change returns. defer runs a call when the
	// surrounding function returns, whichever return statement it takes.
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.sensors[name]
	old := 0.0
	if r != nil {
		old = r.Value
	}
	v := f(old)
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return Reading{}, nil, ErrValue
	}
	if r == nil {
		r = &Reading{Name: name}
		s.sensors[name] = r
		// Closing the channel wakes everyone who waits in Names for a
		// new sensor, because receiving from a closed channel never
		// blocks.
		close(s.added)
		s.added = make(chan struct{})
	}
	r.Value = v
	r.Time = s.now()
	r.Updates++
	var watchers []func(Reading)
	for _, w := range s.watchers {
		watchers = append(watchers, w)
	}
	return *r, watchers, nil // a copy, so the caller cannot change the store's reading
}

// Remove implements Sensors.
func (s *Store) Remove(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sensors[name] == nil {
		return false
	}
	delete(s.sensors, name)
	return true
}

// Watch implements Sensors.
func (s *Store) Watch(fn func(Reading)) (stop func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.nextW
	s.nextW++
	s.watchers[id] = fn
	return func() {
		s.mu.Lock()
		delete(s.watchers, id)
		s.mu.Unlock()
	}
}

// Get implements Sensors.
func (s *Store) Get(name string) (Reading, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.sensors[name]
	if r == nil {
		return Reading{}, false
	}
	return *r, true
}

// All implements Sensors.
func (s *Store) All() []Reading {
	s.mu.Lock()
	all := make([]Reading, 0, len(s.sensors))
	for _, r := range s.sensors {
		all = append(all, *r)
	}
	s.mu.Unlock()
	slices.SortFunc(all, func(a, b Reading) int { return cmp.Compare(a.Name, b.Name) })
	return all
}

// Names implements Sensors.
func (s *Store) Names() ([]string, <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	names := make([]string, 0, len(s.sensors))
	for name := range s.sensors {
		names = append(names, name)
	}
	slices.Sort(names)
	return names, s.added
}
