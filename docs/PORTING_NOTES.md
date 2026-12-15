# Porting notes

How the port is built and why, and the QNX OS 8.0 behaviour it depends on.
Every fact names how it was checked: an SDP header, the symbol table of
an SDP library (`nm`), or a program run on the QNX 8.0 target.

A name in parentheses such as `tls.c` or `cgo-start` is a program in
`qnx/tests/facts/` or `qnx/tests/`. Its output is
`evidence/<arch>/facts/<name>.txt`. In the Go runtime an M is an OS
thread, a P is a slot for running Go code (there are `GOMAXPROCS` of
them), and `g` is the current goroutine. Times written `us` are
microseconds.

## Scope

- Target: QNX OS 8.0 (SDP 8.0, io-sock network stack), `GOOS=qnx` with
  `GOARCH=amd64` (QNX `x86_64`) and `GOARCH=arm64` (QNX `aarch64le`).
- Base: Go 1.27.4 (commit pinned in `UPSTREAM`), as a patch series.
- Pure Go by default (`CGO_ENABLED=0`): programs are linked by Go's own
  linker, so cross-compiling for QNX needs neither the SDP nor `qcc`.
- cgo with the SDP's GCC (`CGO_ENABLED=1 CC=ntox86_64-gcc` or
  `ntoaarch64-gcc`): Go and C in one program, linked by the C toolchain
  against the target's C library.
- Build modes `exe` (the default) and `pie`, with and without cgo, and
  `c-archive` and `c-shared` with cgo.
- `golang.org/x/sys` for qnx, a second patch series in `patches/x-sys/`.
- qnx support for the libraries `go-isatty`, `x/term`, `creack/pty` and
  `x/net`, in `patches/libs/`.
- `qnx/neutrino`, a Go module for QNX's own services: message passing,
  device control, a resource manager written in Go, thread priority and
  runmask, the system logger, kernel timers and the cycle counter.

## Size of the port

Against the pinned upstream commit (28 patches): 313 files (100 new, 212
modified, 1 renamed), 33,578 added lines, 201 removed. 34 of the files and
11,821 of the added lines are in `cmd/vendor`. All but four files and
four lines of that are the copy of this port's `golang.org/x/sys`
support, which the `go` command and the tools need. It is
identical to `patches/x-sys/` applied to the vendored version
(`scripts/xsys-vendor.sh --check`). Without that copy the port has 279
files and 21,757 added lines. Of these lines, 9,060 are in 11 files
generated from the SDP headers (`syscall/z*_qnx_*`,
`runtime/defs_qnx_*.go`, `internal/goos/zgoos_qnx.go`). About 12,700 are
written by hand.

| Patch | Contents |
|---|---|
| 0001 | `GOOS=qnx` in the build system, the tools and the platform tables |
| 0002 | `cmd/link`, `cmd/internal/obj`: ELF output for QNX |
| 0003 | `runtime`, `internal/cpu`: the OS layer on libc |
| 0004 | `runtime`, `internal/poll`: the network poller on `ionotify` and pulses |
| 0005 | `syscall` |
| 0006 | `os`, `internal/poll`, `internal/syscall/unix` |
| 0007 | `net`, `net/http/cgi`, `internal/routebsd` |
| 0008 | `crypto`, `archive/tar`, `runtime/pprof`, `time` |
| 0009 | `cmd/vendor`: `golang.org/x/sys`, `x/term` and `x/telemetry` for qnx |
| 0010 | `cmd/go`, `cmd/internal/osinfo`: the toolchain running on QNX |
| 0011 | tests extended to qnx |
| 0012 | `runtime`: the fix for golang/go#81759 (stopping the world while goroutines are in system calls), which is not specific to QNX. It is a patch of its own, so that it can be dropped once a Go release carries a fix. |
| 0013 | `runtime`: wake-ups counted per M, so that a sleep ends only after a wake-up |
| 0014 | `runtime`: `errno` preserved across the signal handler |
| 0015 | `runtime`, `os`, `net`: the poller takes over the entry of a reused descriptor number |
| 0016 | `runtime`, `syscall`: signals blocked in the thread that calls `posix_spawn` |
| 0017 | cgo: external linking with the SDP's GCC, C threads, `net` and `os/user` with cgo |
| 0018 | `runtime`: SIGCHLD keeps its default action while `os/signal` does not ask for it |
| 0019 | `runtime`: the first `malloc` of the process is made before a second thread starts |
| 0020 | `time`: the rules of a TZ string applied to instants before 1970 |
| 0021 | `net`: the resolver configuration strings `_CS_RESOLVE` and `_CS_DOMAIN` |
| 0022 | `syscall`, `os/signal`: tests of the terminal and chroot attributes of `SysProcAttr` |
| 0023 | `cmd/link`, `cmd/internal/obj/x86`, `internal/platform`: `-buildmode=pie` |
| 0024 | `os`, `syscall`: an `os.Root` that tells when its directory was replaced, `Rename` of `dir/.` and of a name with a slash at its end as on other Unix ports, EISDIR for a read on a directory |
| 0025 | `runtime`: the heap base drawn from the addresses `mmap` accepts |
| 0026 | `syscall`: the soft limit on open files is left as the program received it, so every plain exec still uses `posix_spawn` |
| 0027 | `runtime`, `cmd/go`, `internal/platform`: `-buildmode=c-archive` |
| 0028 | `runtime`, `cmd/go`, `cmd/internal/obj/x86`: `-buildmode=c-shared` |

| Area | Files | Added lines | What |
|---|---|---|---|
| `runtime`, `runtime/cgo` | 54 (22 new) | 6,181 | entry code, libc trampolines, threads, locks, signals, network poller on `ionotify` and pulses, memory, profiling timers, CPU features, for both architectures. Stack bounds and thread exit for cgo. The entry of a Go library in a C program. |
| `syscall` | 35 | 11,386 | generated types, errors and libc call stubs, `posix_spawn` and fork/exec, directory streams, routing sysctl |
| `os`, `os/signal`, `os/user`, `internal/poll`, `internal/syscall/unix` | 51 | 2,105 | directory reading through libc streams, `*at` calls, `os.Root`, QNX path and descriptor behaviour, user and group lookup through libc |
| `net`, `internal/routebsd` | 46 | 997 | BSD socket layer on io-sock, interface enumeration, the resolver configuration strings, the resolver in `libsocket` for cgo |
| `cmd/link`, `cmd/dist`, `cmd/go`, `cmd/cgo`, `cmd/internal`, `cmd/pprof`, `internal/goos`, `internal/platform`, `internal/syslist`, `go.env` | 60 | 307 | `GOOS=qnx` registration, ELF interpreter, libc imports, `BIND_NOW`, position-independent executables, external linking for cgo, C archives and C shared libraries. For the toolchain on QNX: file locks, `uname`, linker output without a mapping. |
| `cmd/vendor` | 34 | 11,821 | `golang.org/x/sys/unix` for qnx (copy of `patches/x-sys/`), qnx build tags in `x/term`, telemetry counters off |
| `time`, `crypto/...`, `archive/tar`, `debug/...`, `internal/cpu`, `internal/runtime/sys`, `internal/testpty`, `internal/trace`, `internal/coverage`, `vendor/golang.org/x/sys/cpu`, `test` | 33 | 781 | time zone from `$TZ` and `_CS_TIMEZONE`, entropy source, certificate locations, arm64 feature detection, pseudo-terminals for tests, small adjustments |

Of these files, 67 are test files and 10 are files under `testdata`,
3,196 lines together. They are new tests of the port, tests adapted to a
QNX behaviour, and qnx added to a list or a build constraint so that a
test runs. [TEST_STATUS.md](TEST_STATUS.md) lists them.

## Prior art

| Project | What it is | Relation |
|---|---|---|
| https://github.com/golang/go | Upstream Go | Base of the patch series. In-tree ports that call the C library (OpenBSD, Solaris/illumos, AIX, Darwin) are the structural model. |
| https://github.com/XIAZY/go-qnx | Go for QNX Neutrino 6.5 (x86, 32-bit) and BlackBerry 10 (ARM, 32-bit), with a network poller built on QNX pulses. BSD-3-Clause. | Different OS generation and word size: no `amd64` or `arm64`, an older network stack, and APIs that QNX 8.0 no longer has (see "Absent APIs" under "QNX 8.0 facts"). No code imported. |
| https://github.com/luka-dev/qnx65-armv7-toolchain | Cross toolchain for QNX 6.5.0 ARMv7 including a `qnx/arm` fork of Go 1.26.4. No license file. | QNX 6.5 only. No code imported. |
| https://github.com/krishnakumar-101/go-on-qnx | Go 1.27.5 for QNX 8.0, published on 2026-12-09. BSD-3-Clause. | Independent port to the same OS release. No code imported. |

## Design

Each decision starts from an existing in-tree port and changes only what
the QNX facts below require. Each part gives the decision first and the
reason after it.

### OS interface

The runtime and `syscall` call libc functions through assembly
trampolines on the system stack, which is the OpenBSD model. No kernel
calls are made directly.

Reason: libc (`libc.so.6`) is QNX's stable ABI. Kernel call numbers are
not.

### Linking

Go's internal linker writes a dynamically linked ELF. The interpreter is
`/usr/lib/ldqnx-64.so.2`. `DT_NEEDED` names `libc.so.6` and, when
sockets are used, `libsocket.so.4`. `DF_BIND_NOW` is set.

Reason: this needs no SDP on the build host. Binding at load time keeps
the dynamic resolver out of signal handlers, and `qcc` output binds at
load time as well.

### Position-independent executables

`-buildmode=pie` works with Go's linker and, for cgo programs, with the
C linker. Go's linker writes two load segments, text with read-only data
and relro with data. On amd64 the access to the TLS slot of `g` keeps
its local-exec relocation, and on arm64 the linker relaxes
`R_ARM64_TLS_IE` to local exec. The default build mode stays `exe`.

Reason: QNX loads such a program at another address in each run. It
starts programs with this layout, and the SDP's linker writes the same
layout (`pieseg`). The standard library's tests pass as
position-independent executables on x86_64
(`evidence/x86_64/std-pie/`). Such programs build and run on both
targets, pure Go and with cgo (`evidence/<arch>/hello-go.txt`,
`evidence/<arch>/cgo/programs.txt`).

### Start-up

`_rt0_amd64_qnx` and `_rt0_arm64_qnx` call
`_init_libc(argc, argv, envp, auxv, exit_func)` before anything else.

Reason: the loader initialises libc before the entry point
(`cgo-start`). Start code still has to call `_init_libc` first. Go does
not link `crt1.o`, so its entry code makes the call. The runtime then
makes the first `malloc` call in `osinit`, while the process has one
thread. `crt1.o` does the same when it registers the exit functions
(`firstcalls`).

### Threads and TLS

