# Test status

This page gives the results of Go's own tests on QNX OS 8.0. The tests
are cross-compiled with the patched toolchain and run on the targets by
`scripts/qnx-test.sh` with `-test.v`. The runs are from 2026-12-12 and
2026-12-13 and use all 28 patches (checkout c7bd119a21, the tree that
`scripts/apply-patches.sh` makes). The Go toolchain itself is on the
target (`scripts/gotool-pack.sh`), so the tests that build and run
programs with the `go` command run too. Every log names its date and
target in its header, and every gate summary names its checkout.

| | x86_64 | aarch64le |
|---|---|---|
| Target | QEMU 8.2 with KVM, 4 CPUs, 2 GB (6 GB without `-short` and for `cmd`) | QEMU 8.2, emulated Cortex-A57, 4 CPUs, 2 GB (6 GB without `-short`) |
| Standard library, `-short`: packages passing | **254 of 254** | **254 of 254** |
| Standard library, `-short`: top-level tests, pass / skip / fail | 7,862 / 311 / 0 | 7,851 / 309 / 0 |
| Standard library, `-short`, as user 1000 and as position-independent executables (x86_64) | 254 of 254 each | |
| Standard library without `-short`: packages passing | **254 of 254** | **254 of 254** |
| Standard library without `-short`: top-level tests, pass / skip / fail | 8,036 / 137 / 0 | 8,024 / 136 / 0 |
| Core packages (runtime, sync, time, os, syscall, os/exec) | 6 of 6 | 6 of 6 |
| Packages under `cmd`, the toolchain's own tests (x86_64) | 113 of 113 | |
| Packages tested with cgo | 15 of 15 | 15 of 15 |
| Go code as a C archive and as a C shared library, in C and C++ programs | pass | pass |
| Terminal and job control tests | pass | pass |
| `go build`, `go run`, `go test`, `go vet`, `gofmt` on the target | pass | pass |
| Programs from the Go ecosystem | pass | pass |
| go-isatty, `x/term`, creack/pty and `x/net` with qnx support: their own tests | pass | pass |
| Tutorial, `qnx/neutrino`, `golang.org/x/sys` | pass | pass |
| Programs built on Windows without the SDP | identical to Linux builds, run on the target | identical to Linux builds |

