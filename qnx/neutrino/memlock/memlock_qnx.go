// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package memlock

import (
	"os"
	"strconv"
	"strings"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/internal/nto"
)

// Flags are the flags of LockAll (MCL_* in sys/mman.h).
type Flags int

const (
	// Current is MCL_CURRENT: lock the pages mapped now.
	Current Flags = nto.MCL_CURRENT
	// Future is MCL_FUTURE: lock the pages mapped later.
	Future Flags = nto.MCL_FUTURE
)

func (f Flags) String() string {
	var s []string
	if f&Current != 0 {
		s = append(s, "MCL_CURRENT")
	}
	if f&Future != 0 {
		s = append(s, "MCL_FUTURE")
	}
	if r := f &^ (Current | Future); r != 0 || len(s) == 0 {
		s = append(s, "0x"+strconv.FormatInt(int64(r), 16))
	}
	return strings.Join(s, "|")
}

// LockAll locks the address space of the process (mlockall). f is
// Current, Future or both. Other flags, and none, fail with EINVAL. A
// process without the privilege gets EPERM (see the package
// documentation). The memory in use does not change (TestLockAll).
func LockAll(f Flags) error {
	if e := nto.Mlockall(int32(f)); e != 0 {
		return os.NewSyscallError("mlockall", e)
	}
	return nil
}

// UnlockAll unlocks the address space of the process (munlockall). It
// needs no privilege.
func UnlockAll() error {
	if e := nto.Munlockall(); e != 0 {
		return os.NewSyscallError("munlockall", e)
	}
	return nil
}
