# Building and running

The scripts run on Linux. The tested host is Ubuntu 24.04 under WSL2 on
Windows 11 (QEMU 8.2.2, KVM available inside WSL2). QNX SDP files are
proprietary. Install your own copy. Nothing from it is in this
repository.

## What you need

| Item | Purpose |
|---|---|
| QNX SDP 8.0 with the x86_64 and aarch64le targets, installed at `~/qnx800` (or set `QNX_SDP`) | `qcc`, `mkqnximage`, headers for regenerating the syscall tables. [Free non-commercial license](https://www.qnx.com/getqnx). [QNX's guide for WSL2](https://devblog.qnx.com/using-qnx-with-wsl2/). |
| For the aarch64le target: SDP packages `com.qnx.qnx800.target.qemuvirt` and `com.qnx.qnx800.target.driver.virtio` | provide `startup-qemu-virt` and `devb-virtio` for the aarch64le image |
| `qemu-system-x86`, `qemu-system-arm`, `qemu-utils` | run the targets |
| `git`, `curl`, `python3`, `openssh-client`, `file` | fetch, deploy, check |
| Membership in the `kvm` group (optional) | hardware acceleration for the x86_64 target |
| About 30 GB of disk | SDP (3.6 GB), Go trees and build cache, two target images (about 4.4 GB each) |

A bootstrap Go toolchain is downloaded by `scripts/fetch-upstream.sh` and
checked against its published SHA-256. No system Go is needed.

The SDP is needed to build the targets, the C reproducers and programs
that contain C (cgo), and to regenerate the syscall tables. Building the
Go toolchain and cross-compiling pure Go programs for QNX do not use it.

## From zero to a Go program on QNX

```sh
scripts/fetch-upstream.sh       # pinned Go and bootstrap Go into ~/qnx8go-work
scripts/apply-patches.sh        # apply patches/ on branch "qnx"
scripts/build-go.sh             # build the toolchain (about 2 minutes)

scripts/mk-target.sh            # build the QNX 8.0 QEMU image with mkqnximage
scripts/target-up.sh            # boot it headless, ssh on 127.0.0.1:2222
scripts/hello-c-check.sh        # C hello built with qcc runs on the target
scripts/hello-go-check.sh       # Go hello programs built for qnx run on the target
scripts/target-down.sh
```

`scripts/apply-patches.sh` always makes the same checkout, commit
`63a828ea10`. The logs in `evidence/` name `c7bd119a21`. Both have the
same tree, `da342f7dd54f`, and differ in commit dates only
(`git -C ~/qnx8go-work/go rev-parse 'HEAD^{tree}'` prints it).

For aarch64le, prefix every command that builds, boots or uses a target
with `QNX_ARCH=aarch64le` (ssh on port 2223). That target is an emulated
Cortex-A57. The gate scripts (`gate-*.sh`) in "Running the tests" each
run a whole suite and replace its results in `evidence/<arch>/`. For
them, start the aarch64le target with QEMU's single-threaded emulation,
`QNX_ARCH=aarch64le QNX8GO_TARGET_TCG=single scripts/target-up.sh`, and
set `QNX8GO_TEST_TIMEOUT=90m`
([PORTING_NOTES.md](PORTING_NOTES.md#targets)).

To build your own program for QNX with the patched toolchain:

```sh
GOOS=qnx GOARCH=amd64 CGO_ENABLED=0 ~/qnx8go-work/go/bin/go build -o hello .
/path/to/qnx8-go/scripts/qnx-run.sh ./hello   # with the target up: copy to it, run, return its exit status
```

Use `GOARCH=arm64` for aarch64le.

A program that contains C is built with cgo. The SDP's GCC compiles and
links it:

```sh
. ~/qnx800/qnxsdp-env.sh
GOOS=qnx GOARCH=amd64 CGO_ENABLED=1 CC=ntox86_64-gcc ~/qnx8go-work/go/bin/go build -o hello-cgo .
```

For arm64 use `CC=ntoaarch64-gcc`. For C++ sources set
`CXX=ntox86_64-g++` or `CXX=ntoaarch64-g++`. Examples are in
`qnx/tests/cgo/`.

## Running the tests

```sh
scripts/qnx-test.sh -v runtime sync              # chosen packages, logs under evidence/<arch>/tests/
scripts/gate-core.sh                             # core packages, two more os runs, directory stress
scripts/gate-std.sh                              # every std package that has tests
scripts/gate-cgo.sh                              # cgo: programs, the runtime's cgo test program, std packages built with cgo
scripts/gate-cmd.sh                              # every package under cmd that has tests, on a 6 GB target
QNX8GO_STD_USER=1000:1000 scripts/gate-std.sh    # the std packages again as a user other than root
QNX8GO_STD_BUILDMODE=pie scripts/gate-std.sh     # and with the test binaries built as position-independent executables
scripts/tty-check.sh                             # the tests of syscall and os that need a controlling terminal, through ssh -tt
scripts/stw-check.sh                             # stop-the-world check: unmodified Go, the series before patch 0012, the full series
scripts/speed-check.sh                           # the programs in qnx/tests/speed, once each on the target
scripts/rt-check.sh                              # wake-up lateness of a real-time C thread beside Go programs (x86_64)
scripts/xsys-fetch.sh && scripts/xsys-apply.sh   # golang.org/x/sys for qnx, which the next three lines use
scripts/facts-check.sh                           # the reproducers behind the QNX facts (C, and eleven in Go)
scripts/libs-fetch.sh && scripts/libs-check.sh   # go-isatty, x/term, creack/pty and x/net with patches/libs/
scripts/showcase-fetch.sh                        # nats-server, mochi-mqtt, grpc-go and bbolt at their pins, patched
SSL_CERT_FILE=/data/qnx8go/ca-certificates.crt scripts/showcase-check.sh   # build them, run and check them on the target (the CA bundle is copied as in "The long form")
scripts/tutorial-check.sh                        # the six steps of TUTORIAL.md on the target
```

The gate scripts replace the committed results in `evidence/<arch>/`.
They finish with `scripts/evidence-slim.sh`, which keeps the summary,
the list of skipped tests and the full logs of packages that did not
pass. `gate-core.sh` and `gate-std.sh` first build the Go toolchain for
qnx and copy it to the target (`scripts/gotool-pack.sh --cmd-src
--ship`), so that the tests that build and run programs are not skipped.
`QNX8GO_GOTOOL=0` leaves that out, and those tests skip. The
standard-library run takes about 15 minutes on x86_64 and about 80
minutes on the emulated aarch64le target.

The committed gate results are from the default x86_64 target and from the
aarch64le target started with `QNX8GO_TARGET_TCG=single`, with 6 GB for
`std-long/` and `cmd/` and the default 2 GB and 4 CPUs for the others. A
gate on a target started with other options writes outside the
repository, to `$QNX8GO_WORK/evidence-other/`, and names the options in
its summary.

The two variants of `gate-std.sh` write `evidence/<arch>/std-user/` and
`evidence/<arch>/std-pie/`. The first starts each test binary through
`on -u 1000:1000`. The second builds them with `-buildmode=pie`. For
single packages the equivalents are
`QNX8GO_TEST_USER=1000:1000 scripts/qnx-test.sh` and
`scripts/qnx-test.sh -buildmode pie`.

`scripts/gate-cmd.sh` writes `evidence/<arch>/cmd/` and needs a 6 GB
target (`QNX8GO_TARGET_RAM=6G`), because the tests of `cmd/cover` and
`cmd/internal/testdir` build many programs on the target.

`scripts/gate-cgo.sh` writes `evidence/<arch>/cgo/`. Two of its parts
can also run on their own. `scripts/cgo-check.sh` runs the programs in `qnx/tests/cgo/`.
`scripts/cgo-testprog.sh` runs the entries of
`runtime/testdata/testprogcgo` listed in
`qnx/tests/cgo/testprogcgo.tsv`. To test one package with cgo, run
`scripts/qnx-test.sh -cgo [-tags netcgo] <package>`.

### The long form

The long form runs the same packages without `-test.short` and writes to
`evidence/<arch>/std-long/`. It needs a 6 GB target. The crypto packages
also need a CA bundle on the target and a module proxy, because they
download test vectors with the `go` command and the QNX image has no
certificates:

```sh
scripts/target-down.sh && QNX8GO_TARGET_RAM=6G scripts/target-up.sh
ssh -i ~/.ssh/qnx8go_ed25519 -p 2222 -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null root@127.0.0.1 \
    'mkdir -p /data/qnx8go && cat > /data/qnx8go/ca-certificates.crt' < /etc/ssl/certs/ca-certificates.crt   # port 2223 for aarch64le
QNX8GO_LONG=1 \
QNX8GO_TEST_ENV="SSL_CERT_FILE=/data/qnx8go/ca-certificates.crt GOPROXY=https://proxy.golang.org,direct GOFLAGS='-modcacherw -timeout=120m' CGO_ENABLED=0" \
    scripts/gate-std.sh                     # about 35 minutes on x86_64
```

`CGO_ENABLED=0` is for the tests that load packages with `go/build` on
the target, which has no C compiler. The `-timeout` in `GOFLAGS` is for
the `go test` commands that tests start on the target.

In the long form, `archive/zip` reads two archives with 4 GB central
directories. It needs an 18 GB target. Start the target with
`QNX8GO_TARGET_RAM=18G`, then run that package alone. `$LONGENV` stands
for the value of `QNX8GO_TEST_ENV` above:

```sh
QNX8GO_GOTOOL=1 QNX8GO_TEST_ARGS=-test.short=false QNX8GO_TEST_TIMEOUT=240m QNX8GO_TEST_ENV="$LONGENV" \
    scripts/qnx-test.sh -v -goroot archive/zip
```

On aarch64le the long form runs with single-threaded emulation and
`QNX8GO_TEST_TIMEOUT=240m`, and takes about 4.5 hours.

## The Go toolchain on QNX

```sh
scripts/gotool-pack.sh --cmd-src --ship   # go, compile, link, vet and gofmt for qnx, GOROOT in /data/qnx8go/goroot
scripts/gotool-check.sh                   # go build, run, vet, test and gofmt on the target
```

On the target the `go` command finds its GOROOT from its own path:

```sh
export PATH=/data/qnx8go/goroot/bin:$PATH GOCACHE=/data/gocache GOPROXY=off
go build -o hello . && ./hello
```

On x86_64 the GOROOT is 280 MB in 12,186 files. With a CA bundle on the
target (`SSL_CERT_FILE`, as for the long form above) and `GOPROXY` set,
the `go` command fetches modules there. With `GOPROXY=off`, a program's
dependencies must be vendored.

## Building without the SDP

```sh
scripts/host-check.sh           # everything that needs neither the SDP nor a target
```

It fetches, patches and builds the toolchain. It cross-compiles `std`,
`cmd` and this repository's Go code for qnx/amd64 and qnx/arm64, and
runs `go vet` on the QNX packages. It builds a hello program in two
directories. Both must be QNX executables with the SHA-256 that
`evidence/x86_64/crosshost.txt` records. The amd64 one is the program
that ran on the target. `.github/workflows/build.yml` runs it on every push.

```sh
scripts/crosshost-check.sh      # from WSL2: builds a Go toolchain for Windows, uses it on
                                # native Windows to build qnx programs, compares them with
                                # Linux builds and runs them on the x86_64 target
```

## golang.org/x/sys and qnx/neutrino

```sh
scripts/xsys-fetch.sh           # golang.org/x/sys at the pinned version into ~/qnx8go-work/x-sys
scripts/xsys-apply.sh           # apply patches/x-sys/
scripts/xsys-test.sh            # run its tests on the target
scripts/xsys-vendor.sh --check  # check that cmd/vendor in the Go tree matches the patched x/sys checkout
scripts/neutrino-check.sh       # qnx/neutrino: tests, C client and Go server, cat /dev/gostats
```

A program that imports `golang.org/x/sys` builds for qnx with a `replace`
directive pointing at that checkout:

```
replace golang.org/x/sys => /path/to/qnx8go-work/x-sys
```

`qnx/neutrino` is an ordinary Go module
(`github.com/Hyeon-moGu/qnx8-go/qnx/neutrino`). It needs the patched
toolchain and nothing else.

## Environment variables

| Variable | Default | Meaning |
|---|---|---|
| **Paths** | | |
| `QNX_SDP` | `~/qnx800` | SDP install root |
| `QNX8GO_WORK` | `~/qnx8go-work` | upstream checkout, bootstrap Go, build output |
| `QNX8GO_TARGET_DIR` | `~/qnx8go-target` | target images |
| `QNX8GO_SSH_KEY` | `~/.ssh/qnx8go_ed25519` | key installed in the image for root |
| `QNX8GO_EVIDENCE_OTHER` | `$QNX8GO_WORK/evidence-other` | where a gate writes on a target started with other options |
| **Target** | | |
| `QNX_ARCH` | `x86_64` | target: `x86_64` or `aarch64le` |
| `QNX8GO_SSH_PORT` | `2222` (x86_64), `2223` (aarch64le) | host port forwarded to the target's `sshd` |
| `QNX8GO_TARGET_RAM` | `2G` | memory of the virtual machine `target-up.sh` starts |
| `QNX8GO_TARGET_CPUS` | `4` | its number of CPUs |
| `QNX8GO_TARGET_TCG` | unset | aarch64le: `single` starts QEMU with `-accel tcg,thread=single` |
| `QNX8GO_GOTOOL_DIR` | `/data/qnx8go/goroot` | where the toolchain is put on the target |
| **Tests** | | |
| `QNX8GO_TEST_TIMEOUT` | `10m` (`60m` in the long form) | per test binary |
| `QNX8GO_TEST_ENV` | empty | extra environment for the test binaries, `NAME=value` words |
| `QNX8GO_TEST_USER` | unset | `uid:gid`: `qnx-test.sh` runs the test binaries as that user through `on -u` |
| `QNX8GO_TMPDIR` | real path behind `/tmp` | `TMPDIR` for tests on the target |
| **Gates** | | |
| `QNX8GO_GOTOOL` | `1` in the std, core and cmd gates | run the tests with the `go` command on the target |
| `QNX8GO_LONG` | unset | `1`: `gate-std.sh` runs without `-test.short` into `std-long/` |
| `QNX8GO_STD_USER`, `QNX8GO_STD_BUILDMODE` | unset | the variants of `gate-std.sh` above, one at a time |
| `QNX8GO_CMD_PKGS` | unset | `gate-cmd.sh`: a `grep -E` expression that limits the packages |
| **Real-time check** | | |
| `RT_SECONDS`, `RT_PRIORITY`, `RT_PERIOD_US`, `RT_RUNS`, `RT_TOLERANCE_NS` | see `rt-check.sh` | length, priority, period, number of runs and timer tolerance |

Keep `QNX8GO_WORK` on the Linux file system. Under WSL2 a build on a
Windows drive (`/mnt/c`) is many times slower.

## Target setup

- Images come from the SDP's `mkqnximage` (`--type=qemu`, 4 CPUs, 2 GB RAM,
  4 GB `/data` with 65,536 inodes, DHCP, an ssh key for root). The default
  3,072 inodes are too few for the standard-library run, which ships the
  whole `GOROOT/src`.
- The images boot with this repository's own QEMU command line and
  user-mode networking (`hostfwd` to the target's port 22).
  `mkqnximage --run` is not used, because its runner needs a network
  bridge, and a bridge needs root. The target gets 10.0.2.15 and reaches the Internet through
  QEMU's user-mode network. Only forwarded ports reach the target.
- x86_64 uses `-enable-kvm -cpu host` when `/dev/kvm` is writable and falls
  back to emulation otherwise. aarch64le uses `-machine virt-4.2
  -cpu cortex-a57`, as the SDP's own runner does.
- Binaries are copied with `ssh ... 'cat > file'`, so the target needs only
  `sshd` and `sh`. Test binaries are removed after each run.
- Target images and the ssh key stay outside the repository
  (`~/qnx8go-target`, `~/.ssh`): the images contain QNX binaries.
- `scripts/target-up.sh` gives each target two sockets in its `output`
  directory: `qemu.ser`, the serial console with a root shell that works
  when ssh does not, and `qemu.mon`, the QEMU monitor.

## Regenerating the syscall tables

`scripts/gen-syscall.sh [types|errors|syscall|all]` rebuilds the generated
files of package `syscall` from the SDP headers with the SDP's GCC and
`cgo -godefs`. The `errors`
step runs its helper program on the target so that error and signal texts
are QNX's own. The target must be up.