Threads come from `pthread_create`, detached, with all signals blocked
until the runtime sets the mask. `g` is stored in ELF TLS. On amd64 it
is at `-8(FS)` (variant II). On arm64 it is at the linker's TLS offset
from `TPIDR_EL0` (variant I, 16-byte TCB), and `g` is always loaded from
TLS.

Reason: the layout is measured (`tls.c`). libc may use R28 when a signal
arrives, so the arm64 code does not rely on the register.

### Locks

Each M has one POSIX unnamed semaphore (`sem_init`, `sem_wait`,
`sem_clockwait` on `CLOCK_MONOTONIC`, `sem_post`). `semawakeup` counts
its wake-ups per M, and `semasleep` returns only after taking one. An
exiting M waits for the wake-ups still in progress before it destroys
its semaphore.

Reason: libc has no futex-like call. `sem_post` is async-signal-safe,
which the runtime's wake-up path requires. `pthread_sleepon` and
condition variables are not. With the count, every return from a sleep
matches one wake-up, also while the process starts children and
receives signals. The scheduler and the runtime's mutexes depend on
this match.

### Signals

- The signal table is QNX's: 57 signals, 33 to 40 undefined, 57 to 64
  reserved.
- Handlers run on an alternate stack. The register context is read from
  `ucontext_t` per architecture.
- Goroutine preemption uses `SIGURG`, as on other Unix ports.
- A thread whose ID has been cleared is never signalled.
- The handler saves `errno` on entry and restores it before it returns.
- SIGCHLD keeps its default action at start, as SIGTSTP and SIGCONT do
  on every system. The runtime installs its handler only when
  `os/signal.Notify` asks for SIGCHLD. It restores the earlier action
  after `signal.Stop` or `signal.Reset`. A program started with SIGCHLD
  ignored gets the default action, so that it can wait for its children
  (TestSIGCHLDDefault, TestSIGCHLDInheritedIgnore).

Reason:

- The layouts are generated from the headers.
- A change that a handler makes to `errno` reaches the interrupted
  code. A Go trampoline, or C code in a cgo program, may be interrupted
  between a failing call and its read of `errno`. The handler finds
  `errno` through `__get_errno_ptr`, so C threads are covered too.
- On QNX `pthread_kill` with thread ID 0 signals the process, and some
  other thread takes the signal (`threadsig.c`).
- Waiting for a child does not need SIGCHLD. With the default action the
  exit of a child runs no handler in the parent, so it interrupts none
  of the parent's calls, in Go code, in C code or inside the C library.

### No `SA_RESTART`

Packages `syscall` and `golang.org/x/sys/unix` restart interrupted calls
themselves, as `SA_RESTART` does on other systems. The generated wrapper
of every `//sys` function repeats the call while it fails with `EINTR`.

- Not repeated: `closedir`, `connect`, `dup2`, `pathconf`, `fpathconf`,
  and the calls that wait for a time or a signal (`select`, `poll`,
  `nanosleep`).
- `Close` closes again until the call is not interrupted, and counts
  EBADF from the repeat as success.
- The hand-written libc calls repeat too: `getcwd`, `fdopendir`,
  `_readdir_r`, `posix_spawn`, the `*at` and pty functions of
  `internal/syscall/unix`, and the runtime's `fcntl`.
- Functions that are messages to a server (io-sock, the pipe manager,
  the process manager) are `//sys`. `//sysnb` is kept for kernel calls.

Reason:

- On QNX `fstat`, `openat`, `lseek`, `posix_spawn` and a `flock` that
  waits are messages to a server, and a signal interrupts them
  (`eintr.c`, `spawn-eintr.c`, `filelock.c`). The runtime's preemption signal, SIGPROF and the
  signals a program asks for arrive all the time, and code written for
  other systems relies on `SA_RESTART`.
- `syscall`'s TestRestartEINTR passes. It makes file, lock and socket
  calls under signals.
- `qnx/tests/eintrnet` sees no interrupted call and no missing
  connection address in `net`, `time`, `syscall` and `x/sys/unix`
  (`evidence/<arch>/facts/eintrnet.txt`).
- An interrupted `close` keeps the descriptor (`closeintr.c`), so
  `Close` finishes it.
- `pathconf` returns -1 without setting `errno` when there is no limit,
  and `dup2` can fail after it closed the target, so neither is
  repeated.

### CPU profiling

Each M has a `CLOCK_THREAD_CPUTIME_ID` timer with
`SIGEV_SIGNAL_THREAD`.

Reason: `setitimer` has only `ITIMER_REAL`. The signal of a
process CPU-time timer is directed at the process, so any thread may
receive it. The per-thread timer signals the thread that used the CPU
(`timers.c`, `cputimer.c`, `cgo-timer.c`).

### CPU features

On arm64 the runtime reads libc's `__cpu_flags`, a copy of the CPU flags
in the system page, before `internal/cpu` initialises. It sets AES,
PMULL, SHA1, SHA2, SHA512, SHA3 and LSE from it. The auxiliary vector is
recorded, so `runtime.getAuxv` (used by `golang.org/x/sys`) returns it.
On amd64 the runtime uses CPUID, as on other systems.

Reason: QNX passes no `AT_HWCAP`, and reading an ID register
(`MRS ID_AA64ISAR0_EL1`) in user space raises SIGILL (`cpuflags.c`).
`internal/cpu` knows only these two sources. With the flags,
`crypto/aes`, `crypto/sha256` and the runtime's hash use the accelerated
code. The system page has no flag for CRC32.

### Network poller

The poller uses QNX's own I/O notification, not a Unix emulation.

- A goroutine about to wait arms a one-shot notification with the server
  that owns the descriptor (`ionotify` with `_NOTIFY_ACTION_POLLARM`).
  The server sends a pulse to a private channel of the process when the
  condition becomes true.
- `netpoll` receives pulses with `MsgReceivePulse`, bounded by
  `TimerTimeout`. `netpollBreak` is a pulse to the same channel.
- The process registers one event (`MsgRegisterEvent`, any server,
  `SIGEV_FLAG_UPDATEABLE`). Each arm carries its own 64-bit value: mode,
  descriptor number, and a per-descriptor sequence number that changes
  at close. `netpoll` finds the descriptor in a table and ignores a
  value that does not match, so a late pulse or a value changed by a
  server is never dereferenced.
- A descriptor whose server refuses `ionotify` (`/dev/null`,
  directories) is not pollable, and package `os` uses blocking I/O for
  it. An arm that a server refuses later fails the call with
  `ErrNotPollable`.
- The arm, and the probe made when a descriptor is opened, go through
  the runtime's system-call entry, so the P is free while the server
  answers.
- If the scheduler's non-blocking poll finds one ready goroutine while
  others still wait and a P is idle, the runtime starts another M to
  wait in the poller.
- `Read` arms before reading when the descriptor's last arm found no
  input and every P is busy.
- A descriptor number that is registered while it still has an entry is
  taken over, as kqueue's `EV_ADD` does. The sequence number changes
  first, and goroutines waiting on the earlier registration are woken
  and make their call again.
- The channel also has `_NTO_CHF_COID_DISCONNECT`. When the server
  process behind a descriptor dies, the kernel's death pulse makes the
  descriptor ready, and a waiting `Read`, `Write`, `Accept` or `Connect`
  makes its call again and returns EBADF.

Reason:

- QNX 8.0 has no kqueue or epoll, and `poll` makes a notification
  request of its own for a descriptor on every call. An arm is one
  message to one server, whatever the number of descriptors.
- A server drops the pulse of an unregistered event without an error,
  and a process can register only 255 events by default
  (`RLIMIT_SIGEVENT_NP`). The poller therefore registers a single
  updateable event that any server may deliver, as libc's own `select`
  does.
- When the condition is already met, `POLLARM` says so and arms nothing.
  That closes the window between `EAGAIN` and the arm. The facts are
  under "Poller" below (`ionotify.c`).
- An I/O call is a message to the server. With one M, two goroutines
  exchanging messages would make all their calls one after the other on
  one thread. With the second M a loopback round trip between two
  goroutines is as fast as one between two threads on blocking sockets
  (`qnx/tests/speed/roundtrip`).
- Holding the P across the arm would deadlock a process at
  `GOMAXPROCS=1` that serves a device and opens it itself. It would also
  make a stop-the-world wait for the server (tests in
  `qnx/neutrino/resmgr`).
- When a server dies its arms go with it and no pulse comes. A C thread
  in `poll()` waits until its timeout, and one in a blocking `read()`
  gets ESRCH at once. With the death pulse, goroutines reading from and writing to
  a resource manager that is killed return within 2 s of the kill. This
  holds in a check and in a stress of repeated kills with pipe and TCP
  traffic alongside (`qnx/tests/serverdeath`,
  `evidence/<arch>/neutrino.txt`).
- The takeover lets a pipe or a listening socket on a reused number be
  registered, as epoll and kqueue allow by dropping a closed descriptor
  themselves (TestPollDescriptorReuse and
  TestPollDescriptorRegisteredTwice in `os`, TestListenDescriptorReuse
  in `net`).

### Blocked system calls

The runtime's blocking entry points for package `syscall` record when
each libc call starts. When the monitor thread first sees a goroutine
in a call that started 20 us or more earlier, it takes the P away at
once. It does not wait for a second look.

Reason: the monitor sleeps 20 us between looks, and on QNX a sleep lasts
until the next clock tick, about 1 ms. A P would otherwise stay with a
blocked goroutine for two ticks while runnable goroutines wait
(`qnx/tests/speed/sysblock`).

### Memory

The runtime uses the Windows model, not the Unix one.

- Address space is reserved with `PROT_NONE`. `sysMap` does nothing.
- `sysUsed` commits by mapping the range readable and writable, with an
  out-of-memory failure path.
- `sysUnused` decommits by mapping `PROT_NONE` over the range.
- A freshly filled page cache (512 KB) commits its pages in one call
  rather than one call per 8 KB span.
- The heap arena index is two-level (`arenaL1Bits = 6`, as on Windows).

Reason: QNX charges anonymous memory when it is mapped and does not
overcommit. `posix_madvise` (`POSIX_MADV_DISCARD_NP`,
`POSIX_MADV_DONTNEED`) and `mprotect(PROT_NONE)` release nothing. Only a
`PROT_NONE` remap does (`memrelease.c`). Free memory rises by 258 MB
when a 256 MB block is freed and `debug.FreeOSMemory` is called, and the
process ends within 2 MB of the free memory it started with
(`qnx/tests/memreturn`, `evidence/<arch>/facts/memreturn.txt`). Each
`mmap` is a message to the process manager, hence the batching.

### Process creation