On aarch64le, the standard-library, core and cgo suites ran with QEMU's
single-threaded emulation (`QNX8GO_TARGET_TCG=single`, see "Standard
library on aarch64le"). The other aarch64le checks ran with QEMU's
default multi-threaded emulation.

How to read these numbers:

- A package passes only if its test binary exited 0 and printed its final
  `PASS` line. Crashes, timeouts and lost connections count as failures.
- Top-level tests and examples are counted. Subtests are not. Every
  skipped test is listed in `SKIPS.txt` with the reason it printed.
  Most are `-short` mode, other platforms, cgo, tools that are not on
  the target (gdb), and tests that skip when run as root.
- Each run has a directory under `evidence/<arch>/`: `std/`, `std-long/`
  (without `-short`), `core/` and `cgo/`. x86_64 also has `std-user/`,
  `std-pie/` and `cmd/`. `SUMMARY.txt` has one line per package and
  `scripts/test-table.sh SUMMARY.txt` prints the totals. The gate
  scripts `gate-core.sh`, `gate-std.sh`, `gate-cmd.sh` and `gate-cgo.sh`
  each repeat one whole run and replace its results.
- Times written `us` are microseconds.

## Standard library on x86_64

Run: `scripts/gate-std.sh`. Each of the 259 `std` packages with test
files (`cmd/...` excluded) runs as its own test binary on the target
with `-test.short -test.v -test.paniconexit0`. The binaries run inside
the GOROOT that `scripts/gotool-pack.sh` shipped, with its `go` command
in `PATH`. They are pure Go (`CGO_ENABLED=0`). Summary:
`evidence/x86_64/std/SUMMARY.txt`.

**254 of 254 packages pass. 7,862 tests pass, 311 skip, 0 fail.**
Five more packages have test files that contain no tests for this
configuration (crypto/internal/fips140/aes/gcm, drbg, nistec, nistec/fiat,
embed).

### Without `-short`

Run: the long form in [BUILDING.md](BUILDING.md#the-long-form). Summary:
`evidence/x86_64/std-long/SUMMARY.txt`.

**254 of 254 packages pass. 8,036 tests pass, 137 skip, 0 fail.**

| Target memory | Packages |
|---|---|
| 6 GB (`QNX8GO_TARGET_RAM=6G scripts/target-up.sh`) | 253 |
| 18 GB | archive/zip: 56 of 56 tests (`evidence/x86_64/std-long/archive_zip-18G.txt`). Its TestZip64LargeDirectory reads two archives with 4 GB central directories. `archive_zip.txt` is the 6 GB run. |

What this form uses beyond the short one:

- **Memory.** QNX charges memory when it is mapped, not when it is
  first used ([PORTING_NOTES.md](PORTING_NOTES.md#qnx-80-facts),
  "Memory"). The long form therefore runs on a 6 GB target.
- **Test vectors.** Fourteen `crypto/...` packages and runtime's
  TestMkmalloc download modules with the `go` command (Wycheproof,
  BoringSSL for BoGo and ACVP, x509-limbo). With a CA bundle on the target
  (`SSL_CERT_FILE`) and a module proxy, the `go` command on QNX downloads
  them and the tests pass. The passing tests include crypto/tls's
  TestBogoSuite, TestRealResumption and TestVerifyHostname, which contact
  public hosts.

The tests that build and run pure Go helper programs on the target
pass. In
runtime these are the crash, deadlock, panic, signal exit status and
traceback tests, TestAsyncPreempt, TestPreemptionGC,
TestNetpollDeadlock, TestLockOSThreadExit, TestStackOverflow,
TestBreakpoint and TestStartChildrenFirst. go/types,
go/internal/gcimporter, go/importer and internal/trace have such tests
too.

### As another user, and as position-independent executables

Both repeat the `-short` run on x86_64.

| Run | Packages passing, top-level tests pass / skip / fail |
|---|---|
| `QNX8GO_STD_USER=1000:1000 scripts/gate-std.sh`: every test binary runs as user and group 1000 through `on -u` | **254 of 254**, 7,863 / 310 / 0 (`evidence/x86_64/std-user/SUMMARY.txt`) |
| `QNX8GO_STD_BUILDMODE=pie scripts/gate-std.sh`: every test binary is built with `-buildmode=pie` | **254 of 254**, 7,862 / 311 / 0 (`evidence/x86_64/std-pie/SUMMARY.txt`) |

### Tests extended to qnx

Go's tests name the systems they run on, in `runtime.GOOS` lists and in
build constraints written before qnx existed. Patch 0011 adds qnx to
each such list and constraint where the test applies to qnx.

With the patch, 16 more test files and two narrowed checks run on qnx,
and their packages pass.

| Package | Now runs |
|---|---|
| internal/routebsd | all its tests (3) |
| net | `addrselect`, `nss`, `write_unix`, `main_cloexec`, `interface_unix`, `interface_bsd` and the four `tcpconn_keepalive` test files, TestCopyFromTTY |
| os | the FIFO tests (4), TestNonpollableDeadline, TestRemoveAllLongPath |
| runtime | `runtime_unix_test.go`, TestCrashDumpsAllThreads, TestSignalDuringExec |
| runtime/debug | TestPanicOnFault |
| internal/cpu | TestDisableAllCapabilities, TestDisableSSE3 |
| internal/trace | TestTraceWaitOnPipe |
| internal/poll, internal/coverage/pods | the `/dev/null` cases |

Not applicable to qnx, with the reason:

| Package | Test or file | Reason |
|---|---|---|
| internal/fuzz | `minimize_test.go` | the fuzzing worker is not part of the port (`FuzzSupported` is false) |
| os | `readfrom_unix_test.go` | `copy_file_range`, `sendfile` and `splice` are not in QNX's libc |
| syscall | `getdirentries_test.go`, `syscall_bsd_test.go`, `syscall_ptrace_test.go` | no `getdirentries`, `getfsstat` or `ptrace` on QNX |
| os | TestReadDirFD | needs `/dev/fd`, which QNX does not have |
| crypto/x509 | TestSystemVerify, TestHybridPool, TestPlatformVerifier | QNX has no platform verifier API |
| debug/elf | TestLargeNumberOfSegments | qnx is in its list of ELF systems (adaptations table), and the test needs gcc and GNU ld on the machine that runs it |
| os/signal | TestDetectNohup | second half skipped: the target has no `nohup` program |

In three packages every test skips in the short form.
crypto/internal/cryptotest downloads test vectors and passes in the
long form. internal/runtime/wasitest is for another platform, and the
one test of internal/trace/testtrace needs a flag.

## Standard library on aarch64le

Run: `QNX_ARCH=aarch64le QNX8GO_TEST_TIMEOUT=90m scripts/gate-std.sh`.
The harness and package list are those of x86_64. The target is QNX 8.0
aarch64le in QEMU 8.2, machine `virt-4.2`, an emulated Cortex-A57. It is
started with
`QNX_ARCH=aarch64le QNX8GO_TARGET_TCG=single scripts/target-up.sh`
(`-accel tcg,thread=single`). Summary:
`evidence/aarch64le/std/SUMMARY.txt`.

**254 of 254 packages pass. 7,851 tests pass, 309 skip, 0 fail.**

Single-threaded emulation keeps the order of an atomic store and a later
load, as arm64 requires. QEMU's multi-threaded emulation on an x86_64 host
does not (`qnx/tests/facts/seqcst.c`, `evidence/aarch64le/facts/seqcst.txt`
and `seqcst-tcg-single.txt`).

### Without `-short`

Run: the long form as on x86_64, with `QNX8GO_TEST_TIMEOUT=240m`. Summary:
`evidence/aarch64le/std-long/SUMMARY.txt`.

**254 of 254 packages pass. 8,024 tests pass, 136 skip, 0 fail.**

| Packages | Target | Result |
|---|---|---|
| 253 packages, crypto/tls with TestBogoSuite among them | 6 GB, single-threaded emulation, 4 CPUs | pass |
| archive/zip | 18 GB, single-threaded emulation | 56 of 56 tests (`archive_zip-18G.txt`) |

## Core packages

Run: `scripts/gate-core.sh`. It runs the six packages, two more full
runs of `os`, and 30 s of `qnx/tests/dirstress`, which compares
directory listings while child processes run. Summaries:
`evidence/x86_64/core/SUMMARY.txt`, `evidence/aarch64le/core/SUMMARY.txt`.

x86_64: **6 of 6**, both extra `os` runs pass, 44,671 listings with 0
mismatches.

| Package | Result | Top-level tests: pass / skip / fail |
|---|---|---|
| runtime | pass | 465 / 46 / 0 |
| sync | pass | 53 / 0 / 0 |
| time | pass | 188 / 3 / 0 |
| os | pass | 264 / 22 / 0 |
| syscall | pass | 29 / 3 / 0 |
| os/exec | pass | 40 / 2 / 0 |

aarch64le: **6 of 6**, both extra `os` runs pass, 752 listings with 0
mismatches.

| Package | Result | Top-level tests: pass / skip / fail |
|---|---|---|
| runtime | pass | 463 / 46 / 0 |
| sync | pass | 53 / 0 / 0 |
| time | pass | 188 / 3 / 0 |
| os | pass | 264 / 22 / 0 |
| syscall | pass | 29 / 3 / 0 |
| os/exec | pass | 40 / 2 / 0 |

## Packages under cmd

Run: `scripts/gate-cmd.sh` on x86_64, on a 6 GB target. Every package
under `cmd` that has test files runs as its own test binary with
`-test.short`, inside the shipped GOROOT with its `go` command.
cmd/go/internal/verylongtest is left out, because with `-test.short` it
runs no test. Summary: `evidence/x86_64/cmd/SUMMARY.txt`.

**113 of 113 packages pass. 1,055 tests pass, 254 skip, 0 fail.** Three
more packages have test files that contain no tests for this
configuration (cmd/cgo/internal/testsanitizers,
cmd/compile/internal/reflectdata, cmd/go/internal/cfg).

In 17 of the 113 packages every test skips. Eight are cgo suites, and
this gate builds its tests without cgo. Four test the build modes
c-archive, c-shared, plugin and shared, which run on the Go builders
only. The c-archive and c-shared suites run from the host instead (see
"Go code as a C library"). Five skip for their own reasons: `-short`, a flag that is not set, or
a test limited to linux and darwin. Among the other 96 are `cmd/go`,
`cmd/compile`, `cmd/link`, `cmd/dist`, `cmd/cover` and
`cmd/internal/testdir`, which compiles and runs programs of
`GOROOT/test` on the target.

## Packages built with cgo

Run: `scripts/gate-cgo.sh`. The test binaries are built on the host with
`CGO_ENABLED=1 CC=ntox86_64-gcc` (`ntoaarch64-gcc` for arm64) and linked
by the SDP's GCC. The harness checks that each one contains the cgo
runtime. Summary: `evidence/<arch>/cgo/SUMMARY.txt`.

**15 of 15 packages pass on both targets.** x86_64: 1,411 tests pass, 266
skip, 0 fail. aarch64le: 1,410 pass, 265 skip, 0 fail.

| Package | x86_64: pass / skip / fail | aarch64le: pass / skip / fail |
|---|---|---|
| cmd/cgo/internal/test | 94 / 10 / 0 | 94 / 10 / 0 |
| cmd/cgo/internal/testtls | 1 / 0 / 0 | 1 / 0 / 0 |
| cmd/cgo/internal/testnocgo | 1 / 0 / 0 | 1 / 0 / 0 |
| runtime/cgo | 2 / 0 / 0 | 2 / 0 / 0 |
| runtime | 390 / 172 / 0 | 389 / 171 / 0 |
| runtime/pprof | 46 / 1 / 0 | 46 / 1 / 0 |
| runtime/trace | 13 / 0 / 0 | 13 / 0 / 0 |
| os | 260 / 26 / 0 | 260 / 26 / 0 |
| os/exec | 39 / 3 / 0 | 39 / 3 / 0 |
| os/signal | 20 / 1 / 0 | 20 / 1 / 0 |
| os/user | 6 / 0 / 0 | 6 / 0 / 0 |
| syscall | 29 / 3 / 0 | 29 / 3 / 0 |
| sync | 53 / 0 / 0 | 53 / 0 / 0 |
| time | 188 / 3 / 0 | 188 / 3 / 0 |
| net | 269 / 47 / 0 | 269 / 47 / 0 |

The gate has more parts, each with its results in
`evidence/<arch>/cgo/`:

| Part | Result |
|---|---|
| `net` with `-tags netcgo` (the resolver of the C library) | pass, 268 / 48 / 0 on both targets (`netcgo/SUMMARY.txt`) |
| The entries of `runtime/testdata/testprogcgo` that the runtime's tests use, from the table `qnx/tests/cgo/testprogcgo.tsv` | x86_64: 51 run, 51 pass. aarch64le: 50 run, 50 pass. The others belong to tests for other systems, to the long form, to the race detector or to `getcontext` (`testprogcgo.txt`). |
| The port's own cgo programs in `qnx/tests/cgo`, three runs each: C called from Go and Go from C, `errno`, C constructors, C thread-local variables, calls that block, threads that C creates, CPU profiles across the boundary, the cgo resolver, C++ | 55 checks pass on both targets (`programs.txt`) |
| Link checks, in `programs.txt`: the executables are not position independent, bind all symbols at load time and have a stack that is not executable. A program without socket calls needs `libc.so.6` only. `go build std cmd` builds with cgo. | pass |
| Calls of the C library made from C code while the Go runtime sends its signals (preemption, profiling, child processes, `os/signal`), eleven runs of 30 s on x86_64 | no unexpected error in any call (`eintr.txt`) |

## Go code as a C library

Run: `scripts/cbuildmode-check.sh`. Transcripts in
`evidence/<arch>/cbuildmode.txt`, both ending in `# result: PASS` with 56
checks. The Go package `qnx/tests/cgo/carchive/golib` exports 23
functions. It is built with `-buildmode=c-archive` and with
`-buildmode=c-shared` and linked into C and C++ programs by the SDP's
GCC. Each program runs three times on the target.

| Program, with the archive and with the shared library | Result |
|---|---|
| A C program calls Go. Go sees the program's arguments and environment. | pass |
| C threads call Go at the same time, and Go calls back into C | pass |
| The C program installs signal handlers before and after the Go runtime starts | pass |
| A Go panic in a call from C | the panic and the goroutine's stack are printed, exit status 134 |
| A C++ program calls Go | pass |
| ELF checks: the runtime starts from the init array, no text relocations, the stack is not executable, the library exports the 23 functions of its header | pass |

The programs link the shared library at build time (`-lgolib`).

Run: `scripts/cbuildmode-suites.sh`. Transcripts in
`evidence/<arch>/cbuildmode-suites.txt`, both ending in `# result: PASS`.
Go's own suites for the two build modes run on the host with `GOOS=qnx`
and start the programs they build on the target.

| Suite | Tests: pass / skip / fail, both targets |
|---|---|
| `cmd/cgo/internal/testcarchive` | 16 / 0 / 0 |
| `cmd/cgo/internal/testcshared` | 7 / 6 / 0 |

## Terminals and job control

Run: `scripts/tty-check.sh`. Transcripts in `evidence/<arch>/tty.txt`. The
tests of `syscall` and `os` that need a controlling terminal are started
through `ssh -tt`: TestForeground, TestForegroundSignal, TestSetpgid,
TestPgid, TestZeroSysProcAttr, TestInvalidExec, TestQNXNoctty,
TestQNXChroot and os's TestTTYClose. All pass on both targets. With cgo,
os/signal's TestTerminalSignal runs in the cgo gate and passes on both.

The terminal behaviour of QNX that the tests rely on is shown by a C
program with 26 checks (`qnx/tests/facts/ttyjob.c`,
`evidence/<arch>/facts/ttyjob.txt`).

## Go toolchain on the target

Run: `scripts/gotool-pack.sh --cmd-src --ship`, then
`scripts/gotool-check.sh`. Transcripts in `evidence/<arch>/gotool.txt`,
both ending in `# result: PASS`. The `go` command, compiler, assembler,
linker, `vet` and `gofmt` are cross-compiled for qnx and copied to the
target with the source tree (280 MB, 12,186 files on x86_64).

| Step on the target | Result |
|---|---|
| `go version`, `go env` (GOROOT found from the executable's own path) | `go1.27.4 qnx/amd64`, `go1.27.4 qnx/arm64` |
| `go build` of a program, then running it | runs |
| `go run` | runs |
| `go vet` of a program with a wrong `Printf` verb | reports it, exit 1 |
| `gofmt -l` | lists the badly formatted file only |
| `go test` of a passing and of a failing package | `ok`, and `FAIL` with exit 1 |
| `go test -short strings sort` | both `ok` |
| `go build std` | builds |
| second build of the same program | no compiler run (build cache) |

With a CA bundle and a route to a module proxy,
`go install golang.org/x/tools/cmd/stringer@v0.53.0` downloads, builds
and installs the tool on the target (see "Programs from the Go
ecosystem"). The same transcript runs `go install` on the unpatched
nats-server, which stops at the file that the three patches add.

## Building without the QNX SDP

Run: `scripts/crosshost-check.sh`. Transcript in
`evidence/x86_64/crosshost.txt`, ending in `# result: PASS`. A Go toolchain
for windows/amd64 is cross-compiled from the patched tree and run on
native Windows. `PATH` holds only that toolchain, `QNX_HOST` and `QNX_TARGET`
are unset, and `CC` names a program that does not exist.

| Check | Result |
|---|---|
| `go build std`, `go vet std` for qnx/amd64 and qnx/arm64 on Windows | exit 0 |
| Three programs built on Windows for both architectures: one with `println`, one with `fmt`, and an HTTP server with its client | six executables |
| SHA-256 of each against the same program built on Linux (`-trimpath`) | identical, 6 of 6 |
| The three qnx/amd64 executables on the x86_64 target | run, exit 0 |
| Programs the build executed | `asm`, `compile`, `link` from the Go tree only |

## Programs from the Go ecosystem

Run: `scripts/showcase-fetch.sh`, then `scripts/showcase-check.sh`.
Transcripts in `evidence/<arch>/showcase.txt`, both ending in
`# result: PASS` (2 GB targets). The programs are fetched at the release
tags in `qnx/showcase/VERSIONS` and built for qnx against the patched
`golang.org/x/sys`. They run on the target. Clients in `qnx/showcase/`
drive them, on the target and from the host through an ssh forward.
Every check counts messages and compares contents. A lost, duplicated or
corrupted message fails it.

| Program | Changes | What ran on QNX |
|---|---|---|
| nats-server v2.15.3 | 3 patches, +184 lines: process usage, system memory and disk space for qnx | publish/subscribe of 100,000 small messages and 10,000 messages of 64 KiB, 10,000 request/reply round trips, 200 connections. JetStream: 50,000 messages stored with acks, read back, the server stopped and started, all contents intact. A key-value bucket. `/varz` against `pidin`. Reload, log reopen, lame-duck and quit signals. |
| nats-server, three-node cluster | the same binary | replicated stream: 50,000 messages acked and read back through each server. The leader killed with SIGKILL during 20,000 more: all acked messages present once. The killed server caught up. Leader step-down. A replicated key-value bucket watched across a fail-over. |
| mochi-mqtt v2.7.9 | none | QoS 0, 1 and 2 with 10,000 messages each, retained messages, a will after a client was killed, 500 clients |
| grpc-go v1.85.0 | none | unary, server-, client- and bidirectional-streaming calls, plain and with TLS. 10,000 unary calls. |
| bbolt v1.5.0 | 3 patches, +100 lines | 10,000 keys in 100 transactions, reopened, half updated in place, verified. The third patch is what QNX's file mappings need ([PORTING_NOTES.md](PORTING_NOTES.md#qnx-80-facts), "File mappings"), and the transcript shows the check with and without it. |
| the `go` command on QNX | none | `go install golang.org/x/tools/cmd/stringer@v0.53.0` on the target, fetched from the module proxy. The installed `stringer` then generates code there. |

## Tutorial

Run: `scripts/tutorial-check.sh`. Transcripts in
`evidence/<arch>/tutorial.txt`, both ending in `# result: PASS`. The six
steps of [TUTORIAL.md](TUTORIAL.md) build a sensor hub: HTTP, a resource
manager in Go, C clients over message passing, profiling and a build on
the target. They run on both targets. A value set through one interface
is read back through each of the others.

## golang.org/x/sys

Run: `scripts/xsys-test.sh` (the package's own tests, cross-compiled and
run on the target). Summary: `evidence/<arch>/x-sys/SUMMARY.txt`.

| Package | x86_64: pass / skip / fail | aarch64le: pass / skip / fail |
|---|---|---|
| golang.org/x/sys/unix | 48 / 0 / 0 | 48 / 0 / 0 |
| golang.org/x/sys/cpu | 15 / 0 / 0 | 15 / 0 / 0 |

Thirteen of the 48 are new qnx tests (`syscall_qnx_test.go`: sysctl,
readv/writev, termios on a pty, statvfs, directory opens and directory
sync, wait status, accept4, file locks and more). Upstream test files are left
out on qnx when QNX lacks the function under test: dup3, getdirentries,
getfsstat, sendfile, readv with offsets, System V shared memory, extended
attributes, and the BSD sysctl test. One test is adapted: TestMmap skips
its `Madvise` call, because QNX has no `madvise`.

## Libraries

Run: `scripts/libs-fetch.sh`, then `scripts/libs-check.sh`. Transcripts in
`evidence/<arch>/libs.txt`, both ending in `# result: PASS`. Four
libraries that terminal and network programs depend on are fetched at the
versions pinned in `qnx/libs/VERSIONS` and patched with `patches/libs/`.
Their own tests are cross-compiled and run on the target. The counts are
of tests and subtests and are the same on both targets.

| Library | Patches | Its tests on QNX: pass / skip |
|---|---|---|
| github.com/mattn/go-isatty v0.0.24 | 1 | 2 / 0, also with a terminal through `ssh -tt` |
| golang.org/x/term v0.49.0 | 1 | 12 / 1 with a terminal, 11 / 2 without |
| github.com/creack/pty v1.1.24 | 1 | 10 / 0 |
| golang.org/x/net v0.65.0 | 4 | `internal/socket` 8 / 1, `ipv4` 33 / 3, `ipv6` 28 / 1, `icmp` 17 / 2, `nettest` 37 / 0, `route` 5 / 0 |

The transcript names each skipped test with its reason. One test of
`ipv4` is adapted for qnx: TestPacketConnConcurrentReadWriteUnicast gives
its raw socket a 256 KiB receive buffer, as the message of
`patches/libs/net/0004` describes. Two multicast tests of `ipv6` leave
out the group `ff30::8000:1` on qnx (`patches/libs/net/0003`).

The programs of `qnx/libs` use the libraries on the target: a terminal
is recognised, a password is read without echo, a command runs on a pty,
and packets go through `ipv4`, `ipv6` and `icmp` connections. The
patched libraries also build for linux, darwin, windows and freebsd,
with this toolchain and with Go 1.26.11.

## qnx/neutrino

Run: `scripts/neutrino-check.sh`. Transcript in
`evidence/<arch>/neutrino.txt`, ending in `# result: PASS` on both
architectures. Numbers in the table are from the x86_64 transcript.

| Step | Result |
|---|---|
| Go tests of `neutrino`, `neutrino/resmgr` and `internal/nto` (among them a close interrupted while the Go server does not reply, a process opening its own device with `GOMAXPROCS=1`, a garbage collection while a notification request waits for its server) | pass |
| Structure layouts: 188 sizes and offsets of 32 structures against a C program on the target, and against the compiler's constants for both architectures | equal |
| A directory served by Go against the same directory served by a resource manager written in C with QNX's resource manager library (a C framework server below): `ls`, `ls -l`, `find`, `cat`, `cd`, `touch`, `chmod`, `chown`, `mv`, 25 commands | identical output, directory records byte for byte |
| Create, nested directories, `mv`, `rm`, `rmdir` on the Go directory, a second path on the same channel | work |
| Permission checks for a client that is not root: open, read, write, `chmod`, `chown`, `utime`, directory changes | the Go server answers as a C framework server. One case is stricter: `chown(x, -1, own group)` by a user who does not own `x` is refused. |
| Descriptors passed on: `dup`, `fork`, `posix_spawn`, the shell. Forged `_IO_DUP` messages. | passed descriptors work, forged messages are refused |
| `devctl`, `isatty`, `fsync`, `fpathconf`, `pathconf`, `O_APPEND` | answer as a C framework server |
| Events: Go client and Go server, Go client and C server, C client and Go server, C and C | each subscriber gets its pulses |
| A Go-served path waited on by a C client with `poll()` and `select()`, with and without data, and read with a blocking `read` | time out after 300 ms without data, return and read the line when it is written |
| The same path read from Go with `SetReadDeadline`, from another process and from the serving process itself with `GOMAXPROCS=1` | a read before the write ends at its deadline, a read after it gets the line |
| Stress: for 30 s records written at random intervals to a Go-served path under a signal flood. 8 C readers in `poll()` and 8 Go readers with 300 ms deadlines, 4 more killed while they wait. | every surviving reader read every record in order (46,240 reads), none waited more than 1 s past its timeout, every open was closed |
| Stress: 16 client processes for 30 s reading, writing and listing a Go directory server on 4 goroutines under a signal flood | no wrong content, no wrong listing, every open closed |
| Servers killed with SIGKILL while goroutines wait on their descriptors, a C framework server and a Go one: a blocked `Read`, a `Read` with a deadline, a `Write`, then `Close` | every waiter returns, `Close` frees the descriptor |
| Stress: 30 s of such kills, 101 rounds for each of the two servers, with pipe and TCP traffic in the same process | all 1,212 waiting readers returned, the last 1.3 ms after the kill. 0 errors in the other I/O. No goroutine or descriptor left. |
| Priority: clients at priorities 6, 15 and 30 send to a Go server | on a channel made with `neutrino.ServerFlags` the server thread stays at its own priority. With `Options.InheritPriority` a resource manager serves each request at its client's priority, as a C framework server does. |
| `neutrino.Devctl` on a file, `/dev/null`, `/proc/self/as` and a Go resource manager, from the serving process and from another one | the flags, data and errors that `devctl` gives from C. No allocation. In 15 s under a signal flood, 2,459,896 calls by 8 goroutines, 0 lost, duplicated or corrupted. |
| C client against the Go server (`name_open`, `MsgSend`, pulses) | every reply matches byte for byte |
| Go client against a C server | pass |
| Round trip between two goroutines of one process, 16-byte message and reply | no allocation |
| `ls -l`, `cat`, `echo >`, `cp`, `cat <` on `/dev/gostats` from the target's shell | work |
| Signal flood during round trips for 30 s | 3,787,772 round trips, 0 lost, duplicated or corrupted |
| After the run | no process, path or name left on the target |

## Stop-the-world with goroutines in system calls

Run: `scripts/stw-check.sh`. Transcripts in `evidence/<arch>/stwsyscall.txt`,
both ending in `# result: PASS`. Patch 0012 is not specific to QNX. It
fixes golang/go#81759, in which `runtime.GC` can wait up to a minute for
a goroutine that entered a system call just as the world was being
stopped. On QNX many system calls are messages to servers, and the
server can be a goroutine of the same process, so the port includes the
fix. `qnx/tests/stwsyscall`
measures it in 3 runs of 60 s each. The script builds the baseline from
source.

| Build | `runtime.GC` calls longer than 100 ms | Longest |
|---|---|---|
| unmodified Go 1.27.4, Linux | 4 | 60 s |
| the full series, Linux | 0 | under 100 ms |
| the full series, QNX x86_64 | 0 | under 100 ms |
| the full series, QNX aarch64le | 0 | under 100 ms |

## QNX behaviour and what the port does

Each row is a QNX 8.0 behaviour, what the port does about it, and the
program or test that shows it. A name ending in `.c` is a program in
`qnx/tests/facts/`. A name ending in
`.txt` without a directory is the output of the program of that name,
in `evidence/<arch>/facts/`.

| QNX behaviour | What the port does | Test or evidence |
|---|---|---|
| `posix_madvise` gives no memory back. Memory is charged when it is mapped, not when it is first used. | The runtime commits memory on use and returns it by remapping. A program that frees a 256 MB block gets 258 MB back from `debug.FreeOSMemory` and ends within 2 MB of the free memory it started with. | `memrelease.c`, `memreturn.txt` |
| `pthread_kill` with thread ID 0 signals the whole process. | The runtime does not signal an M without a thread ID. | `threadsig.c` |
| A union directory read through one descriptor shows one resource manager's entries: `/` has 10 entries, one resource manager reports 6. | Package os reads directories through libc's directory streams, as on darwin. `os.ReadDir` matches `ls -a`. | `dirfd.c` |
| Readiness is reported by `ionotify` and pulses, not by a kernel queue. | The network poller arms each descriptor with `ionotify` and waits for one pulse event. Idle connections are not polled. | `ionotify.c`, `ionotify2.c` |
| A regular file is reported ready at once and never notifies. | Regular files and directories stay out of the poller, as on the BSD ports. | `ionotify.c`, os TestNonpollableDeadline |
| An arm is a synchronous message to the descriptor's server. | The poller sends it as a system call, so a process can open a device that it serves itself, also with `GOMAXPROCS=1`, and a garbage collection does not wait for the server. | `qnx/neutrino/resmgr` selfopen and notify tests |
| A server may accept an open and refuse to arm. | The call fails with `ErrNotPollable` after one read and one arm. | resmgr TestArmRefused |
| When a server dies its arms go with it and no pulse comes. | The poller's channel receives the kernel's death pulse and wakes the waiters. | `qnx/tests/serverdeath`, `evidence/<arch>/neutrino.txt` |
| On aarch64le QNX passes no `AT_HWCAP`, and reading the ID registers traps. | CPU features come from libc's `__cpu_flags`, so the AES and SHA code paths are used. | `cpuflags.c` |
| `fsync` on an `O_DIRECTORY` descriptor fails with EINVAL. | `syscall.Fsync` and `(*os.File).Sync` sync a directory through `openat(fd, ".")`. `golang.org/x/sys/unix.Fsync` does the same. | `dirsync.c` |
| There is no `SA_RESTART`. Calls that are messages to a server (`fstat`, `openat`, `lseek` and others) can end with EINTR. | The generated wrappers of `syscall` and `golang.org/x/sys/unix` restart an interrupted call. On x86_64, in 60 s with 13,234 child processes and 60 s with 1,329,000 signals, no call of `net`, `time`, `syscall` or `x/sys/unix` returned EINTR. | syscall TestRestartEINTR, `eintrnet.txt` |
| libc's `close` keeps the descriptor when a signal ends its wait for a busy server. | `syscall.Close` closes again until it is not interrupted, as libc does for its own descriptors. | `closeintr.c`, os TestCloseUnderSignals |
| A file written through a shared mapping cannot be executed for a short time. | The linker writes its output with `write`. | `gotool-etxtbsy.c`, `evidence/<arch>/gotool.txt` |
| `fork` fails in a process that has mapped a lot of memory: with a 1,075 MB mapping on a 2 GB target `fork` returns ENOMEM and `posix_spawn` works. | `os/exec` starts children with `posix_spawn`. The child gets exactly the descriptors of `ProcAttr.Files` and the signal mask a forked child would get. | `fork.c`, `spawnsem.txt`, `spawn-eintr-go.txt` |
| SIGCHLD interrupts a directory listing in progress. | The listing is retried. 44,671 listings compared while child processes run, 0 mismatches. | `evidence/x86_64/core/dirstress.txt` |
| A thread that receives a message runs at the sender's priority until its next receive. | `neutrino.ServerFlags` includes `ChannelFixedPriority`, so goroutines scheduled on that thread keep the server's priority. `Options.InheritPriority` gives a resource manager the behaviour of a C one. | neutrino TestServerPriority, resmgr TestInheritPriority, `evidence/<arch>/neutrino.txt` |
| The time zone is in `$TZ` or in the configuration string `_CS_TIMEZONE`, as the name of a zone file or a POSIX TZ string. | `time.Local` reads them in the order of libc and agrees with `date`. | time TestConfTimezone, TestEnvTZString, TestTZLocation, TestSystemTZString |
| libsocket takes name servers and the search list from the configuration strings `_CS_RESOLVE` and `_CS_DOMAIN` before `/etc/resolv.conf`. | The Go resolver reads them the same way and reloads when they change. | `resolvcs.c` (19 cases), net TestDNSReadConfigStrings, TestConfStringsReload |
| The first `malloc` of a process sets up libc's allocator. A C program makes that call before `main`. | The runtime makes it while the process has one thread. In a test where four threads make the first such call of a process at the same moment, 300 processes run for each kind of call (starting a child, reading a directory, the host name), with 0 failures. | runtime TestStartChildrenFirst, `firstcalls.txt` |
| The process manager ignores SIGTSTP, SIGTTIN and SIGTTOU, and programs started from the boot script inherit that. Only a session leader can give up its controlling terminal. | `SysProcAttr` works as on other systems. `Noctty` is used with `Setsid`. | `ttyjob.c` (26 checks), `evidence/<arch>/tty.txt` |

## QNX-specific test adaptations

Each adaptation is in the patch series (`patches/`), with the reason in a
comment next to it. Where a C or Go program in `qnx/tests/facts/` shows
the reason, the last column names it or its output in
`evidence/<arch>/facts/`. A number after a name is the number of the
check in that output.

| Package | Test | Adaptation | Reason (verified on target) |
|---|---|---|---|
| runtime | TestPhysPageSize | half-page assertion skipped on qnx, the full-page check runs | QNX `mmap` accepts a `MAP_FIXED` address that is not page aligned (returns base+2048), so the half-page probe cannot fail there (`fsfacts.c`, check 1) |
| syscall | TestOpenFileLimit | opens 768 files instead of 1200 on qnx (as on OpenBSD) | default `RLIMIT_NOFILE` is 1000, soft and hard (`fsfacts.c`, check 2) |
| os | TestGetwdDeep, TestGetwdDeepWithPWDSet | skipped when `mkdir` fails with ENAMETOOLONG on qnx | QNX resolves relative paths against the working directory, so no path can exceed `PATH_MAX`, 1024 (`fsfacts.c`, check 6) |
| os | TestRootChtimes | times truncated to 1 s on qnx (as for js, plan9) | the qnx6 file system stores one-second timestamps (`fsfacts.c`, check 3) |
| os | TestRootConsistency*/dotdot_in_path_after_symlink | skipped on qnx | QNX resolves `..` textually: with `a -> b/c`, `open("a/../x")` opens `x`, not `b/x` (`paths.c`) |
| os | TestRootRenameAfterOpen | skipped on qnx (as on wazero) | directory descriptors are path-based: `openat(dirfd, "f")` fails after the parent of `dirfd` is renamed (`fsfacts.c`, check 4) |
| os | TestRemoveAllLongPath | on qnx the nesting stops when `mkdir` fails with ENAMETOOLONG and the deepest tree that exists is removed | no path, the working directory included, can exceed `PATH_MAX`, 1024 (`fsfacts.c`, check 6) |
| net | TestBuffers_WriteTo | qnx added to the systems expected to use writev | on qnx `Buffers.WriteTo` uses writev, as on the other Unix systems |
| crypto/internal/sysrand | TestNoUrandomFallback | the /dev/urandom fallback is expected on qnx (as on AIX) | QNX libc has no getrandom, getentropy or arc4random_buf (`nm` on the SDP's libc) |
| os/signal | TestNotifyContextStringer | expected text "software termination signal" on qnx | signal names come from QNX's own strsignal |
| runtime/pprof | (MaxRSS line) | MaxRSS omitted on qnx (code, not test) | `getrusage` leaves `ru_maxrss` at 0 |
| net | TestUnixConnSpecificMethods | socket buffers 4096 instead of 2048 on qnx | with `SO_RCVBUF` 2048, a 13-byte unix datagram is not queued (`sockfacts.c`, check 1) |
| time | TestEnvTZUsage | with `$TZ` unset, the zone name "Local" is expected on qnx when the configuration string holds a zone | without `$TZ`, QNX takes the zone from `_CS_TIMEZONE` |
| debug/elf, debug/gosym | TestLargeNumberOfSegments, the `.gosymtab` tests | qnx added to the lists of ELF systems | QNX executables are ELF |
| os/signal | TestTerminalSignal (cgo) | qnx added to the systems that run it. On qnx its session leader catches SIGTSTP, so that the child it starts has the default action. | the process manager ignores SIGTSTP, SIGTTIN and SIGTTOU, and every program started from the boot script inherits that (`ttyjob.c`) |
| syscall | TestQNXNoctty, TestQNXChroot (new) | `Noctty` starts with `Setsid` and fails with EPERM without it. `Chroot` looks up the program in the new root. | only a session leader can give up its controlling terminal on QNX (`ttyjob.c`, check 5.1) |
| syscall | TestFileLimitKept (new) | a Go program on qnx starts with the soft limit on open files it was given, and so does its child | `posix_spawn` cannot set a resource limit, so the runtime leaves the limit alone and every child starts through `posix_spawn` (`nofile-go.txt`) |
| runtime | TestStartChildrenFirst (new, all Unix systems) | four threads start the first children of a process at the same moment | the first `malloc` of a process sets up libc's allocator (`firstcalls.txt`) |
| os | TestRootRebound, TestRootRemade, TestRootReboundBelow (new) | the directory of a Root, or one below it, is renamed away and its name given to another directory or to a link: the Root answers ESTALE and opens nothing outside | a directory descriptor follows its name (`dirfdname.c`, `nosymlink.c`, `rootswap-go.txt`) |
| os | TestRenameDot, TestRenameSlash (new) | `Rename` refuses a name that ends in `.` or `..`. With a source that ends in a slash it does not follow a link in the last element of the target | QNX's `rename` follows that link (`renamelink.c`) |
| os | TestReadDirectory (new) | `Read` and `ReadAt` on a directory report EISDIR | the system call fails with ENOSYS on an `O_DIRECTORY` descriptor |
| runtime | TestCPUCountRunmask (new) | the CPU count of the runtime is the number of CPUs in the runmask of the thread | `sysconf` does not follow a runmask (`threadsig.c`, `cpucount-go.txt`) |
| runtime/pprof | TestCPUProfileMultithreadMagnitude | runs on qnx as on linux | each thread is profiled with its own CPU-time timer |
| syscall | TestReadDirentAfterDup2 (new) | `ReadDirent` starts at the first entry of a directory that got its descriptor number through `Dup2` | the position is kept per descriptor number |
| archive/tar | TestFileInfoHeaderDevice (new) | the device numbers of character devices equal those `ls -l` prints | `/dev/ptyp0` has a minor number above 255 (`ls -l` prints 5, 512) |
| net/http/cgi | TestInheritLDLibraryPath (new) | the CGI process gets the server's `LD_LIBRARY_PATH` | the dynamic linker reads it |
| cmd/link | TestMergeNoteSections and the other tests of `elf_test.go` | qnx added to the ELF systems | QNX executables are ELF |
| cmd/go | script `telemetry` | does not expect counter files on qnx | the counters are off. `read` does not see at once what is written through a mapping of the file ([PORTING_NOTES.md](PORTING_NOTES.md#qnx-80-facts), "File mappings") |
| `GOROOT/test` | `nosplit.go` | left out on qnx, as on aix and openbsd | the stack guard is doubled on systems that call the C library |

## Harness notes

- Tests run in a GOROOT-shaped tree on the target. A QNX path-manager
  link (`ln -sP`) also shows it at the host's GOROOT path, because some
  tests open their sources by the absolute path compiled into the
  binary. With the `go` command on the target the tree is the shipped
  GOROOT. Without it, package files and `testdata` are copied and other
  subdirectories are created empty.
- `ZONEINFO` points at Go's `lib/time/zoneinfo.zip`, because the target
  has no `/usr/share/zoneinfo`. The shared `src/testdata` directory is shipped too.
- `TMPDIR` is `/data/var/tmp`, the real path behind `/tmp`. QNX reports
  AF_UNIX socket names with symbolic links resolved, and two net tests
  compare the two names.
- Logs show the repository by relative paths or as `$QNX8GO_ROOT`, and
  the host's home directory as `/home/user`.
- Except in the `std-user` run, tests run as root on the target, so six
  tests in os and io/ioutil that check permission errors skip.
- The ssh session of the gates has no terminal. The tests that need one
  run from `scripts/tty-check.sh`.
- Each package runs once, in `-short` mode, with the default GOMAXPROCS (4
  CPUs). The long form above is the same without `-short`.
- The host kills a test binary that outlives its `-test.timeout` by more
  than two minutes.
- With `-gotool`, the default of the std and core gates and the only
  form of the cmd gate, the tests run inside the GOROOT
  that `scripts/gotool-pack.sh` shipped. Its `bin` is in `PATH`, and
  `GOCACHE`, `GOPATH` and `HOME` are in the scratch directory. The
  harness refuses a tree made from another checkout. `QNX8GO_GOTOOL=0`
  turns this off for std and core. The cgo gate does not use the `go`
  command on the target.

## Notes for users

The notes for users of the port are in
[PORTING_NOTES.md](PORTING_NOTES.md#using-the-port), "Using the port".
