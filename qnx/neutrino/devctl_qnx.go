// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package neutrino

import (
	"fmt"
	"math"
	"syscall"
	"time"

	"github.com/Hyeon-moGu/qnx8-go/qnx/neutrino/internal/nto"
)

// Devctl sends the device control command dcmd to the resource manager
// that serves fd, with devctl() of the C library. fd is a file
// descriptor, or a connection ID, since devctl sends one _IO_DEVCTL
// message on it (qnx/tests/neutrino/devctlfacts.c, "wire"). For an
// *os.File, call Devctl in the Control method of its SyscallConn, which
// keeps the descriptor open during the call.
//
// If dcmd has DevdirTo, the server receives data. If it has DevdirFrom,
// the server's answer is written into data. The size given to the server
// is len(data), whatever size dcmd holds, as with devctl. data may be nil.
// info is the dev_info of the server's answer.
//
// devctl returns an error number and does not set errno. A server's error
// is returned as an error wrapping its errno. The C library turns ENOSYS
// into ENOTTY, so ENOTTY also means that the server does not handle
// devctl at all ("return" and "enosys"). A server that replies with a
// status other than 0 makes devctl fail. Devctl then returns a
// *DevctlStatusError with that status ("reply-status").
//
// Devctl blocks and handles signals as Send does: the thread of the
// calling goroutine blocks in the kernel while the scheduler runs other
// goroutines, and signals are blocked on that thread for the duration of
// the call. On a channel without _NTO_CHF_UNBLOCK a signal would
// otherwise end devctl with EINTR after the server has received the
// command, and the server's answer would be lost ("eintr"). With the
// signals blocked, an EINTR from Devctl comes from the server. Devctl
// waits until the server answers. DevctlTimeout sets a limit.
//
// A Devctl that succeeds does not allocate.
func Devctl(fd int, dcmd uint32, data []byte) (info int, err error) {
	if fd < 0 || fd > math.MaxInt32 {
		return 0, errnoErr("devctl", syscall.EBADF)
	}
	var v int32
	r := nto.Devctl(int32(fd), dcmd, nto.Bytes(data), len(data), &v, &nto.BlockSignals, 0, 0)
	return devctlResult("devctl", r, v)
}

// DevctlTimeout is Devctl with a timeout, armed with TimerTimeout as for
// Connection.SendTimeout. devctl sends its message with the first kernel
// call it makes, so the timeout applies to it ("timeout"). A timeout
// means what it means for SendTimeout. Before the server has received the
// command, the command is not delivered and the error wraps ETIMEDOUT.
// A server whose channel has _NTO_CHF_UNBLOCK, as a Server of package
// resmgr has, and that has received the command is told of the timeout
// and decides the answer. DevctlTimeout returns when that server
// answers. A Devctler of package resmgr sees its context cancelled.
func DevctlTimeout(fd int, dcmd uint32, data []byte, d time.Duration) (info int, err error) {
	if fd < 0 || fd > math.MaxInt32 {
		return 0, errnoErr("devctl", syscall.EBADF)
	}
	var v int32
	r := nto.Devctl(int32(fd), dcmd, nto.Bytes(data), len(data), &v, &nto.BlockSignals, nto.NTO_TIMEOUT_SEND|nto.NTO_TIMEOUT_REPLY, timeoutNS(d))
	return devctlResult("devctl", r, v)
}

// DevctlV is Devctl with the data gathered from the parts of send and the
// answer scattered into the parts of recv, in order (devctlv). devctlv
// sends the parts of send and receives into the parts of recv even when
// dcmd has no direction bits. The size given to the server is the larger
// of the two totals ("devctlv"). Signals are blocked as for Devctl, and
// DevctlV waits until the server answers.
func DevctlV(fd int, dcmd uint32, send, recv [][]byte) (info int, err error) {
	if fd < 0 || fd > math.MaxInt32 {
		return 0, errnoErr("devctlv", syscall.EBADF)
	}
	var sa, ra [maxStackParts]nto.Iovec
	s, rv := iovecs(&sa, send), iovecs(&ra, recv)
	var v int32
	r := nto.Devctlv(int32(fd), dcmd, first(s), len(s), first(rv), len(rv), &v, &nto.BlockSignals, 0, 0)
	return devctlResult("devctlv", r, v)
}

// A DevctlStatusError is the error of a Devctl whose server replied with
// a status other than 0. A server that fails a command replies with an
// error instead, which Devctl returns as an errno.
type DevctlStatusError struct {
	Status int // the status of the reply
}

func (e *DevctlStatusError) Error() string {
	return fmt.Sprintf("neutrino: devctl: the server replied with status %d", e.Status)
}

// devctlResult decodes the result r of devctl or devctlv, and the
// dev_info v it filled in.
func devctlResult(op string, r, v int32) (int, error) {
	switch {
	case r == 0:
		return int(v), nil
	case r > 0:
		return 0, errnoErr(op, syscall.Errno(r))
	}
	return 0, &DevctlStatusError{Status: int(-int64(r))}
}

// A DevctlClass is the class of a devctl command, one of the _DCMD_*
// values of devctl.h. DcmdMisc is the class for commands that are not
// defined by QNX.
type DevctlClass uint8