`os/exec` uses `posix_spawn` when the requested attributes allow it and
`fork` with `exec` otherwise. The spawn path gives the child the same
descriptor and signal-mask state as the fork path
(`qnx/tests/spawnsem`). The thread that calls `posix_spawn` blocks every
signal for the call, inside one system-call region of the runtime. The
child's mask comes from the spawn attributes. Package `syscall` does not
raise the soft `RLIMIT_NOFILE` at start as it does on other systems.

Reason:

- `fork` fails with `ENOMEM` in a process with large writable mappings,
  because nothing is overcommitted. `posix_spawn` copies nothing
  (`fork.c`).
- A signal that arrives on the calling thread makes `posix_spawn` return
  EINTR and start no child. With the signals
  blocked every call succeeds, and every start of `os/exec` succeeds
  while signals arrive (`spawn-eintr.c`, `spawn-eintr-go`).
- A process starts with `RLIMIT_NOFILE` 1000, soft and hard.
  `posix_spawn` cannot set a limit for the child, so a raised soft limit
  could not be put back for it. A program started with a soft limit of
  500 keeps it, and its children still go through `posix_spawn`
  (`nofile.c`, `nofile-go`, TestFileLimitKept).

### Directories

Directories opened read-only become `O_DIRECTORY` descriptors, so `*at`
calls and `Chdir` work. Entries are read through libc directory streams
(`fdopendir` on a duplicate, `_readdir_r`), as on Darwin. `Fsync` and
`Fdatasync` on such a descriptor sync the directory through a second
descriptor opened with `openat(fd, ".")` and checked to be the same
directory. Regular files and directories are not registered with the
network poller, as on the BSDs.

Reason: one descriptor cannot both list entries and serve `*at` calls,
and `fsync` fails on an `O_DIRECTORY` descriptor (`dirsync.c`). Only
libc merges union directories: reading `/` directly returns 6 of 10
entries (`dirfd.c`). `ionotify` reports a regular file ready at once and
never notifies (`ionotify.c`).

### Network configuration

`net.Interfaces` reads FreeBSD's routing sysctl, and the parsing is
shared with the FreeBSD code. The deprecated routing-message API of
package `syscall` is not provided.

Reason: io-sock produces FreeBSD's message formats.

### Entropy

The runtime and `crypto/rand` read `/dev/urandom`.

Reason: libc has no `getrandom`, `getentropy` or `arc4random_buf`.

### Resolver configuration

The Go resolver reads the configuration strings `_CS_RESOLVE` and
`_CS_DOMAIN` before `/etc/resolv.conf`. It rereads them whenever it
rereads the file, every five seconds.

Reason: libsocket's `res_ninit` does the same. The text of `_CS_RESOLVE`
takes the place of the file. An underscore stands for a space, and a
newline separates entries. `_CS_DOMAIN` is the search list
(`resolvcs.c`, 19 cases).

### Time zone

`time.Local` comes from `$TZ` and, without it, from the configuration
string `_CS_TIMEZONE`. Each is tried as the name of a zone file and then
as a POSIX TZ string. A leading colon means a file only.
`/etc/localtime` is not read.

Reason: that is the order of libc, so `time.Local` agrees with `date`.
The SDP ships no zone files, so the usual value is a TZ string.

### Timers

qnx counts as a low-resolution-timer system in the scheduler.

Reason: sleeps are rounded up to the 1 ms clock tick, and `usleep(3)`
sleeps 1 ms (`timers.c`, `clockstep.c`).

### Generated code

Types, constants and libc stubs come from the SDP 8.0 headers through
`cgo -godefs`, `mkerrors.sh` and `mksyscall.pl`
(`scripts/gen-syscall.sh`). Error and signal texts come from a program
run on the target, so they are QNX's own. arm64 types are generated with
`-fsigned-char`, as upstream does for linux/arm64.

### Toolchain on QNX

`cmd/go`, the compiler, assembler, linker, `vet` and `gofmt` are
cross-compiled for qnx and run on the target. `scripts/gotool-pack.sh`
assembles the GOROOT. Four parts are specific to QNX:

- The `go` command locks files with `flock`.
- `cmd/internal/osinfo` uses `uname`.
- The telemetry counters of `golang.org/x/telemetry` are off.
- The linker builds its output in memory and writes it with `write`.

`cmd/vendor` carries the qnx files of `golang.org/x/sys` and qnx build
tags for `x/term`.

Reason: `flock` has the semantics the `go` command wants, and `fcntl`
locks do not. A mapped counter file is not coherent with `read`, and an
executable written through a mapping cannot be started for up to a
second (see "File locks" and "File mappings" below). The `go` command
finds its GOROOT through `os.Executable`, which takes the path from
libc's `_cmdname` and reads `/proc/self/exefile` only when that gives
nothing (`exefile.c`).

### cgo: linking

A program that uses cgo is always linked externally, by the SDP's GCC
driver. The choice is made per build, not when the toolchain is built.
`CGO_ENABLED=1` and `CC` in the environment of `go build` select cgo
for that program. A build without them is pure Go. The link gets
`-z noexecstack`. Package `syscall` passes `-lsocket` to the C linker
inside `--as-needed`.

Reason: on QNX `crt1.o`, not the loader, runs the C constructors of the
executable and registers its exit functions (`cgo-start`, `cgo-init`),
so a program with C code needs the C start files. The SDP's x86_64 start
files carry no `.note.GNU-stack` section (`cgo-execstack`). A program
without socket calls loads no `libsocket`, as with Go's linker.

### cgo: `g`

The runtime's slot for `g` is a local-exec TLS variable resolved by the
C linker, next to the C code's thread-local variables.

Reason: offsets from the thread pointer are the same in every thread,
and each new thread gets a fresh block (`cgo-tls`, `cgo-tlslib`). On
arm64 the executable's TLS block starts at 16 rounded up to the
alignment of `PT_TLS`, so the offset is the linker's, not a constant.

### cgo: threads and stacks

`x_cgo_getstackbound` reads the calling thread's stack from its
thread-local storage structure (`__tls()->__stackaddr`, `__stacksize`).
Threads the runtime creates in a cgo program have libc's default stack,
256 KB.

Reason: QNX has no `pthread_getattr_np`. The fields are exact for the
main thread, for stacks libc allocates and for caller-supplied stacks
(`cgo-stack`). A thread's stack is allocated in full when the thread is
created, not as it is used (`cgo-threadstack`), so a larger default
would be paid by every thread of every cgo program.

### cgo: profiling C threads

The CPU-time timer of an M lent to a C thread is deleted when the thread
gives the M back. The next thread to take the M creates its own.

Reason: a CPU-time timer counts the CPU time of the thread that created
it and signals the thread that armed it last. It cannot be used after
its thread is gone, and each thread can hold only one (`cgo-timer`).

### cgo: thread exit

The destructor that returns the M of an exiting C thread leaves every
signal blocked for the rest of the exit.

Reason: libc does not block signals while a thread exits, and after the
thread-specific data destructors the thread pointer no longer leads to
the thread's TLS block (`cgo-exitsig`).

### cgo: `net` and `os/user`

The cgo resolver (`-tags netcgo` or `GODEBUG=netdns=cgo`) uses
`getaddrinfo`, `getnameinfo` and `res_nsearch` from `libsocket`. The Go
resolver stays the default. `os/user` formats IDs as unsigned numbers
and doubles the group buffer until `getgrouplist` fits.

Reason: there is no `libresolv`. `res_ninit` returns 0 with `errno` set
when no local domain is configured (`cgo-resolv`). `uid_t` and `gid_t`
are signed 32-bit. `getgrouplist` leaves the count at the buffer size
when the groups do not fit (`cgo-pwgrp`).

### cgo: Go code as a C library

`-buildmode=c-archive` and `-buildmode=c-shared` work on both
architectures. A C or C++ program links the archive or the shared
library and calls the exported Go functions. The linker puts
`_rt0_amd64_qnx_lib` or `_rt0_arm64_qnx_lib` in the init array. For an
archive `crt1.o` calls it before `main`. For a shared library the loader
calls it before the entry point of the program. It starts the runtime
on a thread of its own, as on the other Unix systems.

The entry reads the arguments from `_argc` and `_argv` of the C library,
which it finds with `dlsym`. The runtime installs its handlers for the
synchronous signals, SIGPIPE and the preemption signal. A handler that
the C program installed earlier gets `SA_ONSTACK`. A panic that no Go
code recovers ends the program with SIGABRT.

An archive is compiled with `-shared`, so the C linker can put it into a
position-independent executable, which the SDP's driver makes by
default. A shared library reaches `g` with the initial-exec access. On
arm64, code compiled with `-shared` already uses it. On amd64 the
compiler and the assembler take the flag `-tlsie`, and the go command
passes it for `-buildmode=c-shared`. A Go shared library is linked to the program
when the program is built. The link gets `-lsocket` when the Go code
uses package `net`.

Reason: QNX calls init-array functions without arguments. `_argv` is the
vector on the initial stack. The environment and the auxiliary vector
follow it. The runtime reads the same layout in a Go program
(`lib-args`). The thread started in the init array of a linked library
runs while the program finishes starting, and the C library is ready for
it (`lib-start`). The flag `-tlsie` leaves programs built in
the default mode and with `-buildmode=pie` byte for byte as they were.
The loader gives static thread-local storage to the program and to the
libraries it links, not to a library loaded with `dlopen`. The x86_64
loader refuses such a library in `dlopen`. On aarch64le the Go library
reports the error and ends the program (`lib-start`).

### `os.Root`

A Root holds two descriptors of its directory. The `O_DIRECTORY` one
serves the `*at` calls. The other is opened without that flag, and the
Root keeps its device and inode number. Before each step of an operation
the Root compares `fstat` of the first descriptor with that identity. The identity of each directory it enters
is read from the entry in the parent (`fstatat` without following a
link). A difference ends the operation with ESTALE. The opens pass
`O_NOSYMLINK`. `RemoveAll` compares each directory with its entry before
each batch of removals.

Reason: on QNX a directory descriptor is bound to its path, not to the
directory (see "Directory descriptors"). A Root whose directory
is renamed away and replaced reports ESTALE, and an open is not led
through a link that took the place of a directory (`rootswap-go`,
TestRootRebound, TestRootRemade, TestRootReboundBelow). `OpenRoot` works
on the system directories and on a directory served by a Go resource
manager.

### Rename

`os.Rename` refuses a name whose last element is `.` or `..` with
EINVAL. For a
source that ends in a slash it looks up the directory itself, through at
most 16 links, and passes the name without the slash. `Root.Rename` does
the same.

Reason: with a slash at the end of the source, QNX's `rename` follows
a symbolic link that is the last element of the new name
(`renamelink.c`). `os.Rename` then gives on qnx what Go's tests expect
on every system (TestRenameDot, TestRenameSlash).

### Read on a directory

`File.Read` and `File.ReadAt` on a directory report EISDIR.

Reason: the system call fails with ENOSYS on an `O_DIRECTORY` descriptor
(TestReadDirectory).

