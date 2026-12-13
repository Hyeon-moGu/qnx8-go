# A Go service on QNX 8.0, step by step

This tutorial builds one small service in six steps, each a complete
program that runs on a QNX OS 8.0 target. It is written for someone who
knows QNX and C and has not used Go. At the end the service

- answers HTTP requests with JSON,
- appears in the pathname space as `/dev/hub/...`, served by a resource
  manager written in Go,
- answers native QNX messages and pulses from C clients, and notifies
  them of changes,
- reports its own counters, CPU profile and goroutine stacks, and
- is rebuilt on the target itself.

Everything shown here was run: `scripts/tutorial-check.sh` runs the six
steps on the target and checks every result. Its transcript is
`evidence/x86_64/tutorial.txt`, and the outputs below are excerpts from
it. The source, about 2,500 lines of Go and C with tests, is in
[`qnx/tutorial/`](../qnx/tutorial/).

**The service.** A *sensor hub*: it keeps the latest reading of a few named
sensors in memory (value, time, number of updates), accepts updates and
answers queries. It is small enough to read in one sitting, and it fits
a QNX system the way a real service does: several kinds of clients reach
one state through several interfaces.

**What you need.** The patched Go toolchain and a running target, as
[`BUILDING.md`](BUILDING.md) describes (`scripts/build-go.sh`,
`scripts/target-up.sh`). The commands below assume three things:

- `go` is the patched toolchain: `$QNX8GO_WORK/go/bin` is in `PATH`. The
  default `QNX8GO_WORK` is `~/qnx8go-work`.
- `qnx` is an ssh alias for the target, set in `~/.ssh/config` as below.
  The key is the one `scripts/mk-target.sh` installs in the image. The
  port is 2223 for aarch64le.

  ```
  Host qnx
      HostName 127.0.0.1
      Port 2222
      User root
      IdentityFile ~/.ssh/qnx8go_ed25519
  ```
- The working directory on the host is `qnx/tutorial`. Lines that start
  with `qnx#` run as root in `/data/tutorial` on the target. Create it
  once with `mkdir -p /data/tutorial`.

Step 4 compiles two C programs with the SDP's `qcc`, which is on `PATH`
after `. ~/qnx800/qnxsdp-env.sh`. For an aarch64le target the option is
`-Vgcc_ntoaarch64le`. No other step needs the SDP.

## Step 1: a cross-compiled hello

[`step1-hello/main.go`](../qnx/tutorial/step1-hello/main.go) prints where
it runs:

```go
func main() {
	// os.Hostname returns the node name, as uname -n prints it.
	node, err := os.Hostname()
	if err != nil {
		fmt.Fprintln(os.Stderr, "hello:", err)
		os.Exit(1)
	}
	fmt.Printf("hello from %s/%s, built with %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())
	fmt.Printf("node %s, %d CPUs\n", node, runtime.NumCPU())
}
```

Build it on the development host and copy the executable to the target:

```
host$ GOOS=qnx GOARCH=amd64 CGO_ENABLED=0 go build -o bin/ ./step1-hello
host$ scp bin/step1-hello qnx:/data/tutorial/
qnx# ./step1-hello
hello from qnx/amd64, built with go1.27.4
node qnx8go, 4 CPUs
```

`GOOS` and `GOARCH` select the target (`GOARCH=arm64` for aarch64le).
`CGO_ENABLED=0` means that no C compiler takes part. The port calls the C
library through assembly trampolines, and Go's linker writes the
executable. Building a Go program for QNX needs neither the SDP nor
`qcc`. The same build works on Windows. Programs built there and on Linux are compared byte
for byte in `evidence/x86_64/crosshost.txt`.

## Step 2: an HTTP service

[`step2-http`](../qnx/tutorial/step2-http/main.go) is the hub with one
interface, HTTP. The parts live in package
[`hub`](../qnx/tutorial/hub/): a store protected by a mutex in
`store.go`, the HTTP handlers in `http.go` and a simulator that feeds
three sensors in `sim.go`. `main` starts the parts and waits:

```go
// ctx is cancelled when SIGTERM or SIGINT arrives.
ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
defer stop()

st := hub.NewStore()
log.Printf("pid %d", os.Getpid())
err := hub.Run(ctx,
	func(ctx context.Context) error { return hub.Simulate(ctx, st, time.Second) },
	func(ctx context.Context) error { return hub.ServeHTTP(ctx, *addr, hub.NewHandler(st)) },
)
```

Three Go ideas appear here, and the rest of the tutorial uses nothing more:

