<div align="center">

# qnx8-go: Go for QNX OS 8.0

**Go that speaks QNX.**<br>
The Go toolchain, runtime and standard library on QNX,<br>
down to MsgSend, pulses and resource managers in pure Go.

[![build](https://github.com/Hyeon-moGu/qnx8-go/actions/workflows/build.yml/badge.svg)](https://github.com/Hyeon-moGu/qnx8-go/actions/workflows/build.yml)
[![Go 1.27.4](https://img.shields.io/badge/Go-1.27.4-0a7ea4)](UPSTREAM)
[![QNX OS 8.0](https://img.shields.io/badge/QNX%20OS-8.0-3b5bdb)](docs/TEST_STATUS.md)<br>
[![x86_64 | aarch64le](https://img.shields.io/badge/arch-x86__64%20%7C%20aarch64le-6f42c1)](docs/BUILDING.md)
[![std 254/254](https://img.shields.io/badge/std%20packages-254%2F254%20pass-2ea043)](#results)
[![BSD-3-Clause](https://img.shields.io/badge/license-BSD--3--Clause-555)](LICENSE)

[**Demo video**](https://youtu.be/nwkWxgbxTZE) · [How it uses QNX](#how-it-uses-qnx) · [Results](#results) · [Quick start](#quick-start) · [Tutorial](docs/TUTORIAL.md) · [Design notes](docs/PORTING_NOTES.md)

</div>

## How it uses QNX

<p align="center">
<img src="docs/images/how-it-uses-qnx.png" alt="A Go program is one QNX process. Go code calls QNX's C library, which sends messages to procnto, io-sock, pipe, devc-pty and the file systems. Those servers wake the Go runtime with pulses. C programs reach the Go program through messages, pulses and file calls." width="860">
</p>

The runtime and `syscall` call QNX's C library through assembly trampolines, as Go's OpenBSD, Solaris, AIX and Darwin ports do. Kernel calls such as `MsgSend` go through libc too. [`PORTING_NOTES.md`](docs/PORTING_NOTES.md) gives each design decision and QNX 8.0 fact with how it was checked.

<details>
<summary><b>Each QNX mechanism the port uses, with its evidence</b></summary>

| QNX mechanism | What the port does | Evidence |
|---|---|---|
| `ionotify` and pulses | The network poller arms only the descriptor a goroutine waits on. One registered event serves every descriptor, and its pulse carries the descriptor to a private channel. Patches 0004 and 0015. | [`ionotify.txt`](evidence/x86_64/facts/ionotify.txt), tests of `net` and `os` |
| Server death pulse | `_PULSE_CODE_COIDDEATH` wakes the goroutines blocked on a server that died, and their calls return EBADF. Patch 0004. | [`serverdeath.txt`](evidence/x86_64/facts/serverdeath.txt), [`neutrino.txt`](evidence/x86_64/neutrino.txt) |
| I/O messages of `sys/iomsg.h` | `resmgr` answers `_IO_CONNECT`, `_IO_READ`, `_IO_WRITE`, `_IO_STAT`, `_IO_NOTIFY`, `_IO_DEVCTL` and the directory messages in Go. | 25 shell commands give the same output as with a C resource manager ([`neutrino.txt`](evidence/x86_64/neutrino.txt)) |
| `MsgSend` under signals | A send runs with signals blocked on its thread. Go's preemption signal cannot lose a reply or deliver a message twice. | No round trip lost, duplicated or corrupted under a flood of preemption signals ([`neutrino.txt`](evidence/x86_64/neutrino.txt)) |
| slog2 | A `log/slog` handler writes to the system logger. | Passes `testing/slogtest` ([`neutrino.txt`](evidence/x86_64/neutrino.txt)) |
| Per-thread CPU-time timers | Each runtime thread has a CPU-time timer with `SIGEV_SIGNAL_THREAD` for CPU profiles. Patch 0003. | `runtime/pprof` passes ([x86_64](evidence/x86_64/std/SUMMARY.txt), [aarch64le](evidence/aarch64le/std/SUMMARY.txt)) |
| Memory committed when mapped | Address space is reserved first and committed on use, as Go does on Windows. Freed memory goes back by mapping `PROT_NONE` over it. Patch 0003. | [`memreturn.txt`](evidence/x86_64/facts/memreturn.txt) |
| `posix_spawn` | `os/exec` starts children with `posix_spawn`, which succeeds where `fork` of a process with a large untouched mapping fails. Patches 0005 and 0016. | [`fork.txt`](evidence/x86_64/facts/fork.txt), [`spawnsem.txt`](evidence/x86_64/facts/spawnsem.txt) |
| Calls without `SA_RESTART` | `syscall` and `golang.org/x/sys/unix` repeat interrupted calls that are safe to repeat, such as `fstat`, `openat` and `lseek`. Patch 0005 and [`patches/x-sys/`](patches/x-sys/). | 15 calls checked under signals and child processes, none returned EINTR ([`eintrnet.txt`](evidence/x86_64/facts/eintrnet.txt)) |
| CPU flags in the system page | On aarch64le `internal/cpu` reads AES, PMULL, SHA1 and SHA2 from libc's `__cpu_flags`. Patch 0003. | [`cpuflags.txt`](evidence/aarch64le/facts/cpuflags.txt) |
| Configuration strings | `time.Local` and the Go resolver read `_CS_TIMEZONE`, `_CS_RESOLVE` and `_CS_DOMAIN` as libc does. Patches 0008 and 0021. | [`resolvcs.txt`](evidence/x86_64/facts/resolvcs.txt), tests of `time` and `net` |

The reproducers are in [`qnx/tests/`](qnx/tests/) and their output in `evidence/<arch>/facts/`.

</details>

## A QNX server in Go

[`qnx/neutrino`](qnx/neutrino/) gives Go programs QNX's message passing, resource managers, thread priorities, kernel timers and slog2. A server registers a name and answers messages ([`doc.go`](qnx/neutrino/doc.go)):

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

A C client finds [`msgserver`](qnx/neutrino/examples/msgserver/main.go), a longer form of this loop, with `name_open` and calls it with `MsgSend` and `MsgSendPulse` ([`client.c`](qnx/tests/neutrino/client.c), [log](evidence/x86_64/neutrino.txt)):

```
$ ./neutrino-client go-msg-demo
client: name_open(go-msg-demo): ok (coid 0x40000001)
client: upper: ok (12 bytes, status 12, reply matches byte for byte)
client: MsgSendPulse x3 (codes 1-3): ok
client: subscribe: ok (3 events delivered by the server after its reply to the subscription, values 1001-1003)
```

## Results

| Result | Logs |
|---|---|
| **254/254** standard-library packages pass `go test -short`. 7,862 tests and examples on x86_64 and 7,851 on aarch64le, none failing. | [x86_64](evidence/x86_64/std/SUMMARY.txt) · [aarch64le](evidence/aarch64le/std/SUMMARY.txt) |
| **254/254** pass at full length, without `-short`. `archive/zip`, which reads archives with 4 GB central directories, ran on an 18 GB target. | x86_64 [253](evidence/x86_64/std-long/SUMMARY.txt) + [`archive/zip`](evidence/x86_64/std-long/archive_zip-18G.txt) · aarch64le [253](evidence/aarch64le/std-long/SUMMARY.txt) + [`archive/zip`](evidence/aarch64le/std-long/archive_zip-18G.txt) |
| **113/113** packages under `cmd` pass: compiler, linker and `go` command. | [x86_64](evidence/x86_64/cmd/SUMMARY.txt) |
| **15/15** cgo packages pass with the SDP's GCC: Go's cgo suites, `runtime`, `os`, `net`, `syscall` and 8 more. | [x86_64](evidence/x86_64/cgo/SUMMARY.txt) · [aarch64le](evidence/aarch64le/cgo/SUMMARY.txt) |
| Go code as a C archive and a C shared library in C and C++ programs. Go's `testcarchive` and `testcshared` pass. | [x86_64](evidence/x86_64/cbuildmode.txt) · [aarch64le](evidence/aarch64le/cbuildmode.txt) · suites [x86_64](evidence/x86_64/cbuildmode-suites.txt), [aarch64le](evidence/aarch64le/cbuildmode-suites.txt) |
| `go build`, `go test` and `go vet` run on QNX. | [x86_64](evidence/x86_64/gotool.txt) · [aarch64le](evidence/aarch64le/gotool.txt) |
| Messages, pulses, `devctl` and a resource manager in pure Go, with C clients. | [x86_64](evidence/x86_64/neutrino.txt) · [aarch64le](evidence/aarch64le/neutrino.txt) |
| A nats-server cluster, mochi-mqtt, grpc-go and bbolt. | [x86_64](evidence/x86_64/showcase.txt) · [aarch64le](evidence/aarch64le/showcase.txt) |
| go-isatty, `x/term`, creack/pty and six packages of `x/net` pass their own tests. | [x86_64](evidence/x86_64/libs.txt) · [aarch64le](evidence/aarch64le/libs.txt) |

The targets run QNX OS 8.0.0 in QEMU 8.2 with 4 CPUs and 2 GB of memory, 6 GB for the full-length and `cmd` runs. Each package runs as its own test binary on the target, with the `go` command there too. Crashes and timeouts count as failures. [`TEST_STATUS.md`](docs/TEST_STATUS.md) lists every run, and [`scripts/test-table.sh`](scripts/test-table.sh) prints the totals of a `SUMMARY.txt`.

## Quick start

On an x86_64 Linux host with git, curl and python3:

```sh
git clone https://github.com/Hyeon-moGu/qnx8-go && cd qnx8-go
scripts/fetch-upstream.sh     # Go 1.27.4 at the pinned commit, and a bootstrap Go
scripts/apply-patches.sh      # apply the 28 patches
scripts/build-go.sh           # build the toolchain
export PATH=~/qnx8go-work/go/bin:$PATH
cd qnx/hello/fmt && GOOS=qnx GOARCH=amd64 go build -trimpath -o hello-fmt main.go
sha256sum hello-fmt    # 79b7438dfbb4691acf83919a27bc82cc00f8d1ee068e4335a6c092ea12fcdb78
```

`hello-fmt` is a QNX x86_64 executable, and `GOARCH=arm64` gives one for aarch64le. On QNX 8.0 it prints `hello from Go on QNX (fmt): GOOS=qnx GOARCH=amd64 go1.27.4`. Linux and native Windows build the same bytes as the binary that ran on the target ([`crosshost.txt`](evidence/x86_64/crosshost.txt)). The workflow [`build.yml`](.github/workflows/build.yml) checks this hash on every push and cross-compiles `std`, `cmd` and this repository's Go code for both architectures.

With QNX SDP 8.0 and QEMU set up as in [`BUILDING.md`](docs/BUILDING.md), three commands build an x86_64 target, boot it and run the standard library's tests:

```sh
scripts/mk-target.sh
scripts/target-up.sh
scripts/gate-std.sh           # writes evidence/x86_64/std/SUMMARY.txt
```

## What you can build

### QNX interfaces from Go

[`qnx/neutrino`](qnx/neutrino/) is a Go module with six packages:

- `neutrino`: channels, messages, pulses, `name_attach`, `name_open` and `devctl`
- `resmgr`: resource managers
- `sched`: thread policy, priority and runmask
- `timer`: kernel timers that deliver pulses
- `slog2`: a `log/slog` handler for the system logger
- `memlock`: memory locking

They call the C library through assembly trampolines, as the runtime does, so a server builds with `CGO_ENABLED=0`. A goroutine blocked in `MsgReceive` holds one OS thread while the other goroutines keep running. A program that imports `golang.org/x/sys` adds a `replace` for its qnx version ([`BUILDING.md`](docs/BUILDING.md#golangorgxsys-and-qnxneutrino)).

### A resource manager in Go

`resmgr` serves a path with a `Handler` (`Open`, `Stat`) and each open file with a `File` (`Read`, `Write`, `Close`). It answers the QNX I/O messages in Go. The example [`gostats`](qnx/neutrino/examples/gostats/main.go) publishes its own runtime state as `/dev/gostats`:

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

`echo gc > /dev/gostats` runs the collector, and the next `cat` shows `gc cycles: 1`. The same package serves directories that work with `ls -l`, `find`, `mv` and `rm`, and files that C programs wait on with `poll()` and `select()`. Access checks follow `iofunc_check_access`. When a Go server dies, QNX removes its paths and names, and a restarted copy serves again ([`tutorial.txt`](evidence/x86_64/tutorial.txt)).

### One service, three interfaces

The [tutorial](docs/TUTORIAL.md) builds a sensor hub in six steps. One Go process answers QNX messages, serves files under `/dev/hub` and speaks HTTP, each in its own goroutine over one store:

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

A C program calls it with `MsgSend` and waits for its pulses. The shell reads and writes its files ([`tutorial.txt`](evidence/x86_64/tutorial.txt)).

### Go code in C and C++ programs

With the SDP's GCC, a Go package builds as a C archive or a C shared library:

```sh
cd qnx/tests/cgo/carchive     # no go.mod here, so GO111MODULE=off
GO111MODULE=off GOOS=qnx GOARCH=amd64 CGO_ENABLED=1 CC=ntox86_64-gcc AR=ntox86_64-ar \
    go build -buildmode=c-archive -o libgolib.a ./golib
ntox86_64-g++ -Wl,-z,noexecstack -I. -o carchive-cxx cxx.cc libgolib.a -lsocket
```

`-buildmode=c-shared -o libgolib.so` builds the shared form, linked with `-L. -lgolib`. The Go runtime starts before `main`. C and C++ threads call the exported functions at the same time, Go calls back into C, and the program's own signal handlers keep working ([x86_64](evidence/x86_64/cbuildmode.txt), [aarch64le](evidence/aarch64le/cbuildmode.txt)).

### Programs from the Go ecosystem

Each program is built at its tag in [`VERSIONS`](qnx/showcase/VERSIONS) and driven on the target by a client in [`qnx/showcase/`](qnx/showcase/) that counts what it sent and compares contents ([x86_64](evidence/x86_64/showcase.txt), [aarch64le](evidence/aarch64le/showcase.txt)).

| Program | Changes | What ran on QNX |
|---|---|---|
| nats-server v2.15.3 | 3 patches, +184 lines for process, memory and disk statistics | Publish and subscribe of 100,000 16-byte and 10,000 64 KiB messages, a fan-out to 200 connections. JetStream: 50,000 messages stored with acks and read back intact after a restart. |
| nats-server, a cluster of three | the same binary | A replicated stream of 50,000 messages. The leader killed with SIGKILL during 20,000 more: every acked message present once, and the killed server caught up. |
| mochi-mqtt v2.7.9 | none | QoS 0, 1 and 2 with 10,000 messages each, retained messages, a last-will message, 500 clients |
| grpc-go v1.85.0 | none | Unary and streaming calls, plain and with TLS, 10,000 unary calls |
| bbolt v1.5.0 | 3 patches, +100 lines for the memory mapping | 10,000 keys in 100 transactions, reopened, half updated in place, verified |

## Priorities and real time

A Go service is an ordinary QNX process under the same scheduler as the C ones.

- The runtime starts its threads at the priority the process started with ([`threadprio.txt`](evidence/x86_64/facts/threadprio.txt)).
- Channels made with `neutrino.ServerFlags`, and those of `resmgr`, have `_NTO_CHF_FIXED_PRIORITY`. Goroutines share threads, so a fixed priority keeps one client's priority from carrying over to other goroutines. [`prioserver`](qnx/neutrino/examples/prioserver/main.go) at FIFO 30 served 100 messages from clients at priority 10 and stayed at 30.
- A resource manager with `Options.InheritPriority` handles each request at its client's priority on a thread of its own, as a C resource manager does. Clients at 6, 15 and 30 were served at 6, 15 and 30. On the channel of `neutrino.Attach`, as with `name_attach` in C, the receiving thread takes the client's priority.
- `sched.Run` runs one function at a given policy and priority on a locked thread. A kernel timer sends its expiries as pulses to that goroutine's channel. [`periodic`](qnx/neutrino/examples/periodic/main.go) received all 2,000 pulses of a 1 ms timer at FIFO 40 with its memory locked.
- Hard deadlines belong in C processes, or in threads that C code creates, which the garbage collector does not stop. A goroutine locked to a FIFO thread suits periodic work and pauses when the collector stops the world.

The results above are in [`neutrino.txt`](evidence/x86_64/neutrino.txt).

## Upstream

The port is 28 patches against Go 1.27.4 ([`UPSTREAM`](UPSTREAM)), one subsystem or fix per patch. They follow the layout of Go's ports that call the C library, so the port can be proposed to Go as `qnx/amd64` and `qnx/arm64`.

Patch 0012 fixes golang/go#81759, a runtime stall that QNX makes common: a system call is a message, and its server can be a goroutine of the same process. Upstream change 840845 proposes the same remedy. Unmodified Go 1.27.4 on Linux stopped the world for the rest of a 60-second test. With the patch, three 60-second runs on Linux and on QNX had no stall ([`stwsyscall.txt`](evidence/x86_64/stwsyscall.txt)).

## Repository

| Path | Contents |
|---|---|
| [`patches/`](patches/) | The port: 28 patches against the commit in [`UPSTREAM`](UPSTREAM). `x-sys/`: `golang.org/x/sys` for qnx. `libs/` and `showcase/`: what the libraries and programs above need. |
| [`scripts/`](scripts/) | Fetch, patch, build, boot targets, run tests and checks |
| [`qnx/`](qnx/) | `neutrino/`: the Go module for QNX interfaces. `tutorial/`: the tutorial's service. `showcase/`, `libs/`, `hello/` and `tests/`: checks and reproducers. |
| [`evidence/`](evidence/) | Logs from the QNX 8.0 targets, per architecture |
| [`docs/`](docs/) | [`BUILDING.md`](docs/BUILDING.md), [`TUTORIAL.md`](docs/TUTORIAL.md), [`TEST_STATUS.md`](docs/TEST_STATUS.md), [`PORTING_NOTES.md`](docs/PORTING_NOTES.md) |

The Go tree is fetched from https://go.googlesource.com/go at the commit in [`UPSTREAM`](UPSTREAM), and the patches apply to it. The repository holds no QNX SDP files. `scripts/gen-syscall.sh` and `scripts/xsys-gen.sh` generate the constants, structure layouts and call stubs of `syscall` and `golang.org/x/sys/unix` from the SDP headers, as Go does for its other Unix ports.

Questions and problems go to the [issue tracker](https://github.com/Hyeon-moGu/qnx8-go/issues).

## Prior art

[go-qnx](https://github.com/XIAZY/go-qnx) ports Go to QNX Neutrino 6.5 and BlackBerry 10, both 32-bit. This port targets the libc, loader and network stack of QNX 8.0 and takes no code from earlier ports. [go-on-qnx](https://github.com/krishnakumar-101/go-on-qnx) is a separate port of Go to QNX 8.0, developed independently. [`NOTICE`](NOTICE) lists all prior art.

## License

BSD 3-Clause, as Go. The patches under `patches/libs/` and `patches/showcase/` carry the licenses of their projects. See [`LICENSE`](LICENSE) and [`NOTICE`](NOTICE).
