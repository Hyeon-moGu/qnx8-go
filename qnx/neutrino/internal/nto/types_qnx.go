// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build ignore

/*
Input to cgo -godefs for the kernel, resource-manager, scheduling, slog2,
timer and memory-locking interfaces of QNX OS 8.0, taken from the headers
of the QNX Software Development Platform 8.0. scripts/gen-neutrino.sh
runs, per architecture,

	GOOS=qnx GOARCH=amd64 CC=ntox86_64-gcc go tool cgo -godefs types_qnx.go
	GOOS=qnx GOARCH=arm64 CC=ntoaarch64-gcc go tool cgo -godefs -- -fsigned-char types_qnx.go

and writes ztypes_qnx_$GOARCH.go. Nothing in this package states a size,
an offset or a constant value by hand. qnx/tests/neutrino/sizes.c prints
the same layouts from C, and TestLayout compares them on the target. The
slog2 and runmask layouts come with their sizes and offsets from the C
compiler, which TestLayoutSlog2 compares. So do the timer, clock and
system page layouts, which TestLayoutTimer compares. The devctl commands
come with samples made by the macros of devctl.h, which
TestDevctlConstants builds again.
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
#include <sys/slog2.h>
#include <dlfcn.h>
#include <sys/mman.h>
#include <sys/syspage.h>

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

// The layouts below are not printed by qnx/tests/neutrino/sizes.c.
// TestLayoutSlog2 compares these numbers of the C compiler with the Go
// types. struct _thread_runmask is only its int size member. The runmask
// and the inherit mask follow it as arrays of unsigned.
enum {
	slog2_set_size          = sizeof(slog2_buffer_set_config_t),
	slog2_set_num_off       = offsetof(slog2_buffer_set_config_t, num_buffers),
	slog2_set_name_off      = offsetof(slog2_buffer_set_config_t, buffer_set_name),
	slog2_set_verbosity_off = offsetof(slog2_buffer_set_config_t, verbosity_level),
	slog2_set_config_off    = offsetof(slog2_buffer_set_config_t, buffer_config),
	slog2_set_retries_off   = offsetof(slog2_buffer_set_config_t, max_retries),
	slog2_buf_size          = sizeof(slog2_buffer_config_t),
	slog2_buf_name_off      = offsetof(slog2_buffer_config_t, buffer_name),
	slog2_buf_pages_off     = offsetof(slog2_buffer_config_t, num_pages),
	slog2_handle_size       = sizeof(slog2_buffer_t),
	thread_runmask_size     = sizeof(struct _thread_runmask),
	runmask_word_size       = sizeof(unsigned),
};

// The layouts of packages timer and memlock, compared by TestLayoutTimer.
// RTLD_DEFAULT is a pointer constant, ((void *) -2). The system page is
// struct syspage_entry. Its member qtime tells where struct qtime_entry
// lies in the page.
enum {
	rtld_default            = (long)RTLD_DEFAULT,
	timer_t_size            = sizeof(timer_t),
	clockid_t_size          = sizeof(clockid_t),
	timespec_size           = sizeof(struct timespec),
	timespec_nsec_off       = offsetof(struct timespec, tv_nsec),
	itimerspec_size         = sizeof(struct itimerspec),
	itimerspec_interval_off = offsetof(struct itimerspec, it_interval),
	itimer_size             = sizeof(struct _itimer),
	itimer_interval_off     = offsetof(struct _itimer, interval_nsec),
	timer_info_size         = sizeof(struct _timer_info),
	timer_info_otime_off    = offsetof(struct _timer_info, otime),
	timer_info_flags_off    = offsetof(struct _timer_info, flags),
	timer_info_clockid_off  = offsetof(struct _timer_info, clockid),
	timer_info_overruns_off = offsetof(struct _timer_info, overruns),
	timer_info_event_off    = offsetof(struct _timer_info, event),
	clockperiod_size        = sizeof(struct _clockperiod),
	syspage_qtime_off       = offsetof(struct syspage_entry, qtime),
	syspage_info_size       = sizeof(syspage_entry_info),
	syspage_info_size_off   = offsetof(syspage_entry_info, entry_size),
	qtime_size              = sizeof(struct qtime_entry),
	qtime_cps_off           = offsetof(struct qtime_entry, cycles_per_sec),
	qtime_nsec_inc_off      = offsetof(struct qtime_entry, nsec_inc),
	qtime_flags_off         = offsetof(struct qtime_entry, flags),
	qtime_tick_cc_off       = offsetof(struct qtime_entry, tick_period_cc),
};

// devctl commands (devctl.h). __DIO_RAW(class, cmd, size, dir) adds the
// size times dcmd_size_unit, the class times dcmd_class_unit, the command
// and the direction bits. The samples are made by the macros of devctl.h,
// and TestDevctlConstants and the tests of package neutrino build them
// again in Go. They are unsigned, as the commands are in Go.
enum {
	dcmd_size_unit  = __DIO_RAW(0, 0, 1, DEVDIR_NONE),
	dcmd_class_unit = __DIO_RAW(1, 0, 0, DEVDIR_NONE),
};
#define dcmd_sample_none        ((unsigned)__DION(_DCMD_FSEVMGR, 0xff))
#define dcmd_sample_from        ((unsigned)__DIOF(_DCMD_ALL, 0x01, int))
#define dcmd_sample_to          ((unsigned)__DIOT(_DCMD_MISC, 0x52, char[16]))
#define dcmd_sample_tofrom      ((unsigned)__DIOTF(_DCMD_PROC, 0xfe, char[16383]))
#define dcmd_sample_tofrom_cmd  get_device_command(dcmd_sample_tofrom)
#define dcmd_sample_tofrom_size get_device_size(dcmd_sample_tofrom)
#define dcmd_sample_tofrom_dir  get_device_direction(dcmd_sample_tofrom)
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

// Slog2BufferSetConfig is slog2_buffer_set_config_t (sys/slog2.h), the
// argument of slog2_register.
type Slog2BufferSetConfig C.slog2_buffer_set_config_t

// Slog2BufferConfig is slog2_buffer_config_t, one buffer of a buffer set.
type Slog2BufferConfig C.slog2_buffer_config_t

// Timers, clocks and the system page (time.h, sys/neutrino.h,
// sys/syspage.h), for package timer.

// Timespec is struct timespec.
type Timespec C.struct_timespec

// Itimerspec is struct itimerspec, of timer_settime and timer_gettime.
type Itimerspec C.struct_itimerspec

// Itimer is struct _itimer, two times in nanoseconds.
type Itimer C.struct__itimer

// TimerInfo is struct _timer_info, which TimerInfo_r fills in.
type TimerInfo C.struct__timer_info

// Clockperiod is struct _clockperiod, of ClockPeriod_r.
type Clockperiod C.struct__clockperiod

// Clockadjust is struct _clockadjust, a member of struct qtime_entry.
type Clockadjust C.struct__clockadjust

// SyspageEntryInfo is syspage_entry_info, where an entry lies in the
// system page.
type SyspageEntryInfo C.syspage_entry_info

// QtimeEntry is struct qtime_entry, the time entry of the system page.
type QtimeEntry C.struct_qtime_entry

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

	// Scheduling policies (sched.h).
	SCHED_FIFO     = C.SCHED_FIFO
	SCHED_RR       = C.SCHED_RR
	SCHED_OTHER    = C.SCHED_OTHER
	SCHED_SPORADIC = C.SCHED_SPORADIC

	// Runmasks (ThreadCtl) and the number of CPUs (sysconf).
	NTO_TCTL_RUNMASK_GET_AND_SET_INHERIT = C._NTO_TCTL_RUNMASK_GET_AND_SET_INHERIT
	SC_NPROCESSORS_CONF                  = C._SC_NPROCESSORS_CONF
	THREAD_RUNMASK_SIZE                  = C.thread_runmask_size
	RUNMASK_WORD_SIZE                    = C.runmask_word_size

	// slog2 (sys/slog2.h).
	SLOG2_MAX_BUFFERS       = C.SLOG2_MAX_BUFFERS
	SLOG2_SHUTDOWN          = C.SLOG2_SHUTDOWN
	SLOG2_CRITICAL          = C.SLOG2_CRITICAL
	SLOG2_ERROR             = C.SLOG2_ERROR
	SLOG2_WARNING           = C.SLOG2_WARNING
	SLOG2_NOTICE            = C.SLOG2_NOTICE
	SLOG2_INFO              = C.SLOG2_INFO
	SLOG2_DEBUG1            = C.SLOG2_DEBUG1
	SLOG2_DEBUG2            = C.SLOG2_DEBUG2
	SLOG2_INVALID_VERBOSITY = C.SLOG2_INVALID_VERBOSITY
	SLOG2_SET_SIZE          = C.slog2_set_size
	SLOG2_SET_NUM_OFF       = C.slog2_set_num_off
	SLOG2_SET_NAME_OFF      = C.slog2_set_name_off
	SLOG2_SET_VERBOSITY_OFF = C.slog2_set_verbosity_off
	SLOG2_SET_CONFIG_OFF    = C.slog2_set_config_off
	SLOG2_SET_RETRIES_OFF   = C.slog2_set_retries_off
	SLOG2_BUF_SIZE          = C.slog2_buf_size
	SLOG2_BUF_NAME_OFF      = C.slog2_buf_name_off
	SLOG2_BUF_PAGES_OFF     = C.slog2_buf_pages_off
	SLOG2_HANDLE_SIZE       = C.slog2_handle_size

	// Timers and clocks (time.h, sys/neutrino.h).
	CLOCK_REALTIME           = C.CLOCK_REALTIME
	TIMER_ABSTIME            = C.TIMER_ABSTIME
	TIMER_TOLERANCE          = C.TIMER_TOLERANCE
	TIMER_PRECISE            = C.TIMER_PRECISE
	NTO_TIMER_SEARCH         = C._NTO_TIMER_SEARCH
	NTO_TIMER_RESET_OVERRUNS = C._NTO_TIMER_RESET_OVERRUNS
	NTO_TI_ACTIVE            = C._NTO_TI_ACTIVE
	NTO_TI_ABSOLUTE          = C._NTO_TI_ABSOLUTE
	NTO_TI_EXPIRED           = C._NTO_TI_EXPIRED
	NTO_TI_TOD_BASED         = C._NTO_TI_TOD_BASED
	NTO_TI_TARGET_PROCESS    = C._NTO_TI_TARGET_PROCESS
	NTO_TI_REPORT_TOLERANCE  = C._NTO_TI_REPORT_TOLERANCE
	NTO_TI_PRECISE           = C._NTO_TI_PRECISE
	NTO_TI_TOLERANT          = C._NTO_TI_TOLERANT
	NTO_TI_WAKEUP            = C._NTO_TI_WAKEUP
	NTO_TI_PROCESS_TOLERANT  = C._NTO_TI_PROCESS_TOLERANT
	NTO_TI_HIGH_RESOLUTION   = C._NTO_TI_HIGH_RESOLUTION
	TIMER_T_SIZE             = C.timer_t_size
	CLOCKID_T_SIZE           = C.clockid_t_size
	TIMESPEC_SIZE            = C.timespec_size
	TIMESPEC_NSEC_OFF        = C.timespec_nsec_off
	ITIMERSPEC_SIZE          = C.itimerspec_size
	ITIMERSPEC_INTERVAL_OFF  = C.itimerspec_interval_off
	ITIMER_SIZE              = C.itimer_size
	ITIMER_INTERVAL_OFF      = C.itimer_interval_off
	TIMER_INFO_SIZE          = C.timer_info_size
	TIMER_INFO_OTIME_OFF     = C.timer_info_otime_off
	TIMER_INFO_FLAGS_OFF     = C.timer_info_flags_off
	TIMER_INFO_CLOCKID_OFF   = C.timer_info_clockid_off
	TIMER_INFO_OVERRUNS_OFF  = C.timer_info_overruns_off
	TIMER_INFO_EVENT_OFF     = C.timer_info_event_off
	CLOCKPERIOD_SIZE         = C.clockperiod_size

	// The system page (sys/syspage.h) and dlsym (dlfcn.h).
	RTLD_DEFAULT                  = C.rtld_default
	SYSPAGE_QTIME_OFF             = C.syspage_qtime_off
	SYSPAGE_INFO_SIZE             = C.syspage_info_size
	SYSPAGE_INFO_SIZE_OFF         = C.syspage_info_size_off
	QTIME_SIZE                    = C.qtime_size
	QTIME_CPS_OFF                 = C.qtime_cps_off
	QTIME_NSEC_INC_OFF            = C.qtime_nsec_inc_off
	QTIME_FLAGS_OFF               = C.qtime_flags_off
	QTIME_TICK_CC_OFF             = C.qtime_tick_cc_off
	QTIME_FLAG_TICKLESS           = C.QTIME_FLAG_TICKLESS
	QTIME_FLAG_GLOBAL_CLOCKCYCLES = C.QTIME_FLAG_GLOBAL_CLOCKCYCLES

	// Memory locking (sys/mman.h).
	MCL_CURRENT = C.MCL_CURRENT
	MCL_FUTURE  = C.MCL_FUTURE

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
	DEVDIR_NONE     = C.DEVDIR_NONE
	DEVDIR_TO       = C.DEVDIR_TO
	DEVDIR_FROM     = C.DEVDIR_FROM
	DEVDIR_TOFROM   = C.DEVDIR_TOFROM
	DEVDIR_CMD_MASK = C.DEVDIR_CMD_MASK

	// How __DIO_RAW of devctl.h places the size and the class of a devctl
	// command, and the classes (_DCMD_*).
	DCMD_SIZE_UNIT  = C.dcmd_size_unit
	DCMD_CLASS_UNIT = C.dcmd_class_unit
	DCMD_ALL        = C._DCMD_ALL
	DCMD_FSYS       = C._DCMD_FSYS
	DCMD_CHR        = C._DCMD_CHR
	DCMD_NET        = C._DCMD_NET
	DCMD_MISC       = C._DCMD_MISC
	DCMD_IP         = C._DCMD_IP
	DCMD_MIXER      = C._DCMD_MIXER
	DCMD_PROC       = C._DCMD_PROC
	DCMD_MEM        = C._DCMD_MEM
	DCMD_INPUT      = C._DCMD_INPUT
	DCMD_CAM        = C._DCMD_CAM
	DCMD_USB        = C._DCMD_USB
	DCMD_MEDIA      = C._DCMD_MEDIA
	DCMD_CAM_SIM    = C._DCMD_CAM_SIM
	DCMD_MEMCLASS   = C._DCMD_MEMCLASS
	DCMD_PARTITION  = C._DCMD_PARTITION
	DCMD_FSEVMGR    = C._DCMD_FSEVMGR

	// Commands made by the macros of devctl.h, and what get_device_command,
	// get_device_size and get_device_direction give for the last one.
	DCMD_SAMPLE_NONE        = C.dcmd_sample_none
	DCMD_SAMPLE_FROM        = C.dcmd_sample_from
	DCMD_SAMPLE_TO          = C.dcmd_sample_to
	DCMD_SAMPLE_TOFROM      = C.dcmd_sample_tofrom
	DCMD_SAMPLE_TOFROM_CMD  = C.dcmd_sample_tofrom_cmd
	DCMD_SAMPLE_TOFROM_SIZE = C.dcmd_sample_tofrom_size
	DCMD_SAMPLE_TOFROM_DIR  = C.dcmd_sample_tofrom_dir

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