- A **goroutine** is a function running concurrently with the rest of the
  program. The Go runtime schedules goroutines onto a few OS threads. A
  goroutine costs a few kilobytes, so a server starts one per client.
  `hub.Run` starts each part in one.
- A **context** carries a cancellation signal to every part that was
  given it. When `slay` sends SIGTERM, the context is cancelled, and
  each part finishes what it is doing and returns.
- **`defer`** runs a call when the surrounding function returns, whatever
  path it takes. It does the work of the cleanup code at the end of a C
  function.

The package has tests. They run on the host and, cross-compiled, on the
target:

```
host$ go test ./hub
host$ GOOS=qnx GOARCH=amd64 CGO_ENABLED=0 go test -c -o bin/hub.test ./hub
host$ GOOS=qnx GOARCH=amd64 CGO_ENABLED=0 go build -o bin/ ./step2-http ./cmd/hubctl
host$ scp bin/step2-http bin/hubctl bin/hub.test qnx:/data/tutorial/
qnx# ./hub.test -test.v
```

The programs of the later steps are built and copied the same way.

Run the service and talk to it, on the target with the small client
[`cmd/hubctl`](../qnx/tutorial/cmd/hubctl/main.go) and from the host with
`curl` through an ssh tunnel:

```
qnx# ./step2-http > step2.log 2>&1 &
qnx# ./hubctl list
humidity = 55.25 (updates: 1)
pressure = 1013.01 (updates: 1)
temp = 21.04 (updates: 1)
qnx# ./hubctl set setpoint 21.5
setpoint = 21.5 (updates: 1)

host$ ssh -N -L 18380:localhost:8380 qnx &
host$ curl -s -X PUT -d '{"value": 18.25}' localhost:18380/sensors/setpoint
{
  "name": "setpoint",
  "value": 18.25,
  "time": "2026-12-12T12:46:13.227601366Z",
  "updates": 2
}
qnx# ./hubctl get setpoint
setpoint = 18.25 (updates: 2)
qnx# slay -s TERM step2-http
```

The log ends with `http: stopped` and `hub: clean exit`. Requests in
progress are finished first. The TCP stack is QNX's io-sock. The Go
runtime waits for sockets with `ionotify` and pulses, not with `poll`.

## Step 3: the hub in the pathname space

On QNX a service usually appears as a path. [`step3-devfile`](../qnx/tutorial/step3-devfile/main.go)
adds a flag for the directory and one function to the list in `main`:

```go
func(ctx context.Context) error { return devfile.Serve(ctx, *dir, st) },
```

Package [`devfile`](../qnx/tutorial/hub/devfile/devfile_qnx.go) is a
resource manager written in Go on top of
[`qnx/neutrino/resmgr`](../qnx/neutrino/resmgr/). `resmgr` speaks the
I/O message protocol directly (`_IO_CONNECT`, `_IO_READ`, `_IO_WRITE`,
`_IO_STAT`, directory reads and more). It contains no C and does not
use cgo. `/dev/hub` is one directory, registered once and served on one
channel. A directory is a handler with two more methods, `Lookup` and
`ReadDir`:

```go
func (d dirHandler) Lookup(ctx context.Context, name string) (resmgr.Handler, error) {
	if name == ListName {
		return listHandler{d.s}, nil
	}
	if _, ok := d.s.Get(name); !ok {
		return nil, syscall.ENOENT
	}
	return sensorHandler{d.s, name}, nil
}

// ReadDir lists the sensors as they are now. resmgr calls it once for each
// pass of a program over the directory, so a listing is consistent even
// while sensors come and go.
func (d dirHandler) ReadDir(ctx context.Context) ([]resmgr.DirEntry, error) {
	names, _ := d.s.Names()
	ents := []resmgr.DirEntry{{Name: ListName}}
	for _, n := range names {
		if n != ListName {
			ents = append(ents, resmgr.DirEntry{Name: n})
		}
	}
	return ents, nil
}
```

A file below it is a handler with `Open` and `Stat`. A handler
returns errors as errno values, and the client gets the same errno. Two optional methods,
`Create` and `Remove`, make `echo > /dev/hub/new` and `rm` work. The
ordinary tools now run against the Go process:

