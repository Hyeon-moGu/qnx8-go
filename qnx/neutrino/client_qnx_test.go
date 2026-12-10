// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package neutrino_test

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino"
)

func init() {
	if a := os.Getenv("NTO2_CLIENTINFO_CLIENT"); a != "" {
		os.Exit(clientInfoClient(a))
	}
}

// clientInfoClient is the client process of TestClientInfo. arg is
// "PID CHID" of the server's channel. It sends one message.
func clientInfoClient(arg string) int {
	f := strings.Fields(arg)
	pid, _ := strconv.Atoi(f[0])
	chid, _ := strconv.Atoi(f[1])
	co, err := neutrino.Connect(neutrino.LocalNode, pid, neutrino.ChannelID(chid))
	if err != nil {
		fmt.Println("clientinfo client:", err)
		return 1
	}
	if _, err := co.Send([]byte("who"), nil); err != nil {
		fmt.Println("clientinfo client:", err)
		return 1
	}
	return 0
}

// TestClientInfo checks ServerConnectionID.ClientInfo with a client in
// this process. As root, it also starts a client process of another user
// with 12 supplementary groups. That is more than struct _client_info has
// room for (NGROUPS_MAX, 8), so the groups after the eighth come from the
// space that ClientInfo adds behind the structure.
func TestClientInfo(t *testing.T) {
	ch, err := neutrino.NewChannel(neutrino.ServerFlags)
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Close()
	receive := func() (neutrino.ClientInfo, int, error) {
		buf := make([]byte, 64)
		var m neutrino.Message
		for {
			if _, err := ch.ReceiveTimeout(buf, &m, 10*time.Second); err != nil {
				return neutrino.ClientInfo{}, 0, err
			}
			if m.IsPulse() {
				continue
			}
			ci, err := m.Info.SCOID.ClientInfo()
			m.Reply(0, nil)
			return ci, m.Info.PID, err
		}
	}

	co, err := neutrino.Connect(neutrino.LocalNode, 0, ch.ID())
	if err != nil {
		t.Fatal(err)
	}
	sent := make(chan error, 1)
	go func() {
		_, err := co.Send([]byte("who"), nil)
		sent <- err
	}()
	ci, pid, err := receive()
	if err != nil {
		t.Fatal(err)
	}
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	co.Close()
	t.Logf("this process: %+v", ci)
	groups, err := os.Getgroups()
	if err != nil {
		t.Fatal(err)
	}
	c := ci.Cred
	if ci.PID != os.Getpid() || ci.PID != pid || ci.Node != neutrino.LocalNode ||
		c.RUID != os.Getuid() || c.EUID != os.Geteuid() || c.RGID != os.Getgid() || c.EGID != os.Getegid() ||
		!sameSet(c.Groups, groups) {
		t.Errorf("ClientInfo of this process = %+v, want pid %d, node %d, uid %d, euid %d, gid %d, egid %d, groups %v",
			ci, os.Getpid(), neutrino.LocalNode, os.Getuid(), os.Geteuid(), os.Getgid(), os.Getegid(), groups)
	}

	if _, err := neutrino.ServerConnectionID(0x7ffffff0).ClientInfo(); err == nil {
		t.Error("ClientInfo of a server connection that does not exist succeeded")
	}

	if os.Geteuid() != 0 {
		t.Skip("not root: no client process of another user")
	}
	want := neutrino.Cred{RUID: 1000, EUID: 1000, SUID: 1000, RGID: 1000, EGID: 1000, SGID: 1000}
	var ids []uint32
	for g := 1001; g <= 1012; g++ {
		want.Groups = append(want.Groups, g)
		ids = append(ids, uint32(g))
	}
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), fmt.Sprintf("NTO2_CLIENTINFO_CLIENT=%d %d", os.Getpid(), ch.ID()))
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 1000, Gid: 1000, Groups: ids}}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ci, _, err = receive()
	if werr := cmd.Wait(); werr != nil || err != nil {
		t.Fatalf("client process: %v, receive: %v\n%s", werr, err, out.Bytes())
	}
	t.Logf("client process: %+v", ci)
	if ci.PID != cmd.Process.Pid || ci.Cred.RUID != want.RUID || ci.Cred.EUID != want.EUID || ci.Cred.SUID != want.SUID ||
		ci.Cred.RGID != want.RGID || ci.Cred.EGID != want.EGID || ci.Cred.SGID != want.SGID || !sameSet(ci.Cred.Groups, want.Groups) {
		t.Errorf("ClientInfo of the client process = %+v, want pid %d and %+v", ci, cmd.Process.Pid, want)
	}
}

// sameSet reports whether a and b hold the same numbers, in any order.
func sameSet(a, b []int) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(slices.Compact(a), slices.Compact(b))
}