### Heap base

The runtime draws the random base of the heap from 38 bits on qnx.

Reason: `mmap` uses an address hint only below `1<<39` on both targets
(`mmaphint.c`). A base drawn from 46 or 47 bits lies above that in 255
of 256 processes. All 64 hints then fail, and the process reserves and
frees 64 arenas before its first one.

## QNX 8.0 facts

"Header" is an SDP 8.0 header, "nm" is `nm -D` on an SDP library, and
"target" is one of the two QEMU targets under "Targets". Results
without an architecture are from x86_64. The reproducers in
`qnx/tests/facts/` were also run on the aarch64le target
(`evidence/aarch64le/facts/`), and the text says where a result differs
there. Each part starts with the question it
answers.

### C library

Which shared objects must a binary import?

- `libc.so.6`. qcc output has `NEEDED libc.so.6` and `libgcc_s.so.1`.
- The BSD socket API (`socket`, `bind`, `accept4`, `sendmsg` and the rest) is
  only in `libsocket.so.4`, not in libc. Math is in `libm.so.3`.
- libc exports `pthread_create`, `mmap`, `sigaltstack`, `poll`, and also
  `ChannelCreate` and `MsgSend`, so QNX message passing is reachable
  without cgo.

Checked with nm and readelf. `libsocket.so.4` is present in
the target's `/proc/boot`.

### C start-up

What must run before libc can be used?

- The loader initialises libc before `_start` is entered.
- Start code still has to call
  `_init_libc(argc, argv, envp, auxv, exit_func)` before the program
  uses libc. `auxv` follows `envp` on the stack.
- Go's `_rt0_amd64_qnx` and `_rt0_arm64_qnx` make that call. An
  executable that enters at its own `_start` and makes it has a working
  `malloc` and `pthread_create`.

Checked on the target for both architectures (`cgo-start`, `cgo-init`).

### Loader

What is the program interpreter of a 64-bit executable?

- `/usr/lib/ldqnx-64.so.2` on both x86_64 and aarch64le (`file` on `qcc`
  output).
- A non-PIE `ET_EXEC` at 0x400000 with `PT_TLS` loads and runs on the
  target.
- qcc output has no `PT_GNU_STACK` but a "QNX stack" note. Go binaries
  run without either (`nostacknote`).

### Memory

What is the page size, which `mmap` flags reserve and commit, and how is
memory released?

- The page size is 4096. `MAP_ANON` is 0x80000, `MAP_PRIVATE` 2,
  `MAP_FIXED` 0x10, and `PROT_READ`, `PROT_WRITE`, `PROT_EXEC` are
  0x100, 0x200, 0x400 (header, `cgo -godefs`).
- libc has no `madvise` (nm).
- There is no overcommit. Mapping 256 MB of readable and writable
  anonymous memory lowers free memory by 258 MB at once, touched or not.
  A `PROT_NONE` reservation of 8 GB costs nothing.
- `posix_madvise` releases nothing. With `POSIX_MADV_DISCARD_NP` or
  `POSIX_MADV_DONTNEED` it returns 0 and changes neither the charge nor
  the contents. The pages stay charged when the system runs out of
  memory. `mprotect(PROT_NONE)` does not change the charge.
- A `PROT_NONE` remap releases the memory. `mmap(MAP_FIXED, PROT_NONE)` over the
  range gives the 258 MB back. A `MAP_FIXED` read-write remap takes them
  again, zeroed. Both also work on a sub-range with the neighbours
  intact.
- Committing fails with ENOMEM when memory is exhausted (about 1.7 GB on the
  2 GB target) and leaves the failed range unmapped.
- `fork` therefore needs room for a copy of all private writable
  mappings.
- `mmap` accepts an unaligned `MAP_FIXED` address and returns it
  unchanged (`fsfacts.c`).
- Without `MAP_FIXED`, `mmap` places a mapping at the address it is
  asked for only below `1<<39`, on both targets. For a higher address it
  chooses the place itself (`mmaphint.c`).

Shown by `memrelease.c`. Free memory is read as `st_size` of `/proc` and
cross-checked with the typed memory object `/sysram`.

### Threads

How does the runtime create OS threads, and what does a new thread get?

- `pthread_create` is in `libc.so.6`. There is no separate libpthread.
  `pthread_t` is the 32-bit thread ID, the same value as `gettid()`
  (header).
- Runtime threads start detached at `mstart_stub` with all signals
  blocked.
- A thread created with default attributes gets a 256 KB stack plus a
  4 KB guard. It inherits the creator's scheduling policy and priority:
  `PTHREAD_INHERIT_SCHED` is the default, and a thread created after the
  creator switched to `SCHED_FIFO` reports `SCHED_FIFO`.
- `pthread_kill(0, sig)` returns 0 and signals the process, like
  `kill(getpid(), sig)`. For a joined thread's ID it returns ESRCH.
- libc has no `pthread_getattr_np` and no affinity call.
  `sysconf(_SC_NPROCESSORS_ONLN)` does not follow a runmask set with
  `ThreadCtl`.
- On the 4-CPU targets `ThreadCtl` accepts a runmask of one CPU or of
  all four. Each of the ten sets of two or three CPUs gets EINVAL
  (TestRunMask of `qnx/neutrino/sched`, `evidence/<arch>/neutrino.txt`).

Shown by `threadsig.c`.

### Thread-local storage

How is TLS reached on x86_64 and on aarch64le?

- x86_64: variant II. The `%fs` base is the thread pointer, and `%fs:0`
  holds the self pointer. A local-exec variable reads correctly at
  `%fs:-8` in the main thread and in a pthread. Go's `g` at `-8(FS)`
  works on the target.
- aarch64le: variant I. The thread pointer is in `TPIDR_EL0`, the TCB is
  16 bytes, and the first TLS variable is at TP+16. qcc's local-exec
  code is `mrs x0, tpidr_el0` followed by `add x0, x0, #0x10`.

Shown by `tls.c`, in the main thread and in a pthread on both targets.

### Sleep and wake

Which primitive serves the runtime's semaphores?

libc has no futex-like call. POSIX unnamed semaphores exist: `sem_init`,
`sem_wait`, `sem_post`, `sem_clockwait`, and QNX's
`sem_timedwait_monotonic` (nm). The runtime uses one per M (header and
target).

### Signals

What are the numbers and layouts, and which calls does a signal
interrupt?

- There are 57 signals (`_NSIG` 57). 1 to 31 are the classic ones with
  QNX numbering (USR1 16, USR2 17, CHLD 18, PWR 19, WINCH 20, URG 21,
  POLL 22, STOP 23 and so on). 32 is SIGDOOM, 33 to 40 are undefined, 41 to
  56 are real-time signals, and 57 to 64 are reserved and always masked.
- `sigset_t` has 64 bits. `struct sigaction` holds the handler, an `int`
  of flags and the mask at offset 16.
- There is no `SA_RESTART` (the header says "not supported yet").
  Signals interrupt blocking calls with EINTR.
- This includes `fstat`, `openat` and `lseek`, because they are
  messages to resource managers. On a qnx6 file system `fstat` and
  `lseek` calls fail with EINTR under a signal flood, whether the signal
  is directed at the process or at a thread.
- Memory calls behave differently. In the same test `mmap`, `munmap`,
  `mprotect` and `posix_madvise` are never interrupted, and neither are
  `pipe2` and `getgroups`. The runtime calls them without a retry.
- Short socket calls on io-sock are not interrupted either: `socket`,
  `bind`, `listen`, `getsockname`, `getpeername`, the socket options,
  `shutdown`, `socketpair`, `sendto`, `recvfrom`, and a non-blocking
  `connect` and `accept`. A blocking `connect` that a signal interrupts
  fails with ECONNABORTED.
- `ucontext_t.uc_mcontext.cpu` is `X86_64_CPU_REGISTERS` (rdi, rsi, rdx,
  r10, r8, r9, rax, rbx, rbp, rcx, r11, r12 to r15, rip, cs, rflags,
  rsp, ss). `si_addr` is at offset 32 (header, `cgo -godefs`).
- Synchronous signals reach Go handlers, and a panic traceback works.
  Asynchronous preemption with SIGURG works, and SSE state survives
  SIGURG and SIGPROF (`sigfpu.c`). The runtime's own preemption tests,
  TestAsyncPreempt and TestPreemptionGC, pass on both targets
  ([TEST_STATUS.md](TEST_STATUS.md)).

Shown by `eintr.c`, with the socket calls in its socket steps.

### Time

Which clocks exist, and what is their resolution?

- `CLOCK_REALTIME` is 0, `CLOCK_MONOTONIC` 2,
  `CLOCK_PROCESS_CPUTIME_ID` 3 and `CLOCK_THREAD_CPUTIME_ID` 4 (header).
- `clock_getres` is 1 ms for realtime, monotonic and thread CPU time,
  and `usleep(3)` sleeps 1 ms (`timers.c`).
- The 1 ms is the tick that sleeps are rounded to, not the granularity
  of the clock. Every `clock_gettime` call returns a new value, and
  `ClockCycles` runs at
  the CPU's counter frequency. `nanosleep` of 1 us lasts until the next clock tick.
  `usleep` of one second or more returns 0 (`clockstep.c`).
- `suseconds_t` is 32 bits. `struct itimerspec` is
  `{it_value, it_interval}`.
- The kernel handles a timer at the tick after its expiry. A timer whose
  tolerance (`TIMER_TOLERANCE`) is above 0 and below the tick is a
  high-resolution timer and is handled at its expiry. With an interval of
  a quarter tick it gives more than one pulse per tick. Such a tolerance
  needs the ability `PROCMGR_AID_HIGH_RESOLUTION_TIMER`, which root has. A
  tolerance of a tick or more changes nothing (tests of
  `qnx/neutrino/timer`, `evidence/<arch>/neutrino.txt`).

### Interval timers and profiling

Which timers deliver SIGPROF?

- `setitimer` supports only `ITIMER_REAL`. `ITIMER_PROF` and
  `ITIMER_VIRTUAL` fail with EINVAL.
- The signal of a `timer_create(CLOCK_PROCESS_CPUTIME_ID, SIGEV_SIGNAL)`
  timer is directed at the process.
- `timer_create(CLOCK_THREAD_CPUTIME_ID, SIGEV_SIGNAL_THREAD)` signals
  the thread that armed it. A thread that creates and arms its own
  timer at 100 Hz gets 497 signals in 4.97 s of its CPU time, and none
  while it is idle (`cputimer.c`, `cgo-timer.c`).
- `getrusage` leaves `ru_maxrss` at 0.

Shown by `timers.c` and by C and Go programs on the target.

### Network stack

Which socket structures and options of io-sock differ from other BSD
stacks?

