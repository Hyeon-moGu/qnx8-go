// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package neutrino

import (
	"unsafe"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/internal/nto"
)

// Cred holds the user and group IDs of a process (struct _cred_info).
type Cred struct {
	RUID, EUID, SUID int // real, effective and saved user ID
	RGID, EGID, SGID int // real, effective and saved group ID
	Groups           []int
}

// ClientInfo describes the process at the other end of a server
// connection (struct _client_info).
type ClientInfo struct {
	Node  NodeID
	PID   int
	SID   int    // session ID
	Flags uint32 // the _NTO_CI_* flags of sys/neutrino.h
	Cred  Cred
}

// clientInfoWords is the size in 32-bit words of a struct _client_info
// with room for _PROC_NGROUPS_MAX groups. That is the most groups a
// process can have on QNX 8.0 (sys/procmsg.h). sysconf(_SC_NGROUPS_MAX)
// reports the same number.
const clientInfoWords = (unsafe.Sizeof(nto.ClientInfo{}) + (nto.PROC_NGROUPS_MAX-nto.NGROUPS_MAX)*4 + 3) / 4

// ClientInfo returns the credentials of the client process of the server
// connection id, with ConnectClientInfo_r. Cred.Groups holds every
// supplementary group of the process. A server gets id from MsgInfo.SCOID
// of a message it received.
func (id ServerConnectionID) ClientInfo() (ClientInfo, error) {
	var buf [clientInfoWords]int32
	if e := nto.ConnectClientInfo(int32(id), unsafe.Pointer(&buf[0]), nto.PROC_NGROUPS_MAX); e != 0 {
		return ClientInfo{}, errnoErr("ConnectClientInfo", e)
	}
	ci := (*nto.ClientInfo)(unsafe.Pointer(&buf[0]))
	c := &ci.Cred
	info := ClientInfo{
		Node:  NodeID(ci.Nd),
		PID:   int(ci.Pid),
		SID:   int(ci.Sid),
		Flags: ci.Flags,
		Cred: Cred{
			RUID: int(c.Ruid), EUID: int(c.Euid), SUID: int(c.Suid),
			RGID: int(c.Rgid), EGID: int(c.Egid), SGID: int(c.Sgid),
		},
	}
	// The kernel fills in as many groups as were asked for, up to the
	// number the process has, and sets ngroups to that count.
	n := min(int(c.Ngroups), nto.PROC_NGROUPS_MAX)
	first := (unsafe.Offsetof(ci.Cred) + unsafe.Offsetof(c.Grouplist)) / 4
	info.Cred.Groups = make([]int, n)
	for i := range n {
		info.Cred.Groups[i] = int(buf[first+uintptr(i)])
	}
	return info, nil
}
