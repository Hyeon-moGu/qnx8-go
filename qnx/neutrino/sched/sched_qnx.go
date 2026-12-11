// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package sched

import (
	"os"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"unsafe"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/internal/nto"
)

// Policy is a scheduling policy (SCHED_* in sched.h).
type Policy int

const (
	FIFO       Policy = nto.SCHED_FIFO  // SCHED_FIFO
	RoundRobin Policy = nto.SCHED_RR    // SCHED_RR
	Other      Policy = nto.SCHED_OTHER // SCHED_OTHER
	// Sporadic is SCHED_SPORADIC. Get reports it. Set gives a thread this
	// policy only if it has it already, because Set does not take the
	// budget and replenishment parameters that it needs. Without them
	// SchedSet fails with EINVAL (TestSetLimits).
	Sporadic Policy = nto.SCHED_SPORADIC
)

func (p Policy) String() string {
	switch p {
	case FIFO:
		return "FIFO"
	case RoundRobin:
		return "RR"
	case Other:
		return "OTHER"
	case Sporadic:
		return "SPORADIC"
	}
	return "Policy(" + strconv.Itoa(int(p)) + ")"
}

// Param is the scheduling of a thread.
type Param struct {
	Policy   Policy
	Priority int // the priority set for the thread (sched_priority)
	// Current is the priority the thread runs at (sched_curpriority). It
	// differs from Priority while the thread has taken another priority,
	// for example that of a client whose message it received.
	Current int
}

func errnoErr(op string, e syscall.Errno) error {
	return os.NewSyscallError(op, e)
}

// Get returns the scheduling of the calling thread. It is SchedGet_r for
// the calling thread.
func Get() (Param, error) {
	var sp nto.SchedParam
	pol, e := nto.SchedGet(0, 0, &sp)
	if e != 0 {
		return Param{}, errnoErr("SchedGet", e)
	}
	return Param{Policy(pol), int(sp.Priority), int(sp.Curpriority)}, nil
}

// Set gives the calling thread policy p and the priority. It is
// SchedSet_r for the calling thread. The other parameters of the thread
// stay as they are.
//
// Set is for a goroutine that is locked to its thread
// (runtime.LockOSThread). Without the lock the goroutine may go on on
// another thread, and the thread keeps the priority for whatever goroutine
// runs on it next. Run does the locking and gives the thread back its
// values. To run a whole program at a priority, start it at that priority,
// for example with "on -p".
//
// The priority must lie in PriorityRange(p). Below that range Set fails
// with EINVAL. Above it Set fails with EINVAL in a process of root and
// with EPERM in a process of another user, whose range ends at 63
// (TestSetLimits). Errors wrap a syscall.Errno.
func Set(p Policy, priority int) error {
	// The kernel reads the priority as 16 bits and takes flags from the
	// bits above them (SCHED_PRIO_LIMIT_* in sched.h).
	if priority < 0 || priority > 0xffff {
		return errnoErr("SchedSet", syscall.EINVAL)
	}
	var sp nto.SchedParam
	if _, e := nto.SchedGet(0, 0, &sp); e != 0 {
		return errnoErr("SchedGet", e)
	}
	sp.Priority = int32(priority)
	if e := nto.SchedSet(0, 0, int32(p), &sp); e != 0 {
		return errnoErr("SchedSet", e)
	}
	return nil
}

// PriorityRange returns the lowest and the highest priority that this
// process may give a thread with policy p. They are
// sched_get_priority_min and sched_get_priority_max, which take the
// privileges of the process into account (TestPriorityRange).
func PriorityRange(p Policy) (min, max int, err error) {
	lo, e := nto.SchedGetPriorityMin(int32(p))
	if e != 0 {
		return 0, 0, errnoErr("sched_get_priority_min", e)
	}
	hi, e := nto.SchedGetPriorityMax(int32(p))
	if e != 0 {
		return 0, 0, errnoErr("sched_get_priority_max", e)
	}
	return int(lo), int(hi), nil
}