- The layouts are BSD ones with `sa_len` (sockaddr, sockaddr_in, in6, un
  and dl). `SOCK_CLOEXEC` is 0x10000000 and `SOCK_NONBLOCK` 0x20000000.
  `accept4` exists (header, nm). Both flags take effect on `socket` and
  `accept4`.
- FreeBSD's `CTL_NET/AF_ROUTE` sysctl is there, with FreeBSD's routing
  message layouts (`if_msghdr` is 0xa8 bytes, `SA_SIZE` rounds to
  `sizeof(long)`).
- `MSG_CMSG_CLOEXEC` is defined. A descriptor received with it does not
  have `FD_CLOEXEC`.
- With `SO_RCVBUF` 1024 or 2048 on a Unix datagram socket a 13-byte
  `sendto` fails with ENOBUFS. 4096 works. The default is 16384 and the
  largest datagram 8192 bytes.
- `getsockname` of an AF_UNIX socket returns an absolute path with
  symbolic links resolved.
- `kern.ipc.somaxconn` is 128.

Shown by `sockfacts.c`.

### Poller

What is the best readiness mechanism on QNX 8.0 for sockets, pipes and
files? The numbers in parentheses are the steps of `ionotify.c`, whose
output is `evidence/<arch>/facts/ionotify.txt`. The findings are the
same on both architectures.

- The SDP 8.0 headers have no `sys/event.h` (kqueue) and no
  `sys/epoll.h`.
- `poll` and `select` make their own notification request for a
  descriptor on each call. It takes the place of an arm the caller made
  on that descriptor (`ionotify2.c`).
- `ionotify` is served for pipes and FIFOs (`pipe`), for Unix, TCP and
  UDP sockets and listeners (`io-sock`) and for ptys (`devc-pty`).
  `procnto` answers it with ENOSYS for `/dev/null` and directories. A
  regular file on qnx6 reports input and output at once and never sends
  a pulse (1).
- `_NOTIFY_ACTION_POLLARM` with the condition already met returns it and
  arms nothing. Otherwise it delivers exactly one pulse. Arming a
  condition again from the same thread replaces the earlier arm, and
  an arm made by another thread is kept beside it. Input and output arms are
  independent. Arms belong to the descriptor, and a `dup` has its own.
  `io-sock` and `devc-pty` deliver an armed pulse when the descriptor is
  closed, and the pipe server does not (2.1 to 2.10).
- The extended conditions (`_NOTIFY_COND_EXTEN`) fail with EINVAL on
  every server that `ionotify.c` covers (4.3).
- A pulse for an event that was not registered with `MsgRegisterEvent`
  is dropped, with no error on either side (3.1).
- A registration is valid for one server process or, with
  `_NTO_REGEVENT_ALLOW_ANY_SERVER`, for all (3.3, 3.4).
- A process can register 255 events and then gets `EAGAIN`, whatever the
  channel, connection, event type or thread. `<sys/resource.h>` names
  the limit, `RLIMIT_SIGEVENT_NP` (3.7).
- Value and code are fixed at registration unless
  `SIGEV_FLAG_UPDATEABLE` or `SIGEV_FLAG_CODE_UPDATEABLE` is set (3.6).
- A handle that was given up is reused by the next registration, and an
  arm left in a server then delivers the new event (3.8).
- All 64 bits of a pulse value arrive. The code is 8 bits, signed (4.1,
  4.2).
- `MsgReceivePulse` after `TimerTimeout` of 0 returns ETIMEDOUT when no
  pulse is queued. No wait ends before its timeout. A signal during the
  wait gives
  EINTR and consumes the timeout. A signal handled before the wait does
  not (5.1 to 5.3).
- 200,000 queued pulses arrive, all in order (5.4).
- Without `_NTO_CHF_FIXED_PRIORITY` the receiving thread takes each
  pulse's priority (5.5).

Two more findings come from `ionotify2.c`:

- When the thread that armed a descriptor calls `poll()` or `select()`
  on it, and the call returns without the condition, the arm is gone. No
  pulse follows a later write. A call from another thread, or on a `dup`
  of the descriptor, leaves the arm in place. A `poll()` in progress and an arm
  coexist, and both are served (step 1: pipe, TCP, pty).
- A signal handler that makes kernel calls (`sem_post`, `write`,
  `MsgSendPulse`, `clock_gettime`) between `TimerTimeout` and
  `MsgReceivePulse` does not use up the timeout. The receive still ends
  with ETIMEDOUT on time (step 2).

### Server death

What do waiters get when the server process behind a descriptor is
killed?

- A thread in a blocking `read()` gets ESRCH at once.
- A thread in `poll()` or `select()` without a timeout stays blocked.
  With a timeout it returns 0 at the timeout, and the next `poll()`
  reports POLLNVAL.
- An armed `ionotify` delivers no pulse.
- Afterwards `read`, `ionotify` and `close` on the descriptor fail with
  EBADF. The descriptor stays open, and `close` returns EBADF but frees the number.
- A channel created with `_NTO_CHF_COID_DISCONNECT` receives within
  milliseconds one `_PULSE_CODE_COIDDEATH` pulse per connection to the
  dead server. Its value is the connection ID, which is the descriptor's
  number. On QNX 8.0 each channel of the process with the flag gets its
  own pulse, and the channel of `name_attach` gets them too.

Shown by `qnx/tests/serverdeath/cclient.c` against a server built on the
C resource-manager framework (`evidence/x86_64/facts/serverdeath.txt`).

### CPU features

How does a program learn the instruction-set extensions of the CPU?

- The auxiliary vector follows `envp` and is what libc's `_auxv` points
  to. It holds `AT_PHDR`, `AT_PHENT`, `AT_PHNUM`, `AT_ENTRY`,
  `AT_PAGESZ`, `AT_BASE`, `AT_INTP_DEVICE`, `AT_INTP_INODE`,
  `AT_EXEFILE`, `AT_RANDOM` and `AT_FREE_STACK`. There is no `AT_HWCAP`
  or `AT_HWCAP2`. An entry is 16 bytes, with zero padding after the
  4-byte type.
- On aarch64le `MRS` of `ID_AA64ISAR0_EL1`, `ID_AA64ISAR1_EL1`,
  `ID_AA64PFR0_EL1` and `MIDR_EL1` raises SIGILL.
- The system page's per-CPU flags (`AARCH64_CPU_FLAG_*`) name AES,
  PMULL, SHA1, SHA256, SHA512, SHA3 and LSE. They are equal on all CPUs
  of the target, and libc's `__cpu_flags` holds the same value. There is
  no flag for CRC32.
- On x86_64 CPUID agrees with the system page flags.

Shown by `cpuflags.c`.

### Process creation

How do `fork`, `exec` and `posix_spawn` behave in a multi-threaded
process?

- `fork()` works in a process with 2 threads. It fails with ENOMEM when
  the parent has large private writable mappings, even untouched ones,
  because there is no overcommit. `posix_spawn` works in the same state
  (`fork.c`).
- `posix_spawn` supports `SETPGROUP`. QNX adds `SETSID` and `SETCWD`
  (`posix_spawnattr_setcwd_np(attr, dirfd)`). `SETCRED` sets uid and gid
  only (`spawncred.c`).
- Flags above 16 bits need `posix_spawnattr_setxflags`.
  `posix_spawnattr_t` and `posix_spawn_file_actions_t` are pointer-sized
  handles (header).
- `posix_spawn` has no chroot and no controlling-terminal control. There
  is no `vfork`.

### Directory descriptors

Can one descriptor both list entries and serve as the directory of an
`*at()` call or `fchdir`?

- No. Without `O_DIRECTORY`, `_readx(READDIR)` works and `fchdir`
  fails with ENOTDIR. With `O_DIRECTORY` `fchdir` works, and `_readx`
  and `lseek` fail with ENOSYS.
- `openat(dirfd, ".", O_RDONLY)` gives a readable descriptor.
- Directory descriptors are path-based. After the parent directory is
  renamed, `openat` and `fstatat` through the descriptor fail with
  ENOENT. They work again when the parent gets its name back. If a new
  directory is created at the old path, they reach that new directory
  (`fsfacts.c`).
- After the directory is replaced by a symbolic link, `openat` through a
  descriptor held on it opens a file in the link's target, and `fstat`
  of the descriptor reports the target (`rootswap.c`, and with `os.Root`
  `rootswap-go`).
- A descriptor opened without `O_DIRECTORY` stays with the directory.
  After the name is given to another directory or to a link, `fstat` on
  it still reports the first one. Both kinds agree on `/`, `/dev`,
  `/proc`, `/tmp` and `/data` (`dirfdname.c`).
- With `O_NOSYMLINK`, `open` and `openat` fail with ELOOP when any part
  of the path is a symbolic link, also the name that a directory
  descriptor is bound to (`nosymlink.c`). `os.Root` is built on these
  two facts.
- Union directories such as `/` and `/proc`: `_readx` returns one resource
  manager's entries, 6 for `/`. libc's `readdir` merges them, 10 for `/`
  (`dirfd.c`).

### Path resolution

How are `..`, `.`, a trailing slash and `PATH_MAX` handled?

- `..` and `.` are resolved textually before symbolic links: `a/../x` is
  `x` when `a` is a link to `b/c` (`paths.c`).
- A trailing slash on the source makes `rename` and `renameat` follow a
  symbolic link in the last component of the target. `"dir/"` onto a
  link to an empty directory, or onto a dangling link, succeeds by
  replacing or creating what the link points to, where `"dir"` fails
  with ENOTDIR. The two calls never differ (`renamelink.c`).
- No path, the working directory included, can exceed `PATH_MAX`, which
  is 1024. A relative `mkdir` fails with ENAMETOOLONG once the working
  directory plus the name would pass 1023 characters. `NAME_MAX` is 510
  on `/data`.
- qnx6 stores time stamps with 1 s resolution. Nanoseconds set with
  `utimensat` read back as 0.
- The default `RLIMIT_NOFILE` is 1000, soft and hard.

Shown by `fsfacts.c` where no other program is named.

### Randomness

What is the source for `crypto/rand`?

libc has no `getrandom`, `getentropy` or `arc4random_buf` (nm). The
runtime and `crypto/rand` read `/dev/urandom` (`paths.c`). The
`crypto/rand` tests pass on the target.

### Absent APIs

Which calls that other Unix ports of Go rely on are missing?

- Absent from QNX 8.0 libc (nm): `madvise`, `issetugid`, `dup3`,
  `getdents`, `getdirentries`, `statfs` and `fstatfs`, `futimes`,
  `ptrace`, `sendfile`, `preadv` and `pwritev`, `vfork`.
- `struct dirent` has no `d_type`.
- `read(2)` on a directory does not return entries. It fails with
  EISDIR, or with ENOSYS if the directory was opened with `O_DIRECTORY`.
