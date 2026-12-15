# qnx8-go: Go for QNX OS 8.0

[![build](https://github.com/Hyeon-moGu/qnx8-go/actions/workflows/build.yml/badge.svg)](https://github.com/Hyeon-moGu/qnx8-go/actions/workflows/build.yml)

Go 1.27.4 ported to QNX OS 8.0 on x86_64 and aarch64le (`GOOS=qnx`,
`GOARCH=amd64` or `arm64`). Go's own tests pass on QNX 8.0. All 254
standard-library packages with tests pass on both architectures, 7,862 tests
and examples on x86_64 and 7,851 on aarch64le, none failing. So do all 113
packages of the compiler, linker and `go` command on x86_64. Programs are
linked by Go's own linker against QNX's libc and cross-compile on Linux or
Windows without the QNX SDP.

The module [`qnx/neutrino`](qnx/neutrino/doc.go) gives Go programs QNX's own
interfaces in pure Go, with no cgo (Go's bridge to C code): messages and
pulses, `name_attach`, resource managers that serve paths, thread priority,
kernel timers and slog2. Its resource managers answer the QNX I/O messages
themselves, in Go. In the runtime, the network poller waits for `ionotify` pulses.

A QNX product often needs network services beside its real-time code:
gateways, telemetry agents, cloud and messaging clients, tools. With this port
they can be written in Go and run on the QNX target itself, as QNX processes
next to the C and C++ ones, with no second operating system. They reach the C
side through message passing and the pathname space. Hard deadlines stay in C,
and Go takes the work around them. nats-server (messaging), mochi-mqtt (an
MQTT broker), grpc-go (RPC) and bbolt (an embedded key-value store) run on QNX
with this port.

A Go server registers a name and answers messages
([`doc.go`](qnx/neutrino/doc.go)):

```go
runtime.LockOSThread() // this thread takes each client's priority, as in C
ch, _ := neutrino.Attach("demo")
buf := make([]byte, 512)
var m neutrino.Message
for {
	n, err := ch.Receive(buf, &m)
	if err != nil { ... }
	if m.IsPulse() { continue }
	m.Reply(0, bytes.ToUpper(buf[:n]))
}
```

On the x86_64 target the C client [`client.c`](qnx/tests/neutrino/client.c)
finds [`msgserver`](qnx/neutrino/examples/msgserver/main.go), a longer form of
this loop, with `name_open` and calls it with `MsgSend` and `MsgSendPulse`
(selected lines of [`evidence/x86_64/neutrino.txt`](evidence/x86_64/neutrino.txt)):

```
$ ./neutrino-client go-msg-demo
client: name_open(go-msg-demo): ok (coid 0x40000001)
client: upper: ok (12 bytes, status 12, reply matches byte for byte)
client: upper 6000 bytes (longer than the server's receive buffer): ok (6000 bytes, status 6000, reply matches byte for byte)
client: MsgSendPulse x3 (codes 1-3): ok
client: subscribe: ok (3 events delivered by the server after its reply to the subscription, values 1001-1003)
```

**[Quick start](#quick-start)** · **[Tutorial](docs/TUTORIAL.md)** ·
**[Results](#results-on-qnx-os-80)** · **[How it uses QNX](#how-it-uses-qnx)** ·
**[Using the port](docs/PORTING_NOTES.md#using-the-port)**

## Results on QNX OS 8.0

| Result | On | Logs |
|---|---|---|
| 254 of 254 standard-library packages with tests pass `go test -short`, Go's short mode | x86_64, aarch64le | [x86_64](evidence/x86_64/std/SUMMARY.txt), [aarch64le](evidence/aarch64le/std/SUMMARY.txt) |
| The same 254 pass as a non-root user (uid 1000), and with the test binaries built as PIE | x86_64 | [user](evidence/x86_64/std-user/SUMMARY.txt), [PIE](evidence/x86_64/std-pie/SUMMARY.txt) |
| 254 of 254 pass without `-short`: `archive/zip`, which tests archives with 4 GB central directories, on an 18 GB target, the other 253 on 6 GB | x86_64, aarch64le | x86_64 [253](evidence/x86_64/std-long/SUMMARY.txt) and [`archive/zip`](evidence/x86_64/std-long/archive_zip-18G.txt), aarch64le [253](evidence/aarch64le/std-long/SUMMARY.txt) and [`archive/zip`](evidence/aarch64le/std-long/archive_zip-18G.txt) |
| 113 of 113 packages under `cmd` (compiler, linker, `go` command) pass `go test -short` | x86_64 | [x86_64](evidence/x86_64/cmd/SUMMARY.txt) |
| Go's cgo suites and 12 standard-library packages, among them `runtime`, `os`, `net` and `syscall`, pass with cgo and the SDP's GCC | x86_64, aarch64le | [x86_64](evidence/x86_64/cgo/SUMMARY.txt), [aarch64le](evidence/aarch64le/cgo/SUMMARY.txt) |
| Go code as a C archive and as a C shared library, called from C and C++ programs | x86_64, aarch64le | [x86_64](evidence/x86_64/cbuildmode.txt), [aarch64le](evidence/aarch64le/cbuildmode.txt) |
| `go build`, `go test` and `go vet` run on QNX itself | x86_64, aarch64le | [x86_64](evidence/x86_64/gotool.txt), [aarch64le](evidence/aarch64le/gotool.txt) |
| Messages, pulses, `devctl` and a resource manager in pure Go, with C clients | x86_64, aarch64le | [x86_64](evidence/x86_64/neutrino.txt), [aarch64le](evidence/aarch64le/neutrino.txt) |
| A nats-server cluster, mochi-mqtt, grpc-go and bbolt | x86_64, aarch64le | [x86_64](evidence/x86_64/showcase.txt), [aarch64le](evidence/aarch64le/showcase.txt) |
| go-isatty, `x/term`, creack/pty and six packages of `x/net`, with qnx support, pass their own tests | x86_64, aarch64le | [x86_64](evidence/x86_64/libs.txt), [aarch64le](evidence/aarch64le/libs.txt) |

The targets run QNX OS 8.0.0 in QEMU 8.2 with 4 CPUs and 2 GB of memory, 6 GB
for the runs without `-short` and for `cmd`. C code is built with the GCC
12.2.0 of QNX SDP 8.0. Each package runs as its own test binary on the target.
In the standard-library and `cmd` runs the `go` command is there too, so tests
that build and run programs run. A package passes when its binary exits 0
after its final `PASS`, and crashes and timeouts count as failures.
[`scripts/test-table.sh`](scripts/test-table.sh) prints the totals of a
`SUMMARY.txt`, and [`docs/TEST_STATUS.md`](docs/TEST_STATUS.md) gives every run
with its environment and test counts.

## Quick start

On an x86_64 Linux host with git, curl and python3, and access to go.dev and
go.googlesource.com:

```sh
git clone https://github.com/Hyeon-moGu/qnx8-go && cd qnx8-go
scripts/fetch-upstream.sh     # Go 1.27.4 at the pinned commit, and a bootstrap Go
scripts/apply-patches.sh      # apply the 28 patches
scripts/build-go.sh           # build the toolchain
export PATH=~/qnx8go-work/go/bin:$PATH     # the default work directory, QNX8GO_WORK
cd qnx/hello/fmt && GOOS=qnx GOARCH=amd64 go build -trimpath -o hello-fmt main.go
sha256sum hello-fmt    # 79b7438dfbb4691acf83919a27bc82cc00f8d1ee068e4335a6c092ea12fcdb78
```

`hello-fmt` is a QNX executable for x86_64 (`GOARCH=arm64` gives one for
aarch64le). Copied to a QNX 8.0 system, it prints
`hello from Go on QNX (fmt): GOOS=qnx GOARCH=amd64 go1.27.4` and the host
name. Its SHA-256 is that of the binary that ran on the target, built on Linux
and on native Windows ([`crosshost.txt`](evidence/x86_64/crosshost.txt)). The
workflow [`build.yml`](.github/workflows/build.yml) rebuilds it on every push,
checks the hash and cross-compiles `std`, `cmd` and the Go code of this
repository for both architectures
([`scripts/host-check.sh`](scripts/host-check.sh)).

With QNX SDP 8.0 and QEMU set up as in [`docs/BUILDING.md`](docs/BUILDING.md),
three more commands from the repository root build an x86_64 target, boot it
and repeat the standard-library run:

```sh
scripts/mk-target.sh
scripts/target-up.sh
scripts/gate-std.sh           # writes evidence/x86_64/std/SUMMARY.txt
```

## What you can build

### QNX interfaces from Go

[`qnx/neutrino`](qnx/neutrino/) is a Go module with six packages:

- `neutrino`: channels, messages, pulses, `name_attach` and `name_open`, `devctl`
- `resmgr`: resource managers
- `sched`: thread policy, priority and runmask
- `timer`: kernel timers that deliver pulses
- `slog2`: a `log/slog` handler for the system logger
- `memlock`: locking the process's memory

They call the C library through assembly trampolines, as the runtime does, so
a server builds with `CGO_ENABLED=0`. A goroutine blocked in `MsgReceive`
holds one OS thread, and the other goroutines keep running. The module needs
the patched toolchain and nothing else. A program that imports
`golang.org/x/sys` builds for qnx with a `replace` that points at its patched
checkout ([`docs/BUILDING.md`](docs/BUILDING.md#golangorgxsys-and-qnxneutrino)).

In `resmgr` a path is served by a `Handler` with `Open` and `Stat`, and each
open by a `File` with `Read`, `Write` and `Close`. The C framework for
resource managers (`resmgr_*`, `dispatch_*`, `iofunc_*`) calls back into C, so
`resmgr` answers the messages of `sys/iomsg.h` itself. The example [`gostats`](qnx/neutrino/examples/gostats/main.go)
publishes the state of its own runtime as `/dev/gostats`:

```go
// qnx/neutrino/examples/gostats/main.go, shortened
func (s *stats) Open(ctx context.Context, req *resmgr.OpenRequest) (resmgr.File, error) {
	return &file{s: s, snap: s.text()}, nil
}

func (f *file) Read(ctx context.Context, p []byte, off int64) (int, error) {
	if off >= int64(len(f.snap)) {
		return 0, nil
	}
	return copy(p, f.snap[off:]), nil
}

// in main: srv, err := resmgr.Register(*path, s, &opts), then srv.Serve()
```

```
$ cat /dev/gostats
goroutines: 4
heap in use: 491520 bytes
gc cycles: 0
uptime: 381ms
GOMAXPROCS: 4
```

`echo gc > /dev/gostats` runs the collector, and the next `cat` shows
`gc cycles: 1` ([`evidence/x86_64/neutrino.txt`](evidence/x86_64/neutrino.txt)).
The same package serves directories, where `ls -l`, `find`, `mv` and `rm`
work, and files that C programs wait on with `poll()` and `select()`. Opens
and attribute changes are checked against the file's mode, owner and group
and the client's credentials, after the rules of `iofunc_check_access`. For 25
shell commands the output is the same as with a C resource manager, and the
directory records match byte for byte. When a
Go server dies, QNX removes its paths and names, and a restarted copy serves
again ([`evidence/x86_64/tutorial.txt`](evidence/x86_64/tutorial.txt)).

### One service, three interfaces

The [tutorial](docs/TUTORIAL.md) builds a sensor hub in six steps: one Go
process that answers QNX messages, serves files under `/dev/hub` and speaks
HTTP. Each interface runs in its own goroutine over one in-memory store:

```go
// qnx/tutorial/step4-messages/main.go, shortened
st := hub.NewStore()
err := hub.Run(ctx,
	func(ctx context.Context) error { return hub.Simulate(ctx, st, time.Second) },
	func(ctx context.Context) error { return hub.ServeHTTP(ctx, *addr, hub.NewHandler(st)) },
	func(ctx context.Context) error { return devfile.Serve(ctx, *dir, st) },
	func(ctx context.Context) error { return hubmsg.ServeName(ctx, *name, st) },
)
```

A C program calls it with `MsgSend` and waits for its pulses, and the shell
reads and writes its files
([`evidence/x86_64/tutorial.txt`](evidence/x86_64/tutorial.txt)).

### Go code in C and C++ programs

With the SDP's GCC, a Go package builds as a C archive or as a C shared
library and is linked into a C or C++ program:

```sh
cd qnx/tests/cgo/carchive     # no go.mod here, so GO111MODULE=off
GO111MODULE=off GOOS=qnx GOARCH=amd64 CGO_ENABLED=1 CC=ntox86_64-gcc AR=ntox86_64-ar \
    go build -buildmode=c-archive -o libgolib.a ./golib
ntox86_64-g++ -Wl,-z,noexecstack -I. -o carchive-cxx cxx.cc libgolib.a -lsocket
```

With `-buildmode=c-shared -o libgolib.so` the library is linked into the
program at build time (`-L. -lgolib`). The Go runtime starts before `main`. C and C++
threads call the exported functions at the same time, Go calls back into C,
and the program's own signal handlers keep working. Each program runs three
times on both targets, with the archive and with the shared library
([x86_64](evidence/x86_64/cbuildmode.txt),
[aarch64le](evidence/aarch64le/cbuildmode.txt)). Go's own suites for the two
build modes, `testcarchive` and `testcshared`, pass on both targets
([x86_64](evidence/x86_64/cbuildmode-suites.txt),
[aarch64le](evidence/aarch64le/cbuildmode-suites.txt)).

### Programs from the Go ecosystem

Each program is built at its tag in [`qnx/showcase/VERSIONS`](qnx/showcase/VERSIONS)
and driven on the target by a client in [`qnx/showcase/`](qnx/showcase/) that
counts what it sent and compares contents
([x86_64](evidence/x86_64/showcase.txt),
[aarch64le](evidence/aarch64le/showcase.txt)).
[`scripts/showcase-fetch.sh`](scripts/showcase-fetch.sh) points their
`golang.org/x/sys` to its qnx version from [`patches/x-sys/`](patches/x-sys/)
with a `replace`.

| Program | Changes to its code | What ran on QNX |
|---|---|---|
| nats-server v2.15.3 | 3 patches, +184 lines: process, memory and disk statistics on qnx | publish and subscribe of 100,000 16-byte and 10,000 64 KiB messages, a fan-out to 200 connections. JetStream (NATS persistence): 50,000 messages stored with acks and read back, intact after a restart. |
| nats-server, a cluster of three servers on one target | the same binary | a replicated stream of 50,000 messages. The leader killed with SIGKILL during 20,000 more: every acked message present once, and the killed server caught up. |
| mochi-mqtt v2.7.9 | none | QoS 0, 1 and 2 with 10,000 messages each, retained messages, a last-will message after a client was killed, 500 clients |
| grpc-go v1.85.0 | none | unary and streaming calls, plain and with TLS, 10,000 unary calls |
| bbolt v1.5.0 | 3 patches, +100 lines: no madvise, the file grown to the mapping size, the mapping kept current | 10,000 keys in 100 transactions, reopened, half updated in place, verified |

## Priorities and real time

A Go service is an ordinary QNX process, under the same scheduler as the C
ones.

- The runtime starts its threads at the priority the process was started
  with, and nothing in it raises that priority
  ([`threadprio.txt`](evidence/x86_64/facts/threadprio.txt)).
- A thread that receives a message takes the sender's priority. Goroutines
  share threads, so an inherited priority would carry over to unrelated
  goroutines. Channels made with `neutrino.ServerFlags`, and those of
  `resmgr`, therefore have `_NTO_CHF_FIXED_PRIORITY`. The example
  [`prioserver`](qnx/neutrino/examples/prioserver/main.go) at FIFO 30 received
  100 messages from clients at priority 10, stayed at 30 and logged each to
  slog2 ([`neutrino.txt`](evidence/x86_64/neutrino.txt)).
- A resource manager made with `Options.InheritPriority` handles each request
  at its client's priority, on a thread of its own, as a C resource manager
  does. Clients at priorities 6, 15 and 30 were served at 6, 15 and 30
  ([`neutrino.txt`](evidence/x86_64/neutrino.txt)). On the channel of
  `neutrino.Attach`, as on that of `name_attach` in C, the receiving thread
  takes the client's priority, so the server at the top locks its goroutine
  to that thread.
- `sched.Run` runs one function at a given policy and priority on a locked
  thread, and only that thread changes. A kernel timer sends its expiries as
  pulses to the goroutine's channel:

  ```go
  // qnx/neutrino/examples/periodic/main.go, shortened, error checks left out
  ch, _ := neutrino.NewChannel(neutrino.ServerFlags)
  conn, _ := neutrino.Connect(neutrino.LocalNode, 0, ch.ID())
  ev := neutrino.PulseEvent(conn, *prio, tickCode, 0)
  tm, _ := timer.New(timer.Monotonic, &ev)
  sched.Run(sched.FIFO, *prio, func() {
  	tm.SetAt(timer.Monotonic.Now()+10*time.Millisecond, *period)
  	for len(late) < *n {
  		ch.Receive(buf, &m) // one pulse per expiry
  		// ... record how late it came
  	}
  })
  ```

  The example received all 2,000 pulses of a 1 ms timer at FIFO 40 with its
  memory locked ([`neutrino.txt`](evidence/x86_64/neutrino.txt)).
- Hard deadlines stay in C processes, or in threads that C code creates, which
  the garbage collector does not stop. A goroutine locked to a FIFO thread
  suits periodic work. Like every goroutine, it pauses while the garbage
  collector stops the world.

## How it uses QNX

The runtime and package `syscall` call the C library, QNX's stable interface,
through assembly trampolines, as Go's OpenBSD, Solaris, AIX and Darwin ports
do. Kernel calls such as `MsgSend` go through libc too, so the port does not
depend on kernel call numbers.
[`docs/PORTING_NOTES.md`](docs/PORTING_NOTES.md) gives every design decision
and QNX 8.0 fact, with how it was checked.

```mermaid
flowchart LR
    R["Go: runtime, syscall, os, net"]
    N["Go: qnx/neutrino and resmgr"]
    L["libc.so.6 and libsocket.so.4"]
    S["QNX servers: procnto, io-sock, pipe, devc-pty, file systems"]
    C["C and C++ processes, shell tools"]
    R -->|"libc calls through assembly trampolines"| L
    N -->|"MsgSend, MsgReceive, MsgReply"| L
    L -->|"messages"| S
    S -->|"pulse after an ionotify arm"| R
    C -->|"open, read, write on /dev/gostats"| N
    C <-->|"native messages and pulses"| N
```

| QNX mechanism | What the port does | Code | Shown by |
|---|---|---|---|
| `ionotify` and pulses | The network poller arms only the descriptor a goroutine waits on, with one message to that descriptor's server. A single registered event (`_NTO_REGEVENT_ALLOW_ANY_SERVER`, `SIGEV_FLAG_UPDATEABLE`) serves every descriptor, and its pulse carries the descriptor in its value to a private channel. | 0004, 0015 | [`ionotify.txt`](evidence/x86_64/facts/ionotify.txt), and the tests of `net` and `os` |
| The death pulse of a server | The poller's channel has `_NTO_CHF_COID_DISCONNECT`. When the server behind a descriptor dies, `_PULSE_CODE_COIDDEATH` wakes the goroutines waiting on it, and their calls return EBADF. | 0004 | [`serverdeath.txt`](evidence/x86_64/facts/serverdeath.txt). In 30 s of repeated kills every waiting reader returned ([`neutrino.txt`](evidence/x86_64/neutrino.txt)). |
| The I/O messages of `sys/iomsg.h` | `resmgr` answers `_IO_CONNECT`, `_IO_READ`, `_IO_WRITE`, `_IO_STAT`, `_IO_NOTIFY`, `_IO_DEVCTL` and the directory messages itself. | `qnx/neutrino/resmgr` | For 25 shell commands the same output as a C resource manager ([`neutrino.txt`](evidence/x86_64/neutrino.txt)) |
| `MsgSend` under signals | A send runs with signals blocked on its thread, so Go's preemption signal can neither lose a reply nor deliver a message twice. | `qnx/neutrino` | In 30 s of round trips by 4 clients under a flood of preemption signals, none was lost, duplicated or corrupted ([`neutrino.txt`](evidence/x86_64/neutrino.txt)). |
| slog2 | A `log/slog` handler writes to the system logger. | `qnx/neutrino/slog2` | Passes `testing/slogtest`, and `slog2info` shows every record ([`neutrino.txt`](evidence/x86_64/neutrino.txt)). |
| Per-thread CPU-time timers with `SIGEV_SIGNAL_THREAD` | CPU profiles: each thread of the runtime has a CPU-time timer that signals that thread. | 0003 | `runtime/pprof` passes on both targets ([x86_64](evidence/x86_64/std/SUMMARY.txt), [aarch64le](evidence/aarch64le/std/SUMMARY.txt)) |
| Memory committed when it is mapped | Address space is reserved first and committed when used, as Go does on Windows. Freed memory is returned by mapping `PROT_NONE` over it. | 0003 | A 256 MB block dropped, then `debug.FreeOSMemory`: 258 MB more free memory ([`memreturn.txt`](evidence/x86_64/facts/memreturn.txt)) |
| `posix_spawn` | `os/exec` starts children with `posix_spawn`, with signals blocked on the calling thread. QNX commits memory when it is mapped, so `fork` of a process with a large untouched mapping can fail where `posix_spawn` works. | 0005, 0016 | With an untouched 1,075 MB mapping, on a target where 1,792 MB can be committed: `fork` ENOMEM, `posix_spawn` ok ([`fork.txt`](evidence/x86_64/facts/fork.txt), [`spawnsem.txt`](evidence/x86_64/facts/spawnsem.txt)) |
| No `SA_RESTART` | `syscall` and `golang.org/x/sys/unix` repeat the interrupted calls that are safe to repeat, such as `fstat`, `openat` and `lseek`, which are messages to servers. | 0005, `patches/x-sys/` | None of the 15 calls checked in `net`, `time`, `syscall` and `x/sys/unix` returned EINTR, in 60 s of child processes and 60 s of signals ([`eintrnet.txt`](evidence/x86_64/facts/eintrnet.txt)) |
| CPU flags in the system page | On aarch64le QNX passes no `AT_HWCAP` and `MRS` of the ID registers traps, so `internal/cpu` sets AES, PMULL, SHA1 and SHA2 from libc's `__cpu_flags`. | 0003 | [`cpuflags.txt`](evidence/aarch64le/facts/cpuflags.txt) |
| Configuration strings | `time.Local` and the Go resolver read `_CS_TIMEZONE`, `_CS_RESOLVE` and `_CS_DOMAIN` as libc does. | 0008, 0021 | [`resolvcs.txt`](evidence/x86_64/facts/resolvcs.txt), tests of `time` and `net` |

The C and Go reproducers of the QNX behaviour the port follows are in
[`qnx/tests/`](qnx/tests/), their output in `evidence/<arch>/facts/`.

## Upstream

The port is 28 patches against Go 1.27.4 ([`UPSTREAM`](UPSTREAM)), one
subsystem or one fix per patch, laid out like Go's ports that call the C library so that
it can be proposed to Go as `qnx/amd64` and `qnx/arm64`.

Patch 0012 fixes golang/go#81759 in Go 1.27.4, a runtime bug that is not
specific to QNX but is common there: a system call is a message, and its
server may be a goroutine of the same process. Upstream change 840845 proposes
the same remedy. With unmodified Go 1.27.4 on Linux, a test program stopped
the world for the rest of its 60-second run. With the patch, three runs of 60
seconds on Linux and on QNX had no stall
([`evidence/x86_64/stwsyscall.txt`](evidence/x86_64/stwsyscall.txt)).

## Repository

| Path | Contents |
|---|---|
| [`patches/`](patches/) | the port: 28 patches against the commit in [`UPSTREAM`](UPSTREAM). `x-sys/`: `golang.org/x/sys` for qnx. `libs/`: qnx support for go-isatty, `x/term`, creack/pty and `x/net`. `showcase/`: what nats-server and bbolt need. |
| [`scripts/`](scripts/) | fetch, patch, build, boot targets, run tests and checks |
| [`qnx/`](qnx/) | `neutrino/`: the Go module for QNX interfaces. `tutorial/`: the tutorial's service. `showcase/` and `libs/`: the clients and checks for the programs and libraries above. `hello/` and `tests/`: programs and reproducers. |
| [`evidence/`](evidence/) | logs from the QNX 8.0 targets, per architecture |
| [`docs/`](docs/) | [`BUILDING.md`](docs/BUILDING.md): requirements, QEMU targets, test gates. [`TUTORIAL.md`](docs/TUTORIAL.md): a service step by step. [`TEST_STATUS.md`](docs/TEST_STATUS.md): every run and its environment. [`PORTING_NOTES.md`](docs/PORTING_NOTES.md): design and QNX 8.0 facts. |
| [`.github/`](.github/) | the workflow that runs `scripts/host-check.sh` on a hosted runner |

This repository is not a fork of Go. The upstream tree is fetched from
https://go.googlesource.com/go at the commit in [`UPSTREAM`](UPSTREAM), and
the port is the patch series against it. No QNX SDP file is distributed here.
The constants, structure layouts and call stubs of `syscall` and
`golang.org/x/sys/unix` are generated from the SDP headers by
`scripts/gen-syscall.sh` and `scripts/xsys-gen.sh`, as Go does for its other
Unix ports.

Questions and problems go to the
[issue tracker](https://github.com/Hyeon-moGu/qnx8-go/issues).

## Prior art

[go-qnx](https://github.com/XIAZY/go-qnx) ports Go to QNX Neutrino 6.5 and
BlackBerry 10, both 32-bit. QNX 8.0 has a different libc, loader and network
stack, and this port was written against it with no code taken from earlier
ports. [go-on-qnx](https://github.com/krishnakumar-101/go-on-qnx) is a
separate port of Go to QNX 8.0, developed independently of this one.
[`NOTICE`](NOTICE) lists all prior art.

## License

BSD 3-Clause, as Go. The patches under `patches/libs/` and `patches/showcase/`
carry the licenses of their projects. See [`LICENSE`](LICENSE) and
[`NOTICE`](NOTICE).
