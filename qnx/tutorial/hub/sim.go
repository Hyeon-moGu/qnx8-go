// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package hub

import (
	"context"
	"math"
	"math/rand/v2"
	"time"
)

// Simulated are the sensors that Simulate feeds.
var Simulated = []string{"humidity", "pressure", "temp"}

// Simulate stands in for real sensor drivers. Every interval it sets new
// values for the sensors in Simulated until ctx is cancelled. The values
// follow a slow wave plus some noise. Run it in a separate goroutine.
func Simulate(ctx context.Context, s Sensors, interval time.Duration) error {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	start := time.Now()
	for {
		t := time.Since(start).Seconds()
		wave := math.Sin(2 * math.Pi * t / 60) // one period a minute
		values := []float64{
			55 + 10*wave + rand.Float64(),     // humidity, %
			1013 + 5*wave + rand.Float64()/10, // pressure, hPa
			21 + 2*wave + rand.Float64()/10,   // temp, degrees C
		}
		for i, name := range Simulated {
			// Two decimal places, as a real sensor would report.
			if _, err := s.Set(name, math.Round(values[i]*100)/100); err != nil {
				return err
			}
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			return nil
		}
	}
}