// The classes of devctl.h.
const (
	DcmdAll       DevctlClass = nto.DCMD_ALL       // _DCMD_ALL, the commands of every resource manager
	DcmdFsys      DevctlClass = nto.DCMD_FSYS      // _DCMD_FSYS, also _DCMD_BLK
	DcmdChr       DevctlClass = nto.DCMD_CHR       // _DCMD_CHR
	DcmdNet       DevctlClass = nto.DCMD_NET       // _DCMD_NET
	DcmdMisc      DevctlClass = nto.DCMD_MISC      // _DCMD_MISC
	DcmdIP        DevctlClass = nto.DCMD_IP        // _DCMD_IP
	DcmdMixer     DevctlClass = nto.DCMD_MIXER     // _DCMD_MIXER
	DcmdProc      DevctlClass = nto.DCMD_PROC      // _DCMD_PROC
	DcmdMem       DevctlClass = nto.DCMD_MEM       // _DCMD_MEM
	DcmdInput     DevctlClass = nto.DCMD_INPUT     // _DCMD_INPUT
	DcmdCam       DevctlClass = nto.DCMD_CAM       // _DCMD_CAM
	DcmdUSB       DevctlClass = nto.DCMD_USB       // _DCMD_USB
	DcmdMedia     DevctlClass = nto.DCMD_MEDIA     // _DCMD_MEDIA
	DcmdCamSim    DevctlClass = nto.DCMD_CAM_SIM   // _DCMD_CAM_SIM
	DcmdMemclass  DevctlClass = nto.DCMD_MEMCLASS  // _DCMD_MEMCLASS
	DcmdPartition DevctlClass = nto.DCMD_PARTITION // _DCMD_PARTITION
	DcmdFsevmgr   DevctlClass = nto.DCMD_FSEVMGR   // _DCMD_FSEVMGR
)

// The direction bits of a devctl command (DEVDIR_* of devctl.h).
// DevdirTo sends data to the server, DevdirFrom asks for data back.
const (
	DevdirNone   uint32 = nto.DEVDIR_NONE
	DevdirTo     uint32 = nto.DEVDIR_TO
	DevdirFrom   uint32 = nto.DEVDIR_FROM
	DevdirToFrom uint32 = nto.DEVDIR_TOFROM
)

// DevctlMaxSize is the largest data size a command can hold. A larger
// size would run into the direction bits.
const DevctlMaxSize = int(^uint32(nto.DEVDIR_TOFROM) / nto.DCMD_SIZE_UNIT)

// Commands of sys/dcmd_all.h. A file of the file system and a Server of
// package resmgr answer both (TestDevctlQNX, TestDevctlClient of
// resmgr). The C headers give them as int, and here they are uint32, as
// dcmd is.
const (
	// DcmdAllGetFlags gets the file status flags of the open as an int:
	// the access mode and flags such as O_APPEND.
	DcmdAllGetFlags uint32 = nto.DCMD_ALL_GETFLAGS & 0xffffffff
	// DcmdAllSetFlags sets the file status flags from an int.
	DcmdAllSetFlags uint32 = nto.DCMD_ALL_SETFLAGS & 0xffffffff
)

// devctlRaw is __DIO_RAW(class, cmd, size, dir) of devctl.h.
func devctlRaw(class DevctlClass, cmd uint8, size int, dir uint32) uint32 {
	if size < 0 || size > DevctlMaxSize {
		panic(fmt.Sprintf("neutrino: devctl command size %d out of range", size))
	}
	return uint32(size)*nto.DCMD_SIZE_UNIT + uint32(class)*nto.DCMD_CLASS_UNIT + uint32(cmd) + dir
}

// DevctlNone is __DION(class, cmd), a command without data.
func DevctlNone(class DevctlClass, cmd uint8) uint32 {
	return devctlRaw(class, cmd, 0, DevdirNone)
}

// DevctlFrom is __DIOF(class, cmd, data), a command whose data comes from
// the server. size is the size of the data, sizeof(data) in C. It panics
// if size is negative or larger than DevctlMaxSize.
func DevctlFrom(class DevctlClass, cmd uint8, size int) uint32 {
	return devctlRaw(class, cmd, size, DevdirFrom)
}

// DevctlTo is __DIOT(class, cmd, data), a command whose data goes to the
// server. size is as for DevctlFrom.
func DevctlTo(class DevctlClass, cmd uint8, size int) uint32 {
	return devctlRaw(class, cmd, size, DevdirTo)
}

// DevctlToFrom is __DIOTF(class, cmd, data), a command whose data goes to
// the server and comes back. size is as for DevctlFrom.
func DevctlToFrom(class DevctlClass, cmd uint8, size int) uint32 {
	return devctlRaw(class, cmd, size, DevdirToFrom)
}

// DevctlCommand returns the class and the command number of dcmd. Together
// they are get_device_command(dcmd) of devctl.h.
func DevctlCommand(dcmd uint32) (DevctlClass, uint8) {
	c := dcmd & nto.DEVDIR_CMD_MASK
	return DevctlClass(c / nto.DCMD_CLASS_UNIT), uint8(c % nto.DCMD_CLASS_UNIT)
}

// DevctlSize is get_device_size(dcmd), the data size the command holds.
func DevctlSize(dcmd uint32) int {
	return int((dcmd &^ DevdirToFrom) / nto.DCMD_SIZE_UNIT)
}

// DevctlDirection is get_device_direction(dcmd), the direction bits of the
// command.
func DevctlDirection(dcmd uint32) uint32 {
	return dcmd & DevdirToFrom
}
