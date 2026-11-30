// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package hub

import (
	"context"
	"errors"
	"sync"
)

// Run runs the parts of a program, each function in a goroutine of its
// own, and waits until all of them have returned. Each part runs until
// its context is cancelled, then cleans up and returns. The context is
// cancelled when ctx is (for example by SIGTERM) or as soon as one part
// returns, so that a part that fails takes the whole program down in an
// orderly way instead of leaving it half-running. Run returns the errors
// of the parts, joined.
func Run(ctx context.Context, parts ...func(context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	for _, part := range parts {
		wg.Go(func() { // wg.Go starts a goroutine that wg.Wait waits for
			err := part(ctx)
			cancel()
			if err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}