- Directory entries are read with
  `_readx(fd, buf, n, _IO_XTYPE_READDIR, NULL, 0)`. It returns
  `struct dirent` records, keeps its position per descriptor, returns 0
  at the end, and is rewound by `lseek(fd, 0, SEEK_SET)` (a C test on
  the target).
- `unlink` and `unlinkat(..., 0)` on a directory fail with EPERM
  (`fsfacts.c`).

### Struct layouts

Where do the sizes and offsets of `stat`, `timespec`, `dirent` and
`sockaddr*` come from?

- They are generated by `cgo -godefs` from the headers for both
  architectures (`runtime/defs_qnx_amd64.go`,
  `syscall/ztypes_qnx_amd64.go`, and the same files for arm64, whose
  types are generated with `-fsigned-char`).
- `struct stat` is 120 bytes, with `st_mtim`, `st_atim` and `st_ctim` as
  `timespec` at 72, 88 and 104, inside a union that cgo flattens.
- The wait status uses the System V encoding (`WIFCONTINUED` is
  0xffff).

### Errors

Where do errno values and texts come from?

They come from `mkerrors.sh`, with the target running the generated
program, so the texts are QNX's own `strerror`. Notable values:
`ETIMEDOUT` is 260 and `ENOSYS` 89. `ENOTSUP` 48 and `EOPNOTSUPP` 103
are distinct. `ENOERROR` (-1) and `EKCALLRESTART` (-2) are internal.

### /proc

How does a program find its executable path?

`/proc/self/exefile` is a regular file that contains the path. It is not
a symbolic link (`paths.c`).

### Interrupted close

What does `close` do when a signal ends its wait for the descriptor's
server?

- libc's `close` returns EINTR without releasing the descriptor.
- There are two cases. In the first, a busy server has not yet received
  the `_IO_CLOSE` message. Nothing has happened, and the descriptor
  still works. In the second, on a channel without `_NTO_CHF_UNBLOCK`,
  the server may already have received the message and closed its file.
  `fstat` then gives EBADF.
- On a channel with that flag, a close the server has received is not
  interrupted. The resource-manager framework sets the flag by default,
  and `devb-eide`, `pipe`, `io-sock`, `procnto` and `devc-pty` have it.
- Closing again completes the close once. A server that already acted
  answers EBADF and does nothing.
- `ConnectDetach` frees the number, but the server keeps its open file
  until the process's last connection to it goes away.
- libc closes again by itself in `fclose`, `closedir` and others
  (`__libc_close_retry`, set unless `LIBC_CLOSE_NO_RETRY` is in the
  environment).
- With eight threads writing and closing qnx6 files under a signal every
  millisecond, some closes fail with EINTR, each with the descriptor left
  allocated. With one thread on a qnx6 file, pipes and TCP sockets, none
  failed.

Shown by `closeintr.c`.

### Syncing a directory

Can a directory be synced, as programs do to make a new entry durable?

- Only through a descriptor opened without `O_DIRECTORY`. `fsync` and
  `fdatasync` on an `O_DIRECTORY` descriptor fail with EINVAL, also on
  the descriptor of `opendir`.
- `openat(dirfd, ".", O_RDONLY)` from an `O_DIRECTORY` descriptor gives
  one that syncs.
- On `/dev/shmem` and on the image file system no directory descriptor
  syncs.

Shown by `dirsync.c`.

### Pseudo-terminals

Which functions open one?

`posix_openpt`, `grantpt`, `unlockpt` and `ptsname_r` are in libc. The
slave is `/dev/ttypN`. All four report failure as -1 with `errno`.
`open("/dev/tty")` gives ENXIO in a session without a terminal
(`pty.c`).

### File locks

Which kind of lock has the semantics the `go` command needs?

- `flock` is in libc and locks the open file description, as on Linux
  and the BSDs. An exclusive lock excludes a second description of the
  same file in the same process and in another process (EAGAIN, the same
  value as EWOULDBLOCK). Shared locks coexist. The lock survives the
  close of other descriptors of the file and of one of two duplicates.
  It ends with the last duplicate or when the holder is killed.
- `fcntl(F_SETLK)` locks belong to the process. A second description in
  the same process gets the lock too, and closing any descriptor of the
  file drops them.
- The two kinds exclude each other.
- A blocked `flock` or `F_SETLKW` returns EINTR when a signal arrives
  and succeeds when retried.

Shown by `filelock.c`, steps 2 to 4.

### File mappings

Is a `MAP_SHARED` mapping of a regular file the same memory as the file,
as with a unified page cache?

- No. On the qnx6 file system the mapping is a copy of the file in
  memory, one per file, shared by every mapping of it in every process.
- Stores through the mapping reach the file at `msync`, at `munmap` or
  when the process exits. Until then `pread` returns the old contents.
- Mappings do not see a `pwrite` into a mapped range, in the writing
  process or in another one, also after `fsync` and a second later. The
  copy is loaded again only by a new
  `mmap` of the file, which also refreshes the mappings that already
  exist, or by `msync(MS_INVALIDATE)`.
- If a writable mapping exists, its next write-back writes the
  mapping's contents over the `pwrite` data, also within one page.
- A `MAP_PRIVATE` mapping never shows a later `pwrite`.
- Mapping more than the file holds, rounded up to a page, fails with
  ENXIO.
- On `/dev/shmem` mappings and `pwrite` agree at once.
- A mapping lowers free memory by its size at `mmap`, touched or not.
  The memory is still charged after `munmap` and `close` and comes back
  after the file is removed (`filelock.c`, steps 5 to 8).
- An executable written through a writable mapping cannot be started for
  a short time after `munmap` and `close`. `posix_spawn` fails with
  ETXTBSY, also after `msync` and after a rename. The same bytes written
  with `write` start at once, as does a file that was only mapped
  read-only or changed with `pwrite` (`gotool-etxtbsy.c`).

Shown by `mmapfile.c`.

### C constructors

Who runs the constructors of a program?

- The loader runs the init arrays of shared libraries before `_start` is
  entered. Those of the executable are run by the start file `crt1.o`.
- An executable that enters at its own `_start` and calls `_init_libc`
  never runs its own constructors, while `_argc`, `_argv`, `environ`,
  `malloc` and `pthread_create` work (`cgo-start`).
- Init-array functions receive no arguments.
- A library with an initial-exec thread-local variable works when the
  executable links it, and one with a general-dynamic variable works
  through `dlopen` (`cgo-init`).

### Init-array functions of libraries

What does a function in an init array find, and what may it start?

- `_argc`, `_argv`, `environ` and `_auxv` are set in the executable, in
  a library the executable links and in a library loaded with `dlopen`.
  `dlsym(RTLD_DEFAULT, ...)` finds `_argc` and `_argv`. `_argv` is the
  vector on the initial stack, and the environment and the auxiliary
  vector follow it. `setenv` leaves that vector alone
  (`lib-args`).
- The init-array function of a linked library runs once before `main`.
  `malloc` works there. A thread it creates runs before the function
  returns and goes on in `main`. `__stack_chk_guard`, a pthread key and
  a signal handler set there are the same in `main` (`lib-start`).
- In a linked library the initial-exec access to a thread-local
  variable reads the initial value. On aarch64le the offset it adds to
  the thread pointer is 16 or more.
- A library loaded with `dlopen` reads its thread-local variables with
  the general-dynamic access. On aarch64le `dlopen` also loads a library
  with an initial-exec access. That access then uses offset 0 from the
  thread pointer, not the variable's offset (`lib-start`).

### Thread-local storage of C code

Where do the linker and the loader put thread-local variables?

- Every variable is at the same offset from the thread pointer in the
  main thread and in every pthread, in PIE and non-PIE executables.
- On x86_64 the block ends at the thread pointer. On aarch64le it starts
  at 16 rounded up to the `PT_TLS` alignment.
- A new thread reads initial values, also when it is created after
  another thread wrote its copies and exited (`cgo-tls`).
- The block of a shared library the executable links lies beyond the
  executable's, which stays next to the thread pointer (`cgo-tlslib`).

### Stack protection

What decides whether a stack is executable?

- The "QNX stack" note that `ld` writes. Its flags say "not executable"
  unless the link has `-z execstack`, and the main thread's stack
  follows the note, whatever `PT_GNU_STACK` says.
- The stack of a new pthread is never executable.
- On x86_64 none of the SDP's start files has a `.note.GNU-stack`
  section, so a link with an object that has one gets `ld`'s warning and
  `PT_GNU_STACK` RWE. `-z noexecstack` removes both.

Shown by `cgo-execstack`.

### Thread stacks

What can a thread learn about its stack, and what does a stack cost?

- `__tls()` returns the thread's `struct _thread_local_storage`.
  `__stackaddr` and `__stacksize` are the stack without its guard. This
  holds for the main thread (512 KB, it does not grow), for stacks libc
  allocates and for caller-supplied ones (`cgo-stack`).
- A stack libc allocates is one private anonymous mapping, present in
  full as soon as the thread runs and given back when the thread is
  joined. `MAP_LAZY` on a caller-supplied stack changes nothing. The
  guard of a stack that libc allocates is a `PROT_NONE` mapping that
  costs no memory (`cgo-threadstack`).
- A new thread does not inherit an alternate signal stack, and an
  `SA_ONSTACK` handler runs on the thread's own stack when the thread
  has none (`cgo-sigstack`).

### CPU-time timers and threads

Whose time does a per-thread timer count, and whom does it signal?

- A `CLOCK_THREAD_CPUTIME_ID` timer counts the CPU time of the thread
  that created it. `SIGEV_SIGNAL_THREAD` sends its signal to the thread
  that last called `timer_settime` on it.
- It is not deleted when its thread exits. Another thread can read and
  delete it, but `timer_settime` then fails with EINVAL.
- A thread holds one CPU-time timer at a time. A second `timer_create`
  fails with EAGAIN.

Shown by `cgo-timer`.

### Signals while a thread exits

What does a handler find on a thread that is exiting?

- libc does not block signals while a thread exits. A handler still runs
  after the start routine has returned and after the thread's key
  destructors have run.
- The destructors run with the thread's TLS intact. After them the
  thread pointer no longer leads to it.
- A destructor that blocks every signal keeps handlers from running
  after the TLS block is gone.
- On aarch64le a new thread's TLS block is installed after the thread
  starts and before its start routine runs.

Shown by `cgo-exitsig`.

### Resolver

Where is the stub resolver, and how does it report failure?

- `res_ninit`, `res_nsearch`, `getaddrinfo` and `getnameinfo` are in
  `libsocket.so.4`. There is no `libresolv`.
- `res_ninit` returns 0 and leaves `errno` at ESRCH when no local domain
  is configured, so only its result says whether it failed.
- It reads `/etc/resolv.conf` at every call and honours `RES_OPTIONS`
  and `LOCALDOMAIN`. Under a changed root it reads that root's file, and
  sockets work there once `/dev/socket` is linked into it
  (`cgo-resolv`).
