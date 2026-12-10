// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build ignore

/*
Input to cgo -godefs for the kernel and resource-manager interfaces of
QNX OS 8.0, taken from the headers of the QNX Software Development
Platform 8.0. scripts/gen-neutrino.sh runs, per architecture,

	GOOS=qnx GOARCH=amd64 CC=ntox86_64-gcc go tool cgo -godefs types_qnx.go
	GOOS=qnx GOARCH=arm64 CC=ntoaarch64-gcc go tool cgo -godefs -- -fsigned-char types_qnx.go

and writes ztypes_qnx_$GOARCH.go. Nothing in this package states a size,
an offset or a constant value by hand; qnx/tests/neutrino/sizes.c prints
the same layouts from C and TestLayout compares them on the target.
*/

package nto

/*
#include <devctl.h>
#include <dirent.h>
#include <fcntl.h>
#include <limits.h>
#include <sched.h>
#include <signal.h>
#include <stddef.h>
#include <time.h>
#include <unistd.h>
#include <sys/dispatch.h>
#include <sys/ftype.h>
#include <sys/iomsg.h>
#include <sys/neutrino.h>
#include <sys/netmgr.h>
#include <sys/pathmgr.h>
#include <sys/procmsg.h>
#include <sys/stat.h>
#include <sys/uio.h>
#include <sys/dcmd_chr.h>
#include <sys/dcmd_all.h>
#include <sys/iomgr.h>

// cgo turns the unions of struct sigevent into byte arrays. The Go code
// reads and writes the members of those unions at these offsets.
enum {
	sigev_notify_off   = offsetof(struct sigevent, sigev_notify),
	sigev_coid_off     = offsetof(struct sigevent, sigev_coid),
	sigev_handle_off   = offsetof(struct sigevent, sigev_handle),
	sigev_value_off    = offsetof(struct sigevent, sigev_value),
	sigev_code_off     = offsetof(struct sigevent, sigev_code),
	sigev_priority_off = offsetof(struct sigevent, sigev_priority),
	dirent_name_off    = offsetof(struct dirent, d_name),
};
*/
import "C"

// Kernel structures (sys/neutrino.h, sys/dispatch.h, signal.h).

// MsgInfo is struct _msg_info (the 64-bit form, struct _msg_info64).
type MsgInfo C.struct__msg_info

// MsgInfoHdr is struct _msg_info_hdr, the common head of the _msg_info
// forms, as carried in _IO_DUP.
type MsgInfoHdr C.struct__msg_info_hdr

// Pulse is struct _pulse.
type Pulse C.struct__pulse

// NameAttach is name_attach_t, returned by name_attach().
type NameAttach C.name_attach_t

// Sigset is sigset_t.
type Sigset C.sigset_t

// Sigevent is struct sigevent (sys/siginfo.h). Its members after
// sigev_notify are in unions. They are reached with the SIGEV_*_OFF
// offsets below.
type Sigevent C.struct_sigevent

// Iovec is struct iovec (iov_t), an element of the message vectors of
// MsgSendv, MsgReplyv, MsgReadv and MsgWritev.
type Iovec C.struct_iovec

// Dirent is struct dirent, the record a directory read
// (_IO_XTYPE_READDIR) returns. d_name follows at DIRENT_NAME_OFF.
type Dirent C.struct_dirent

// ClientInfo is struct _client_info, which ConnectClientInfo_r fills in.
// Its cred.grouplist has room for NGROUPS_MAX groups. ConnectClientInfo_r
// writes as many groups as it is asked for, up to the number the process
// has, so a caller that wants them all passes a larger buffer.
type ClientInfo C.struct__client_info

// CredInfo is struct _cred_info, the IDs of a client.
type CredInfo C.struct__cred_info

// ClientAble is struct _client_able, one ability that
// ConnectClientInfoAble checks.
type ClientAble C.struct__client_able

// Resource-manager messages (sys/iomsg.h) and replies.

type IoConnect C.struct__io_connect
type IoRead C.struct__io_read
type IoWrite C.struct__io_write
type IoStat C.struct__io_stat
type IoClose C.struct__io_close
type IoDup C.struct__io_dup
type IoDevctl C.struct__io_devctl
type IoLseek C.struct__io_lseek
type XtypeOffset C.struct__xtype_offset
type IoNotify C.struct__io_notify
type IoNotifyReply C.struct__io_notify_reply
type IoDevctlReply C.struct__io_devctl_reply
type IoChmod C.struct__io_chmod
type IoChown C.struct__io_chown
type Utimbuf32 C.struct___utimbuf32
type IoUtime C.struct__io_utime
type IoUtime64 C.struct__io_utime64
type IoPathconf C.struct__io_pathconf