// Run calls f on the calling goroutine, locked to its thread, with the
// thread at policy p and the priority. When f returns or panics, Run gives
// the thread back the policy and the priority it had, and unlocks the
// goroutine. Only the calling goroutine runs at that priority. The
// goroutines that f starts run on other threads, at their priorities (see
// the package documentation).
//
// If the thread cannot be given p and the priority, Run returns the error
// of Set and does not call f. If the thread cannot be restored, Run
// returns that error and leaves the goroutine locked. The goroutine then
// keeps its thread, and the runtime ends the thread when the goroutine
// ends, so no other goroutine runs at the priority.
func Run(p Policy, priority int, f func()) (err error) {
	runtime.LockOSThread()
	var old nto.SchedParam
	pol, e := nto.SchedGet(0, 0, &old)
	if e != 0 {
		runtime.UnlockOSThread()
		return errnoErr("SchedGet", e)
	}
	if err := Set(p, priority); err != nil {
		runtime.UnlockOSThread()
		return err
	}
	defer func() {
		if e := nto.SchedSet(0, 0, pol, &old); e != 0 {
			err = errnoErr("SchedSet", e)
			return
		}
		runtime.UnlockOSThread()
	}()
	f()
	return nil
}

// The runmask functions pass ThreadCtl a struct _thread_runmask
// (sys/neutrino.h): an int with the number of words per mask, then the
// runmask and the inherit mask with that many unsigned words each, one bit
// per CPU. The number of words is RMSK_SIZE of the number of CPUs, as the
// runtime computes it too. TestLayoutSlog2 (internal/nto) checks that int
// and unsigned are 32 bits. A uint64 holds the masks of up to 64 CPUs.
const maxMaskWords = 2

var maskWords = sync.OnceValues(func() (int, error) {
	n, e := nto.Sysconf(nto.SC_NPROCESSORS_CONF)
	if e != 0 {
		return 0, errnoErr("sysconf", e)
	}
	w := int((n + 31) / 32)
	if w < 1 || w > maxMaskWords {
		return 0, errnoErr("sysconf", syscall.ENOTSUP)
	}
	return w, nil
})

// runmask sets the runmask of the calling thread to set, or only reads it
// if set is 0. It leaves the inherit mask alone and returns the runmask
// the thread had.
func runmask(set uint64) (uint64, error) {
	words, err := maskWords()
	if err != nil {
		return 0, err
	}
	var m [1 + 2*maxMaskWords]uint32
	m[0] = uint32(words)
	run := m[1 : 1+words]
	inMask := false
	for i := range run {
		run[i] = uint32(set >> (32 * i))
		inMask = inMask || run[i] != 0
	}
	// The inherit mask, m[1+words:], stays zero, which leaves it as it is.
	// A runmask of zero would only read, so a mask to set must have a bit
	// in the words passed.
	if set != 0 && !inMask {
		return 0, errnoErr("ThreadCtl", syscall.EINVAL)
	}
	if e := nto.ThreadCtl(nto.NTO_TCTL_RUNMASK_GET_AND_SET_INHERIT, unsafe.Pointer(&m)); e != 0 {
		return 0, errnoErr("ThreadCtl", e)
	}
	var old uint64
	for i, w := range run {
		old |= uint64(w) << (32 * i)
	}
	return old, nil
}

// RunMask returns the runmask of the calling thread: the CPUs it may run
// on, bit n for CPU n. It reads the mask with
// ThreadCtl(_NTO_TCTL_RUNMASK_GET_AND_SET_INHERIT) and supports systems
// with up to 64 CPUs. On others it fails with ENOTSUP.
func RunMask() (uint64, error) {
	return runmask(0)
}

// SetRunMask sets the runmask of the calling thread and returns the
// runmask it had. Bits for CPUs the system does not have are ignored, and
// a mask without a CPU of the system fails with EINVAL. The inherit mask
// is left as it was (TestRunMask). Errors wrap a syscall.Errno.
//
// On the 4-CPU QEMU targets QNX 8.0 accepts each single CPU and all CPUs
// as a runmask. Every mask of two or three CPUs fails with EINVAL (the
// log of TestRunMask).
//
// The mask is that of the thread the goroutine runs on. Call SetRunMask
// from a goroutine that is locked to its thread (runtime.LockOSThread),
// or the goroutine may go on on another thread and leave the mask to
// whatever runs on this one.
func SetRunMask(mask uint64) (old uint64, err error) {
	if mask == 0 {
		return 0, errnoErr("ThreadCtl", syscall.EINVAL)
	}
	return runmask(mask)
}

// CPU returns the number of the CPU that the calling thread runs on
// (SchedGetCpuNum). The answer may be out of date when it arrives, unless
// the runmask of the thread holds one CPU.
func CPU() int {
	return int(nto.SchedGetCpuNum())
}