- With the configuration string `_CS_RESOLVE` set, its text takes the
  place of the file, and `_CS_DOMAIN` is the search list (`resolvcs.c`).
  The Go resolver reads the same strings and follows a change within
  five seconds.

### Users and groups

What do the libc database functions return?

- `uid_t` and `gid_t` are signed 32-bit. An entry with uid 4294967294
  reads back as -2.
- `getpwnam_r`, `getpwuid_r`, `getgrnam_r` and `getgrgid_r` return 0
  with a NULL result for a missing entry. They return ERANGE for a
  buffer that is too small. A buffer of the size
  `sysconf(_SC_GETGR_R_SIZE_MAX)` returns can also get ERANGE.
- `getgrouplist` with a buffer that is too small returns -1 and leaves
  the count at the buffer size. With one that is large enough it returns
  the groups, the base group first.

Shown by `cgo-pwgrp`.

### Terminals and job control

What can a session leader and its children do with a terminal?

- A program started from an ssh session without a terminal starts with
  SIGTSTP, SIGTTIN and SIGTTOU ignored, inherited from the boot script
  through sshd.
- libc maps `TIOCSCTTY` to `tcsetsid`, and it works for a session leader
  without a terminal.
- Only the session leader may give up the terminal (`TIOCNOTTY`). Other
  processes get EPERM. Afterwards `tcgetsid` returns 0.
- `tcsetpgrp` and `TIOCSPGRP` move the foreground group.
- A background group that reads is stopped by SIGTTIN, and one that
  writes with `TOSTOP` set by SIGTTOU. The suspend and interrupt
  characters reach the foreground group.
- Under a changed root a program is looked up in the new root, and one
  whose shared libraries are not there fails with ELIBACC.

Shown by `ttyjob.c`, 26 checks.

## QNX-native Go: package neutrino

`qnx/neutrino` gives Go programs the kernel's message passing: channels,
connections, send, receive and reply, pulses, timeouts, `name_attach`
and `name_open`, events delivered from a server to a client, vectored
messages, and `devctl` as a client.

`qnx/neutrino/resmgr` is a resource manager written in Go. It registers
a file or a directory and answers the I/O messages that `open`, `read`,
`write`, `stat`, `readdir`, `unlink` and `close` send. So
`cat /dev/gostats` reads from a Go program
(`qnx/neutrino/examples/gostats`), and `ls -l`, `find` and `rm` work
below a directory served by one.

The packages use no cgo. They call libc through assembly trampolines and
the runtime's entry points for package `syscall`, as
`golang.org/x/sys/unix` does on darwin and openbsd. They need no change
to the standard library. The C framework for resource managers
(`resmgr_*`, `dispatch_*`, `iofunc_*`) needs C callbacks, so the Go one
speaks the message protocol itself.

The table gives the QNX behaviour the package relies on. Each item is
shown by `qnx/tests/neutrino/facts.c` and checked by
`scripts/neutrino-check.sh` (`evidence/<arch>/neutrino.txt`).

| Topic | QNX 8.0 behaviour | What the package does |
|---|---|---|
| Blocking | `MsgReceive` and `MsgSend` block the thread in the kernel. | They go through the runtime's blocking system-call entry, so other goroutines run. A test blocks 1,000 goroutines in receive. |
| `EINTR` in receive | A signal makes `MsgReceive` return `EINTR` and nothing is dequeued. Go's preemption signal does this constantly. | Retried. |
| `EINTR` in send | A `MsgSend` interrupted while waiting for the reply returns `EINTR` although the server has the message. A retry would deliver it twice. With `_NTO_CHF_UNBLOCK` on the channel the server gets an unblock pulse instead. | Signals are blocked on the thread for the duration of `MsgSend`. Under a flood of preemption signals no round trip was lost, duplicated or corrupted (`evidence/x86_64/neutrino.txt`). |
| Timeouts | `TimerTimeout` applies to the very next kernel call, even a non-blocking one. | It is armed inside the same assembly helper that makes the call. |
| Threads | A message can be replied to from a different thread than the one that received it. Channel and connection IDs are process-wide. | Goroutines may reply from anywhere. |
| Error returns | The `_r` variants differ in sign: some return a positive errno (`MsgDeliverEvent_r`, `MsgRegisterEvent_r` among them), others a negative one (`MsgSendv_r`, `MsgReplyv_r`). | Handled per call. A negative reply status is rejected because it cannot be told from an error. |
| Names | `name_attach` makes the channel deliver disconnect and unblock pulses. No `_IO_CONNECT` reaches the server for `name_open`. | The package answers the kernel pulses itself. |
| Path registration | `pathmgr_link(path, 0, 0, chid, 0, _FTYPE_ANY, PATHMGR_FLAG_SELF)` registers a path. Closing the returned ID or exiting removes it. As uid 1000 the call fails with EPERM. | `resmgr.Register`, `Server.Close`. |
| Several paths | The handle given to `pathmgr_link` comes back in each connect message. | One channel can serve any number of links (`Server.Link`). `Serve` may run on several goroutines. Requests on one open file run one at a time. |
| Events to clients | A server can deliver only an event the client registered for it (`MsgRegisterEvent`). For an event that is unregistered, or registered for another server, `MsgDeliverEvent` fails with EACCES. The receive ID of a message stays usable for delivery after the reply. After the client detaches, delivery fails with ESRCH. Once the same client has connected again, the old ID reaches the new connection. With `SIGEV_FLAG_UPDATEABLE` the server chooses the pulse's value. | `PulseEvent`, `Event.Register`, `ReceiveID.DeliverEvent`. A server drops a client's receive IDs at the disconnect pulse, before the connection ID is released (`Channel.SetManualDetach`). |

A Send, Receive and Reply round trip between goroutines makes no
allocation (`evidence/x86_64/neutrino.txt`).

### Directories

The behaviour is measured with a resource manager built on the C
framework (`qnx/tests/neutrino/dirfacts.c`).

- A listing is a connect with `OPEN`, then `_IO_READ` with xtype
  `_IO_XTYPE_READDIR` until it returns 0. Records are `struct dirent`,
  8-byte aligned, with `.` and `..` first and `d_offset` the position of
  the next entry.
- `ls` sends an `lstat` for every entry when the records carry no stat
  data.
- `cd` and `access` send a connect with no combined message.
  `open(O_DIRECTORY)` only stats. `rm` sends `UNLINK` with mode
  `S_IFLNK`, and `rmdir` with `S_IFDIR`. `mv` sends `RENAME` with the
  old path as an extra part.
- The extra part of a connect message starts at the path's end rounded
  up to 8 bytes (`dirfacts.c`).
- The C framework's defaults answer unlink, rename and mknod with
  ENOSYS.
  It accepts chmod, chown and utime and applies them: stat shows the new
  mode, owner and times with ctime updated, also for the directory
  itself. By path they arrive combined with the connect message, by
  descriptor as bare messages (`futimens` in the 40-byte `_io_utime64`
  form).

In the Go package a handler with `Lookup` and `ReadDir` is linked as a
directory. Optional interfaces add create, remove, mkdir and rename
within a directory. One listing is a snapshot. The records equal the C
framework server's byte for byte. chmod, chown and utime are accepted as
the C defaults accept them. A handler that implements `AttrSetter` keeps
the new mode, owner and times. `qnx/neutrino/examples/memdir` does, and
gives the same output as the C server for 25 commands. A rename across
directories gets EXDEV, and `mv` then copies and removes.

### Notification

The behaviour of `poll`, `select`, `ionotify` and the `fcntl` flags is
measured with a C framework server that uses `iofunc_notify`
(`qnx/tests/neutrino/notifyfacts.c`).

- `fcntl(F_GETFL)` and `fcntl(F_SETFL)` arrive as `_IO_DEVCTL` with
  `DCMD_ALL_GETFLAGS` and `DCMD_ALL_SETFLAGS`.
- `poll()` and `select()` send `_IO_NOTIFY` with action POLLARM, the
  extended conditions and the number of descriptors. `ionotify()` sends
  the plain conditions, and extended conditions without descriptors are
  refused with EINVAL.
- A condition that holds is reported in the reply, and nothing is armed.
  Otherwise one event is delivered at the next change. For an arm with
  extended conditions, the conditions met are ORed into the event's
  value and the negated extended ones are put into its code, which the C
  library's `poll()` reads.
- A `poll()` that times out sends no disarm.
- Arms are kept per client descriptor. A descriptor, its dup and a
  second open, each armed, give three pulses for one write.
- When a server answers ENOSYS, `poll()` and `select()` try again
  without the extended conditions and then report the descriptor ready
  at once.

In the Go package a File that implements `Pollable`
(`Poll() (Events, <-chan struct{})`, with `Read` and `Write` returning
`ErrWouldBlock`) gets all of it from the Server:

- reads and writes that wait (EINTR when the client is unblocked, EBADF
  at close), or EAGAIN with `O_NONBLOCK`,
- the `fcntl` flags,
- one-shot arms delivered with `MsgDeliverEvent`, dropped at close and
  at the disconnect pulse before the connection ID can be reused.

C clients wait with `poll()` and `select()`. Package os puts such a path
into the Go runtime's poller, so `SetReadDeadline` works on it, also
when the process opens a path it serves itself. The Server reports the
plain conditions. It serves an EDGEARM as a TRANARM. An arm made on a
dup goes with that dup, where the C framework keeps it.

A File that is not `Pollable` answers `_IO_NOTIFY` with ENOSYS. `poll`
and `select` then report it ready at once, and package `os` uses blocking
I/O on it.

### What the tools send

`cat` sends open, read twice, close. `echo x >` sends open,
`devctl(DCMD_CHR_ISATTY)`, dup, close, write, close. `ls -l` sends a
combined connect with stat.

The Go package handles these messages and the directory, attribute,
`fcntl` and notify messages above. A File that implements `Devctler`
gets its devctls. Others get `ENOTTY`. `isatty` asks with a devctl. The
package answers `_IO_PATHCONF` as `iofunc_pathconf` does. A write with `O_APPEND` goes to the
end of the file. The rest gets `ENOSYS`.

### Device control

`neutrino.Devctl` sends a device control command to the resource manager
behind a descriptor, with `devctl` of the C library. `DevctlTimeout`
gives up after a time, and `DevctlV` gathers and scatters the data.
`DevctlNone`, `DevctlFrom`, `DevctlTo` and `DevctlToFrom` build a
command as the macros of `devctl.h` do. The behaviour it relies on is
shown by `qnx/tests/neutrino/devctlfacts.c`:

- `devctl` returns EOK or a positive errno. It leaves `errno` alone, and
  it leaves `dev_info` alone when it fails.
- A server's ENOSYS reaches the caller as ENOTTY.
- A server that replies with status 77 makes `devctl` return -77. A
  status of -EIO makes it return EIO, so a negative status cannot be
  told from an error.