```
qnx# ./step3-devfile > step3.log 2>&1 &
qnx# ls -ld /dev/hub
drwxr-xr-x  2 root root 0 2026-12-12 12:46 /dev/hub
qnx# ls -l /dev/hub
total 0
-rw-r--r--  1 root root   6 2026-12-12 12:46 humidity
-rw-r--r--  1 root root   8 2026-12-12 12:46 pressure
-rw-r--r--  1 root root 192 2026-12-12 12:46 sensors
-rw-r--r--  1 root root   6 2026-12-12 12:46 temp
qnx# find /dev/hub
/dev/hub
/dev/hub/sensors
/dev/hub/humidity
/dev/hub/pressure
/dev/hub/temp
qnx# cat /dev/hub/sensors
humidity               55.19        1  2026-12-12T12:46:14.751Z
pressure             1013.08        1  2026-12-12T12:46:14.751Z
temp                   21.09        1  2026-12-12T12:46:14.751Z
qnx# ./hubctl set setpoint 21.5
setpoint = 21.5 (updates: 1)
qnx# cat /dev/hub/setpoint
21.5
qnx# echo 19.75 > /dev/hub/setpoint
qnx# ./hubctl get setpoint
setpoint = 19.75 (updates: 2)
qnx# echo outside=4.5 > /dev/hub/sensors
qnx# cat /dev/hub/outside
4.5
qnx# echo 7 > /dev/hub/inside && ./hubctl get inside
inside = 7 (updates: 1)
qnx# rm /dev/hub/outside /dev/hub/inside && ls /dev/hub
humidity
pressure
sensors
setpoint
temp
qnx# cat /dev/hub/nothing
cat: /dev/hub/nothing: No such file or directory
qnx# slay -s TERM step3-devfile
```

HTTP and the files are two views of one store. A value set with `echo`
is read over HTTP, and the other way round. A file created with `echo`,
or a `name=value` line written to `sensors`, is a sensor. `rm` removes
it for every interface. Nothing is registered per sensor: the directory
is read from the store whenever a program lists it or opens a name.

Two goroutines receive on the directory's channel, like the threads of
a C resource manager's pool. Requests on one open file are handled one
at a time. On SIGTERM the path is removed (`devfile: removed /dev/hub`
in the log), and `ls /dev/hub` then reports that it does not exist.
The server runs as root. As uid 1000, registering the path fails with
EPERM. The hub's directory is flat.

The directory replies come from `resmgr` and match those of QNX's
resource-manager library. A C resource manager built with that library
logs what `ls`, `find`, `cat`, `rm`, `mkdir` and `mv` send, and the
directory records of a Go server on `resmgr` equal its records byte
for byte (`qnx/tests/neutrino/dirfacts.c`,
`evidence/x86_64/neutrino.txt`).

## Step 4: native messages and C clients

HTTP is for the outside world. Inside a QNX system, C programs talk to a
server with `MsgSend`. [`step4-messages`](../qnx/tutorial/step4-messages/main.go)
adds the third interface:

```go
func(ctx context.Context) error { return hubmsg.ServeName(ctx, *name, st) },
```

The protocol is one header that C clients include,
[`hubmsg.h`](../qnx/tutorial/step4-messages/hubmsg.h):

```c
#define HUB_NAME          "sensorhub"
#define HUB_MSG_SET       0x4801
#define HUB_MSG_GET       0x4802
#define HUB_MSG_WATCH     0x4803
#define HUB_PULSE_EVENT   (_PULSE_CODE_MINAVAIL)
#define HUB_PULSE_CHANGED (_PULSE_CODE_MINAVAIL + 1)
#define HUB_EVENTS_SENSOR "events"
#define HUB_NAME_SIZE     16 /* up to 15 of a-z 0-9 '-' '_', NUL-padded */

typedef struct {
	uint16_t type;               /* offset  0: HUB_MSG_SET or HUB_MSG_GET */
	uint16_t zero[3];            /* offset  2: must be 0 */
	char     name[HUB_NAME_SIZE]; /* offset  8: the sensor, NUL-padded */
	double   value;              /* offset 24: the new value for SET */
} hub_msg_t;                     /* 32 bytes */
```

The C side fixes sizes and offsets with `_Static_assert`. The Go side
encodes each field at its offset
([`hubmsg.go`](../qnx/tutorial/hub/hubmsg/hubmsg.go), with tests).
Neither language guesses a structure layout. The server is the usual
receive loop of a C server, written in Go
([`server_qnx.go`](../qnx/tutorial/hub/hubmsg/server_qnx.go)). In outline:

```go
ch, err := neutrino.Attach(name) // name_attach: /dev/name/local/sensorhub
...
for {
	n, err := ch.Receive(buf, &m) // MsgReceive
	...
	if m.IsPulse() {
		// HUB_PULSE_EVENT from a client, or the kernel saying that a
		// client is gone (its watches are dropped)
		continue
	}
	answer(&m, buf[:n], s, out) // MsgReply, or MsgError with an errno
}
```

The goroutine that calls `Receive` blocks in `MsgReceive` and holds an OS
thread while it waits. The Go scheduler runs the rest of the program on
other threads. Several goroutines may receive on one channel, like the
threads of a C server's pool.

