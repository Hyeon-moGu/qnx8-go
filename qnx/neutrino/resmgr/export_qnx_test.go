// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package resmgr

import "github.com/Hyeon-moGu/qnx8-go/qnx/neutrino"

// ChannelID returns the ID of the Server's channel, for tests that send
// messages to it without the C library.
func (s *Server) ChannelID() neutrino.ChannelID { return s.ch.ID() }

// SetReceiveHook makes every Serve goroutine call f with each message
// between its receive and its dispatch. A nil f removes the hook.
func SetReceiveHook(f func(msg []byte)) {
	if f == nil {
		receiveHook.Store(nil)
		return
	}
	receiveHook.Store(&f)
}