- The message header is 16 bytes. Data goes to the server only with
  `DEVDIR_TO` and comes back only with `DEVDIR_FROM`. `devctlv` sends
  and receives its parts even without direction bits, and gives the
  server the larger of the two totals as the size.
- A `TimerTimeout` armed before `devctl` applies to its message.
- If a signal arrives while `devctl` waits for the reply, the call
  returns EINTR although the server has the command. The server's reply
  then fails with ESRCH.

`Devctl` therefore blocks signals on the thread for the call, as `Send`
does, and gives up the P while it waits. A round trip does not allocate.
A server of package `resmgr` answers through a File that implements
`Devctler`, and a Go client gets the same answers from it as a C client.

### Permissions

The behaviour is measured with a C framework server
(`qnx/tests/neutrino/rmfacts.c`). `iofunc` checks every open and every
attribute change against the mode, owner and group of the file and the
credentials of the client. It verifies an `_IO_DUP` before it shares an
open file.

The Go server reads the client's credentials with `ConnectClientInfo` at
open and applies the same rules: owner, group with supplementary groups,
other, root, and the abilities that override them. Changes to a
directory need write permission. A dup is accepted from the same
process, from the loader for a child, or after `ConnectDupFd` verified
it. The answers equal the C server's for a client that is not root, with
one stricter case: `chown(x, -1, own group)` by a user who does not own
`x` is refused (TestAccess, TestDirAccess, TestDupVerify).
`Options.NoAccessCheck` turns the mode checks off.

### Other packages of the module

Four more packages cover what a QNX program uses in addition to
messages. They call the C library the same way, without cgo.

| Package | What it gives | QNX 8.0 behaviour it shows |
|---|---|---|
| `sched` | Policy, priority and runmask of the calling thread. `Run` locks a goroutine to its thread, gives the thread a policy and a priority, calls a function and puts the thread back. | Only the locked thread has the priority: the runtime creates its threads with the policy and priority the process started with (`qnx/tests/threadprio`). Root may use priorities 1 to 253, another user 1 to 63. On the 4-CPU targets a runmask is one CPU or all CPUs: the ten sets of two or three CPUs fail with EINVAL (TestRunMask). |
| `slog2` | The system log: buffer sets, severities, and a `log/slog` handler. | Registering and writing need no privilege. `slog2info` shows the messages. The Go linker records `libslog2.so.1` as a needed library only for a program that uses the package. |
| `timer` | Kernel timers that deliver a pulse to a channel at each expiry, their tolerance, and `ClockCycles`. | The kernel handles a timer at the clock tick after its expiry, and the tick is 1 ms. A tolerance above 0 and below the tick makes a high-resolution timer, handled at its expiry (root has the ability it needs). A tolerance of a tick or more does not change the resolution. A timer pulse that carries the sender's priority arrives at the priority the process started with. |
| `memlock` | `mlockall` and `munlockall`. | The memory of a process is committed and resident when it is mapped, so the call changes nothing that a Go program can measure. It needs root. |

A server chooses how priority reaches it. On a channel without
`ChannelFixedPriority` the receiving thread takes the priority of each
client, as QNX servers do (TestPriorityClients, and the C client
`qnx/tests/serverprio/prioclient.c`). On a channel with `ServerFlags` a
goroutine in `sched.Run` keeps the priority it was given
(`qnx/neutrino/examples/prioserver`). A periodic server receives its
ticks as pulses on the channel it already serves
(`qnx/neutrino/examples/periodic`).

## Using the port

**Place in a QNX system.** A Go program runs beside the system's real-time C and
C++ processes and talks to them through message passing
(`qnx/neutrino`). Runtime threads
(scheduler, garbage collector, monitor) inherit the scheduling policy
and priority of the process that starts the program (`threadsig.c`).

**Priority of a server.** A thread that receives a message on a channel
without `_NTO_CHF_FIXED_PRIORITY` runs at the sender's priority until
its next receive. In a Go server every goroutine scheduled on that
thread in the meantime also runs at that priority. `neutrino.ServerFlags` therefore includes
`ChannelFixedPriority`, and a Go server on such a channel runs at the
priority its process was started with (TestServerPriority and the
priority step of `evidence/<arch>/neutrino.txt`). The channel that
`name_attach` creates inherits the client's priority. A resource manager
made with `Options.InheritPriority` serves each request at its client's
priority on a thread of its own, as a C framework server does
(TestInheritPriority).

**Network poller.** A descriptor has one poll registration. Registering
a descriptor a second time (`os.NewFile` twice for one non-blocking
descriptor) moves it to the newer File, as with kqueue. Arming is a
message to the descriptor's server, made as a system call. Notification
is verified against `pipe`, `io-sock`, `devc-pty`, qnx6 files,
`procnto`, a resource manager built on the C framework's `iofunc_notify`
and one written in Go (`qnx/neutrino/resmgr`). To wait on a
descriptor that another goroutine reads, use deadlines or
`RawConn.Read`, or call `poll` on a `dup` of it. A `poll` or `select` by
the thread that armed a descriptor clears the arm (`ionotify2.c`). A
goroutine waiting on a descriptor whose server process dies returns
EBADF.

**Memory.** The heap is committed when used and returned to the system
by remapping (see "Memory" under "Design"). A Go process on QNX gives
freed heap back (`evidence/<arch>/facts/memreturn.txt`). Size the
system for what the program commits, because QNX does not overcommit.

**`golang.org/x/sys`.** `unix` and `cpu` are ported (`patches/x-sys/`,
tests pass on both targets). Functions
QNX libc does not have are absent, not emulated. Interrupted calls are
restarted as in package `syscall`.

**Databases on file mappings.** bbolt runs with three changes, kept in
`patches/showcase/bbolt/`: no `madvise`, the file grown to the mapping
size, and `msync(MS_INVALIDATE)` after each write. That is what a store
that reads through a mapping and writes with `pwrite` needs on qnx6 (see
"File mappings" under "QNX 8.0 facts", `mmapfile.c`).

**Go toolchain on the target.** `go build`, `go run`, `go test`,
`go vet`, `gofmt` and `go install pkg@version` work on both targets
(`evidence/<arch>/gotool.txt`, `evidence/<arch>/showcase.txt`), and the
standard library's tests run with it. The toolchain check, `go build
std` included, leaves more than 1.1 GB of a 2 GB target free.

**CPU count.** `GOMAXPROCS` defaults to the number of CPUs in the
runmask the program starts with, so a program started with `on -C` sizes
itself (TestCPUCountRunmask, `evidence/<arch>/facts/cpucount-go.txt`).

**Directories that are renamed.** An `*os.File` of a directory follows
the name it was opened with, as every directory descriptor on QNX does.
A program that must notice when the directory behind a name was replaced
opens it with `os.OpenRoot`. The Root then answers ESTALE, and its opens
pass `O_NOSYMLINK` (see "`os.Root`" under "Design",
`evidence/<arch>/facts/rootswap-go.txt`).

**Time zone.** `time.Local` follows `$TZ` and, without `$TZ`, the
configuration string `_CS_TIMEZONE`, as `date` does. Both are read the
way libc reads them: the name of a zone file under `/usr/share/zoneinfo`
where zone files are installed, otherwise a POSIX TZ string (`JST-9`,
`EST5EDT4,M3.2.0/2,M11.1.0/2`). The SDP ships no zone files. For named
zones (`time.LoadLocation("Europe/Berlin")`) set `ZONEINFO`, import
`time/tzdata` or build with `-tags timetzdata`.

**Build modes.** Programs are pure Go by default (`CGO_ENABLED=0`), and
cgo works with the SDP's GCC. The build modes are `exe`, `pie`,
`c-archive` and `c-shared`. Go shared libraries are linked to the program
that uses them (`-lname`). They use the initial-exec model for
thread-local storage, which is for libraries present when the program
starts.

**Open files.** A Go program keeps the soft limit on open files it starts
with (1000 by default, soft and hard). A program that wants more calls
`syscall.Setrlimit`.

**Child processes.** `os/exec` starts children with `posix_spawn`. With
`SysProcAttr` chroot, credentials or terminal control it uses `fork`,
because `posix_spawn` cannot express these. So does a child whose working
directory cannot be opened for reading, and a child of a process that
raised its limit on open files.

**Interrupted calls.** `syscall` and `golang.org/x/sys/unix` restart calls
that a signal interrupts. `select`, `poll` and `nanosleep` report EINTR as
they do with `SA_RESTART` elsewhere.

**Reading directories.** `File.Read` on a directory returns EISDIR.
`syscall.ReadDirent` is implemented on libc directory streams, as on
darwin. Package os does not use it.

**C code in a Go program.**

- Build on a host with the SDP:
  `CGO_ENABLED=1 CC=ntox86_64-gcc GOOS=qnx GOARCH=amd64 go build`
  (`ntoaarch64-gcc` for arm64).
- C and Go call each other in both directions, from Go threads and from
  threads C creates. C thread-local variables, C constructors, C++,
  `errno`, callbacks and CPU profiles across the boundary are checked on
  both targets (`evidence/<arch>/cgo/programs.txt`).
- C code called from Go runs on a thread with libc's default stack,
  256 KB (512 KB on the main thread). Code that needs a larger stack must
  run on a thread created with that size.
- QNX has no `SA_RESTART`, and the Go runtime sends signals for
  preemption, profiling and `os/signal`. C code that waits in `poll`,
  `select`, `nanosleep` or `sem_timedwait` must repeat the call on
  `EINTR` or block signals around it with `pthread_sigmask`
  (`evidence/<arch>/cgo/eintr.txt`).
- The exit of a child process interrupts nothing: SIGCHLD keeps its
  default action unless the program asks for it with `os/signal`.
- A thread that C creates and that never calls Go should start with
  signals blocked (`pthread_sigmask` before `pthread_create`).

## Targets

Both targets are QEMU images built with the SDP's `mkqnximage`
(`scripts/mk-target.sh`) and reached over ssh.

- x86_64: `QNX qnx8go 8.0.0 2026/10/30-09:10:05EDT x86pc x86_64`, KVM,
  4 CPUs, 2 GB.
- aarch64le: `QNX qnx8go 8.0.0 2026/10/30-09:09:47EDT QEMU_virt aarch64le`,
  `virt-4.2` machine, emulated Cortex-A57, 4 CPUs, 2 GB.
- Mounts: IFS at `/`, `/system` (qnx6, read-only), `/data` (qnx6, 4 GB,
  65,536 inodes). `/tmp` is a symbolic link to `/data/var/tmp`.

The test gates on aarch64le run with QEMU's single-threaded emulation
(`QNX8GO_TARGET_TCG=single scripts/target-up.sh`), which keeps the order
of an atomic store and a later load, as arm64 requires (`seqcst.c`).