The client is plain C, [`client.c`](../qnx/tutorial/step4-messages/client.c):
`name_open`, `MsgSend`, `MsgSendPulse`. A second C program,
[`load.c`](../qnx/tutorial/step4-messages/load.c), sends updates as fast
as it can.

```
host$ qcc -Vgcc_ntox86_64 -Wall -Wextra -o bin/hubclient step4-messages/client.c
host$ qcc -Vgcc_ntox86_64 -Wall -Wextra -o bin/hubload step4-messages/load.c
host$ scp bin/step4-messages bin/hubclient bin/hubload qnx:/data/tutorial/
qnx# ./step4-messages > step4.log 2>&1 &
qnx# ls /dev/name/local
sensorhub
qnx# ./hubclient set setpoint 21.5
setpoint = 21.5 (updates: 1)
qnx# echo 23.125 > /dev/hub/setpoint
qnx# ./hubclient get setpoint
setpoint = 23.125 (updates: 2)
qnx# ./hubclient get nothing
hubclient: get nothing: No such file or directory
qnx# ./hubclient event 5 && ./hubclient event 2
sent pulse: events += 5
sent pulse: events += 2
qnx# cat /dev/hub/events
7
```

A value set by the C client is read over HTTP and with `cat`. When the
Go server returns an errno, here ENOENT, `MsgSend` in the C client fails
with it.

**Being told instead of asking.** A client that wants every change of a
sensor does not poll. It gives the hub an event, and the hub delivers it
when the sensor changes, whichever interface changed it. On QNX 8.0 a
server can deliver only an event that the client registered for that
server, so the C side is:

```c
ch = ChannelCreate(0);
self = ConnectAttach(0, 0, ch, _NTO_SIDE_CHANNEL, 0);
SIGEV_PULSE_INIT(&w.event, self, SIGEV_PULSE_PRIO_INHERIT, HUB_PULSE_CHANGED, 0);
w.event.sigev_notify |= SIGEV_FLAG_UPDATEABLE; /* the value: the update count */
MsgRegisterEvent(&w.event, coid);
MsgSend(coid, &w, sizeof w, &reply, sizeof reply); /* HUB_MSG_WATCH */
for (;;)
	MsgReceivePulse(ch, &p, sizeof p, NULL);
```

The Go side keeps the event and calls `DeliverEvent`
(`MsgDeliverEvent`) when the store reports a change. Change the sensor
three ways and watch:

```
qnx# ./hubclient watch setpoint 3 > watch.log 2>&1 &
qnx# ./hubctl set setpoint 30
qnx# echo 31.5 > /dev/hub/setpoint
qnx# ./hubclient set setpoint 32.25
qnx# cat watch.log
watching setpoint (updates: 2)
setpoint = 30 (updates: 3)
setpoint = 31.5 (updates: 4)
setpoint = 32.25 (updates: 5)
qnx# slay -s TERM step4-messages
```

The server follows three rules of QNX 8.0, each shown by
`qnx/tests/neutrino/facts.c` in `evidence/x86_64/neutrino.txt`:

- An event that is not registered is refused with EACCES.
- The receive ID of a message stays usable for delivery after the reply.
- A server must forget a client's receive IDs when the kernel reports
  the client gone, because the same ID can otherwise reach that client's
  next connection.

Under load from `hubload`, 100,000 round trips took 1.04 s on the x86_64
KVM target, 10.4 microseconds each. QNX has no `SA_RESTART`, and the Go runtime
preempts goroutines with a signal. Package `neutrino` retries
`MsgReceive` and runs `MsgSend` and `MsgDeliverEvent` with signals
blocked, so the code above needs no `EINTR` handling.

## Step 5: counters, profiles and stacks

Go's standard library gives an operator counters, profiles and stacks
with little code. [`step5-observe`](../qnx/tutorial/step5-observe/main.go)
wraps the store in a type that counts calls per interface, publishes the
counters with the standard `expvar` package, and mounts the standard
profiler on the HTTP port.

Take a CPU profile from the host while the C load program runs on the
target for 8 seconds (`-t 8`), and read it on the host:

```
host$ GOOS=qnx GOARCH=amd64 CGO_ENABLED=0 go build -o bin/ ./step5-observe
host$ scp bin/step5-observe qnx:/data/tutorial/
qnx# ./step5-observe > step5.log 2>&1 &
qnx# ./hubload -t 8 > load.log 2>&1 &
host$ curl -s -o cpu.prof 'localhost:18380/debug/pprof/profile?seconds=5'
host$ go tool pprof -top -nodecount=10 bin/step5-observe cpu.prof
Duration: 5s, Total samples = 4240ms (84.80%)
...
      flat  flat%   sum%        cum   cum%
    4240ms   100%   100%     4240ms   100%  syscall.syscall6X
...
         0     0%   100%     4080ms 96.23%  github.com/Hyeon-moGu/qnx8-go/qnx/neutrino.(*Channel).Receive (inline)
...
         0     0%   100%      160ms  3.77%  github.com/Hyeon-moGu/qnx8-go/qnx/neutrino.ReceiveID.Reply
...
         0     0%   100%     4240ms   100%  github.com/Hyeon-moGu/qnx8-go/qnx/tutorial/hub/hubmsg.Serve
```

(Four of the ten lines of the table are shown.)

The profile shows that the hub spends its time in the kernel calls of
the receive loop, not in its own code. Profiling on QNX uses a
per-thread CPU-time timer, because QNX's `setitimer` has no profiling
timer.

Counters, after that load run and the requests of the steps before:

```
host$ curl -s localhost:18380/debug/vars | grep -E '"(updates|queries)"'
"queries": {"devfile": 7, "http": 1},
"updates": {"messages": 720001}
```

Goroutine stacks, on demand:

```
qnx# slay -s QUIT step5-observe
qnx# grep -A1 'hubmsg.Serve(' step5.log
```

SIGQUIT makes a Go program print the stack of every goroutine and exit.
The dump shows the message server blocked in `Receive`, the two
goroutines that serve `/dev/hub`, the HTTP server and the simulator. The
kernel removes the paths and the name of the dead process, and the hub
can be started again at once.

## Step 6: a build on QNX

Step 6 builds the program of step 5 on the target. The Go toolchain itself runs on QNX
(`scripts/gotool-pack.sh --cmd-src --ship` puts it on the target), so the
source of step 5 can be copied there and built in place. The hub depends
on `qnx/neutrino` through a `replace` directive in `go.mod`, so its
dependencies are vendored first:

```
host$ go mod vendor
host$ tar cf hubsrc.tar go.mod hub step5-observe vendor
host$ scp hubsrc.tar qnx:/data/tutorial/

qnx# mkdir src tmp && cd src && tar xf ../hubsrc.tar
qnx# export PATH=/data/qnx8go/goroot/bin:$PATH GOCACHE=/data/tutorial/gocache GOTMPDIR=/data/tutorial/tmp
qnx# go version
go version go1.27.4 qnx/amd64
qnx# time go build -o ../step6-ontarget ./step5-observe
   18.81s real    28.60s user     0.00s system
qnx# go vet ./step5-observe
qnx# cd ..
qnx# ./step6-ontarget > step6.log 2>&1 &
qnx# ./hubclient set setpoint 42.5
setpoint = 42.5 (updates: 1)
qnx# slay -s TERM step6-ontarget
```

The first build compiles the standard library packages it needs into the
build cache, and later builds reuse it. Programs whose dependencies are
public modules skip the vendoring. With a CA bundle on the target,
`go install module@version` fetches from the module proxy on QNX
(`evidence/x86_64/showcase.txt`, last part).

## Further topics

- **aarch64le.** The six steps also pass on the aarch64le target, built
  with `GOARCH=arm64` (`evidence/aarch64le/tutorial.txt`).
- **Calling C libraries.** The hub is pure Go and its own process. It
  works with C programs through messages, as in steps 3 and 4. A program
  that links C code is built with cgo ([BUILDING.md](BUILDING.md)).
- **Real-time processes.** A Go service runs beside the real-time C and
  C++ processes of a system and talks to them by messages.
  [PORTING_NOTES.md](PORTING_NOTES.md#using-the-port) describes
  priorities and the runtime's threads.
- **Waiting on a file with `poll`.** The resource-manager package serves
  `poll`, `select` and Go read deadlines for a file that implements
  `resmgr.Pollable`, such as a queue or a device whose reads wait. The
  hub's sensor files are always ready, so that `cat /dev/hub/temp`
  prints the value and ends. A client that wants to be told of a change
  uses the watch of step 4.

## Running all of it

From the repository root, with the SDP environment set and after
`scripts/gotool-pack.sh --cmd-src --ship`:

```
scripts/tutorial-check.sh > evidence/x86_64/tutorial.txt
```

The script builds everything and runs the six steps on the target with
the commands above. It checks each result: the value read through one
interface equals the value set through another, in every combination.
It removes what it created. On the x86_64 target it takes under two
minutes, about 20 s of which is the build on QNX. `QNX_ARCH=aarch64le`
runs it on the other target.
