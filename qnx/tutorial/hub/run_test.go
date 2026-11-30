// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package hub

import (
	"context"
	"errors"
	"testing"
)

// waiter is a part that runs until its context is cancelled.
func waiter(ctx context.Context) error {
	<-ctx.Done()
	return nil
}

func TestRunCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- Run(ctx, waiter, waiter) }()
	cancel()
	if err := <-done; err != nil {
		t.Errorf("Run = %v, want nil", err)
	}
}

func TestRunFailure(t *testing.T) {
	boom := errors.New("boom")
	err := Run(context.Background(), waiter, func(context.Context) error { return boom }, waiter)
	if !errors.Is(err, boom) {
		t.Errorf("Run = %v, want boom", err)
	}
}