// Stat is struct stat, which on QNX 8.0 64-bit targets is the
// _STAT_FORM_T64_2008 layout (sys/stat.h).
type Stat C.struct_stat

// Stat64_2008 is struct __stat_t64_2008, the form a _IO_STAT request with
// format _STAT_FORM_T64_2008 asks for.
type Stat64_2008 C.struct___stat_t64_2008

// SchedParam is struct sched_param (sched.h), of SchedGet and SchedSet.
type SchedParam C.struct_sched_param

const (
	// Channel flags (ChannelCreate).
	NTO_CHF_FIXED_PRIORITY  = C._NTO_CHF_FIXED_PRIORITY
	NTO_CHF_UNBLOCK         = C._NTO_CHF_UNBLOCK
	NTO_CHF_THREAD_DEATH    = C._NTO_CHF_THREAD_DEATH
	NTO_CHF_DISCONNECT      = C._NTO_CHF_DISCONNECT
	NTO_CHF_NET_MSG         = C._NTO_CHF_NET_MSG
	NTO_CHF_SENDER_LEN      = C._NTO_CHF_SENDER_LEN
	NTO_CHF_COID_DISCONNECT = C._NTO_CHF_COID_DISCONNECT
	NTO_CHF_REPLY_LEN       = C._NTO_CHF_REPLY_LEN
	NTO_CHF_PRIVATE         = C._NTO_CHF_PRIVATE
	NTO_CHF_MSG_PAUSING     = C._NTO_CHF_MSG_PAUSING
	NTO_CHF_INHERIT_RUNMASK = C._NTO_CHF_INHERIT_RUNMASK
	NTO_CHF_UNBLOCK_TIMER   = C._NTO_CHF_UNBLOCK_TIMER

	// Scheduling (SchedSet): keep the policy.
	SCHED_NOCHANGE = C.SCHED_NOCHANGE

	// Connection flags and indexes (ConnectAttach).
	NTO_COF_CLOEXEC    = C._NTO_COF_CLOEXEC
	NTO_SIDE_CHANNEL   = C._NTO_SIDE_CHANNEL
	ND_LOCAL_NODE      = C.ND_LOCAL_NODE
	NTO_MI_UNBLOCK_REQ = C._NTO_MI_UNBLOCK_REQ

	// Client information (ConnectClientInfo_r, ConnectDupFd_r).
	NTO_CI_UNABLE      = C._NTO_CI_UNABLE
	NTO_CI_LOADER      = C._NTO_CI_LOADER
	NTO_CI_FULL_GROUPS = C._NTO_CI_FULL_GROUPS
	NGROUPS_MAX        = C.NGROUPS_MAX
	PROC_NGROUPS_MAX   = C._PROC_NGROUPS_MAX
	NTO_DUPFD_VERIFY   = C._NTO_DUPFD_VERIFY

	// Timeouts (TimerTimeout).
	NTO_TIMEOUT_RECEIVE = C._NTO_TIMEOUT_RECEIVE
	NTO_TIMEOUT_SEND    = C._NTO_TIMEOUT_SEND
	NTO_TIMEOUT_REPLY   = C._NTO_TIMEOUT_REPLY
	CLOCK_MONOTONIC     = C.CLOCK_MONOTONIC

	// Signal masks.
	SIG_BLOCK   = C.SIG_BLOCK
	SIG_SETMASK = C.SIG_SETMASK

	// Events (sys/siginfo.h, sys/neutrino.h).
	SIGEV_PULSE                   = C.SIGEV_PULSE
	SIGEV_TYPE_MASK               = C.SIGEV_TYPE_MASK
	SIGEV_FLAG_UPDATEABLE         = C.SIGEV_FLAG_UPDATEABLE
	SIGEV_FLAG_CODE_UPDATEABLE    = C.SIGEV_FLAG_CODE_UPDATEABLE
	SIGEV_FLAG_HANDLE             = C.SIGEV_FLAG_HANDLE
	SIGEV_PULSE_PRIO_INHERIT      = C.SIGEV_PULSE_PRIO_INHERIT
	NTO_REGEVENT_ALLOW_ANY_SERVER = C._NTO_REGEVENT_ALLOW_ANY_SERVER
	SIGEV_NOTIFY_OFF              = C.sigev_notify_off
	SIGEV_COID_OFF                = C.sigev_coid_off
	SIGEV_HANDLE_OFF              = C.sigev_handle_off
	SIGEV_VALUE_OFF               = C.sigev_value_off
	SIGEV_CODE_OFF                = C.sigev_code_off
	SIGEV_PRIORITY_OFF            = C.sigev_priority_off

	// Pulse codes.
	PULSE_CODE_UNBLOCK       = C._PULSE_CODE_UNBLOCK
	PULSE_CODE_DISCONNECT    = C._PULSE_CODE_DISCONNECT
	PULSE_CODE_THREADDEATH   = C._PULSE_CODE_THREADDEATH
	PULSE_CODE_COIDDEATH     = C._PULSE_CODE_COIDDEATH
	PULSE_CODE_UNBLOCK_TIMER = C._PULSE_CODE_UNBLOCK_TIMER
	PULSE_CODE_MINAVAIL      = C._PULSE_CODE_MINAVAIL
	PULSE_CODE_MAXAVAIL      = C._PULSE_CODE_MAXAVAIL

	// name_attach.
	NAME_FLAG_ATTACH_GLOBAL = C.NAME_FLAG_ATTACH_GLOBAL

	// I/O message types and connect subtypes.
	IO_BASE                  = C._IO_BASE
	IO_MAX                   = C._IO_MAX
	IO_CONNECT               = C._IO_CONNECT
	IO_READ                  = C._IO_READ
	IO_WRITE                 = C._IO_WRITE
	IO_STAT                  = C._IO_STAT
	IO_DEVCTL                = C._IO_DEVCTL
	IO_LSEEK                 = C._IO_LSEEK
	IO_DUP                   = C._IO_DUP
	IO_CLOSE                 = C._IO_CLOSE
	IO_READ64                = C._IO_READ64
	IO_WRITE64               = C._IO_WRITE64
	IO_NOTIFY                = C._IO_NOTIFY
	IO_CHMOD                 = C._IO_CHMOD
	IO_CHOWN                 = C._IO_CHOWN
	IO_UTIME                 = C._IO_UTIME
	IO_UTIME64               = C._IO_UTIME64
	IO_CONNECT_COMBINE       = C._IO_CONNECT_COMBINE
	IO_CONNECT_COMBINE_CLOSE = C._IO_CONNECT_COMBINE_CLOSE
	IO_CONNECT_OPEN          = C._IO_CONNECT_OPEN
	IO_CONNECT_UNLINK        = C._IO_CONNECT_UNLINK
	IO_CONNECT_RENAME        = C._IO_CONNECT_RENAME
	IO_CONNECT_MKNOD         = C._IO_CONNECT_MKNOD
	IO_CONNECT_READLINK      = C._IO_CONNECT_READLINK
	IO_CONNECT_LINK          = C._IO_CONNECT_LINK
	IO_CONNECT_EXTRA_RENAME  = C._IO_CONNECT_EXTRA_RENAME
	IO_PATHCONF              = C._IO_PATHCONF
	IO_FLAG_RD               = C._IO_FLAG_RD
	IO_FLAG_WR               = C._IO_FLAG_WR
	IO_FLAG_EX               = C._IO_FLAG_EX
	IO_FLAG_MASK             = C._IO_FLAG_MASK
	IO_XTYPE_NONE            = C._IO_XTYPE_NONE
	IO_XTYPE_OFFSET          = C._IO_XTYPE_OFFSET
	IO_XTYPE_READDIR         = C._IO_XTYPE_READDIR
	IO_XTYPE_MASK            = C._IO_XTYPE_MASK
	IO_CONNECT_EFLAG_DIR     = C._IO_CONNECT_EFLAG_DIR
	IO_CONNECT_EFLAG_DOT     = C._IO_CONNECT_EFLAG_DOT
	IO_CONNECT_EFLAG_DOTDOT  = C._IO_CONNECT_EFLAG_DOTDOT
	DIRENT_NAME_OFF          = C.dirent_name_off
	STAT_FORM_UNSET          = C._STAT_FORM_UNSET
	STAT_FORM_T64_2008       = C._STAT_FORM_T64_2008
	DCMD_CHR_ISATTY          = C.DCMD_CHR_ISATTY
	DCMD_ALL_GETFLAGS        = C.DCMD_ALL_GETFLAGS
	DCMD_ALL_SETFLAGS        = C.DCMD_ALL_SETFLAGS

	// The direction bits of a devctl command (devctl.h). The size of the
	// data is in the bits above DEVDIR_CMD_MASK and below the direction.
	DEVDIR_TO       = C.DEVDIR_TO
	DEVDIR_FROM     = C.DEVDIR_FROM
	DEVDIR_CMD_MASK = C.DEVDIR_CMD_MASK

	// Limits (limits.h).
	LINK_MAX    = C.LINK_MAX
	SYMLOOP_MAX = C.SYMLOOP_MAX

	// pathconf(2) names (confname.h).
	PC_LINK_MAX           = C._PC_LINK_MAX
	PC_NO_TRUNC           = C._PC_NO_TRUNC
	PC_CHOWN_RESTRICTED   = C._PC_CHOWN_RESTRICTED
	PC_ASYNC_IO           = C._PC_ASYNC_IO
	PC_PRIO_IO            = C._PC_PRIO_IO
	PC_SYNC_IO            = C._PC_SYNC_IO
	PC_SYMLOOP_MAX        = C._PC_SYMLOOP_MAX
	PC_LINK_DIR           = C._PC_LINK_DIR
	PC_ALLOC_SIZE_MIN     = C._PC_ALLOC_SIZE_MIN
	PC_REC_INCR_XFER_SIZE = C._PC_REC_INCR_XFER_SIZE
	PC_REC_MAX_XFER_SIZE  = C._PC_REC_MAX_XFER_SIZE
	PC_REC_MIN_XFER_SIZE  = C._PC_REC_MIN_XFER_SIZE
	PC_REC_XFER_ALIGN     = C._PC_REC_XFER_ALIGN

	// I/O notification (sys/iomgr.h).
	NOTIFY_ACTION_TRANARM = C._NOTIFY_ACTION_TRANARM
	NOTIFY_ACTION_CONDARM = C._NOTIFY_ACTION_CONDARM
	NOTIFY_ACTION_POLL    = C._NOTIFY_ACTION_POLL
	NOTIFY_ACTION_POLLARM = C._NOTIFY_ACTION_POLLARM
	NOTIFY_ACTION_EDGEARM = C._NOTIFY_ACTION_EDGEARM
	NOTIFY_ACTION_MASK    = C._NOTIFY_ACTION_MASK
	NOTIFY_COND_INPUT     = C._NOTIFY_COND_INPUT
	NOTIFY_COND_OUTPUT    = C._NOTIFY_COND_OUTPUT
	NOTIFY_COND_OBAND     = C._NOTIFY_COND_OBAND
	NOTIFY_COND_EXTEN     = C._NOTIFY_COND_EXTEN
	NOTIFY_CONDE_RDNORM   = C._NOTIFY_CONDE_RDNORM
	NOTIFY_CONDE_WRNORM   = C._NOTIFY_CONDE_WRNORM
	SIGEV_NONE            = C.SIGEV_NONE

	// Path names (pathmgr_link).
	FTYPE_ANY           = C._FTYPE_ANY
	PATHMGR_FLAG_SELF   = C.PATHMGR_FLAG_SELF
	PATHMGR_FLAG_DIR    = C.PATHMGR_FLAG_DIR
	PATHMGR_FLAG_OPAQUE = C.PATHMGR_FLAG_OPAQUE

	// open(2) flags, file modes and lseek(2) origins.
	O_ACCMODE   = C.O_ACCMODE
	O_RDONLY    = C.O_RDONLY
	O_WRONLY    = C.O_WRONLY
	O_RDWR      = C.O_RDWR
	O_APPEND    = C.O_APPEND
	O_NONBLOCK  = C.O_NONBLOCK
	UTIME_NOW   = C.UTIME_NOW
	UTIME_OMIT  = C.UTIME_OMIT
	O_CREAT     = C.O_CREAT
	O_EXCL      = C.O_EXCL
	O_TRUNC     = C.O_TRUNC
	O_DIRECTORY = C.O_DIRECTORY
	O_REALIDS   = C.O_REALIDS
	S_IFMT      = C.S_IFMT
	S_IFREG     = C.S_IFREG
	S_IFCHR     = C.S_IFCHR
	S_IFDIR     = C.S_IFDIR
	SEEK_SET    = C.SEEK_SET
	SEEK_CUR    = C.SEEK_CUR
	SEEK_END    = C.SEEK_END
)
