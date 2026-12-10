/*
 * Copyright 2026 The qnx8-go Authors. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 *
 * What a C client waiting on a served path gets when the server process
 * dies. The Go runtime's network poller (runtime/netpoll_qnx.go) parks a
 * goroutine until a pulse armed with ionotify() arrives from the server
 * of the descriptor. This program shows what the C library and the kernel
 * give a waiting C program instead. It also shows what the kernel tells a
 * process whose server goes. goclient does the same for Go.
 *
 * Every point starts a separate server as a child process, with the
 * command SERVER PATH. PATH is /dev/nto2-sdeath-<pid>. The server is one
 * of these:
 *
 *   - cserver.c, built with QNX's C framework
 *   - goserver, built with package resmgr
 *
 * Both make blocking readers wait. cserver.c does it by not replying.
 *
 * Each point then does this:
 *
 *   - waits until the path exists
 *   - makes its clients wait
 *   - kills the server with SIGKILL and reaps it
 *   - reports what each waiter got, in milliseconds after the kill ("+N ms")
 *
 * Nothing of the path's data is ever pending.
 *
 *   read         a thread blocked in read()
 *   pollselect   three threads, each on a separate descriptor. One is in
 *                poll(POLLIN, -1), one in select(readfds, no timeout) and
 *                one in poll(POLLIN, 4000 ms). The point also reports the
 *                next poll() and read() of each that returns.
 *   ionotify     ionotify(_NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT) with
 *                a pulse event registered as the Go runtime registers its
 *                event, for any server and with an updateable value. A
 *                control comes first, in which data written through a
 *                second descriptor delivers the pulse. Then comes the arm
 *                that is pending when the server dies.
 *   coid         a channel made with _NTO_CHF_COID_DISCONNECT and a second
 *                one. The point reports the pulses that arrive when the
 *                server dies for two opens, a dup and a side-channel
 *                connection to the server's channel. It then reports what
 *                the dead connections answer.
 *   nameattach   the same pulses on the channel of name_attach, in a
 *                process with no other channel
 *   all          every point above, each with a fresh server
 *
 * Usage: cclient POINT SERVER
 *
 * Run as root, because the servers register a path.
 *
 * Build: qcc -Wall -Wextra -Werror -o sd-cclient cclient.c
 */
#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <pthread.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <unistd.h>
#include <sys/dispatch.h>
#include <sys/iomgr.h>
#include <sys/neutrino.h>
#include <sys/select.h>
#include <sys/stat.h>
#include <sys/wait.h>


static char path[64];
static const char *server;
static long long t_kill; /* CLOCK_MONOTONIC ns of the kill, or 0 before it */

static long long now_ns(void) {
	struct timespec t;
	clock_gettime(CLOCK_MONOTONIC, &t);
	return (long long)t.tv_sec * 1000000000LL + t.tv_nsec;
}

/* since_kill formats the time since the kill, "+N ms", or "before the kill". */
static const char *since_kill(char *b, size_t n, long long t) {
	if (t_kill == 0 || t < t_kill)
		snprintf(b, n, "before the kill");
	else
		snprintf(b, n, "+%lld ms after the kill", (t - t_kill) / 1000000);
	return b;
}

static const char *ename(int e) {
	static char b[48];
	switch (e) {
	case 0: return "no error";
	case EBADF: return "EBADF";
	case ESRCH: return "ESRCH";
	case EINTR: return "EINTR";
	case EAGAIN: return "EAGAIN";
	case ETIMEDOUT: return "ETIMEDOUT";
	case EBUSY: return "EBUSY";
	case EINVAL: return "EINVAL";
	case ENOENT: return "ENOENT";
	case EIO: return "EIO";
	case ENOSYS: return "ENOSYS";
	case EPIPE: return "EPIPE";
	case ECONNRESET: return "ECONNRESET";
	case ENXIO: return "ENXIO";
	case EPERM: return "EPERM";
	}
	snprintf(b, sizeof b, "errno %d (%s)", e, strerror(e));
	return b;
}

static void msleep(int ms) {
	struct timespec t = { ms / 1000, (long)(ms % 1000) * 1000000 };
	while (nanosleep(&t, &t) == -1 && errno == EINTR)
		;
}

/* start_server starts SERVER PATH and waits until PATH exists. */
static pid_t start_server(void) {
	t_kill = 0;
	snprintf(path, sizeof path, "/dev/nto2-sdeath-%d", getpid());
	pid_t pid = fork();
	if (pid == 0) {
		execl(server, server, path, (char *)NULL);
		_exit(127);
	}
	for (int i = 0; i < 1000; i++) {
		struct stat st;
		if (stat(path, &st) == 0)
			return pid;
		msleep(10);
	}
	printf("FAIL: %s did not appear\n", path);
	kill(pid, SIGKILL);
	waitpid(pid, NULL, 0);
	exit(1);
}

static void kill_server(pid_t pid) {
	int status;
	t_kill = now_ns();
	kill(pid, SIGKILL);
	waitpid(pid, &status, 0);
	printf("  server pid %d killed with SIGKILL (%s), reaped %lld ms later\n", pid,
		WIFSIGNALED(status) && WTERMSIG(status) == SIGKILL ? "it died of SIGKILL" : "unexpected status",
		(now_ns() - t_kill) / 1000000);
}

static int open_path(int flags) {
	int fd = open(path, flags);
	if (fd == -1) {
		printf("FAIL: open %s: %s\n", path, ename(errno));
		exit(1);
	}
	return fd;
}

/* A waiter is a thread that makes one blocking call. */
struct waiter {
	const char *what;
	int fd;
	pthread_t t;
	volatile int done;
	long long t_done;
	long r;
	int e;
	char extra[256]; /* what the waiter found after the call */
};

/* wait_all gives the waiters max_ms after the kill, then reports. */
static void wait_all(struct waiter **w, int n, int max_ms) {
	for (;;) {
		int left = 0;
		for (int i = 0; i < n; i++)
			left += !w[i]->done;
		if (left == 0 || now_ns() - t_kill > (long long)max_ms * 1000000)
			break;
		msleep(5);
	}
	for (int i = 0; i < n; i++) {
		char b[64];
		if (!w[i]->done)
			printf("  %s: still blocked %d ms after the kill\n", w[i]->what, max_ms);
		else
			printf("  %s: returned %ld, %s, %s%s%s\n", w[i]->what, w[i]->r, ename(w[i]->r < 0 ? w[i]->e : 0),
				since_kill(b, sizeof b, w[i]->t_done), w[i]->extra[0] ? "; " : "", w[i]->extra);
	}
}

/* after reports what read, fcntl and close of a descriptor give now. */
static void after(const char *what, int fd) {
	char buf[16];
	long long t0 = now_ns();
	long r = read(fd, buf, sizeof buf);
	int e = errno;
	int fl = fcntl(fd, F_GETFD);
	int fe = errno;
	struct _server_info si;
	int ci = ConnectServerInfo(0, fd, &si);
	int ce = errno;
	char cis[128];
	if (ci == -1)
		snprintf(cis, sizeof cis, "-1 %s", ename(ce));
	else
		snprintf(cis, sizeof cis, "%d (server pid %d, flags %#x%s)", ci, si.pid, si.flags,
			si.flags & _NTO_COF_DEAD ? ", _NTO_COF_DEAD" : "");
	int c = close(fd);
	int clE = errno;
	int fl2 = fcntl(fd, F_GETFD);
	int fe2 = errno;
	int ci2 = ConnectServerInfo(0, fd, &si);
	int c2 = close(fd);
	int c2E = errno;
	printf("  %s afterwards: read %ld %s (in %lld ms); fcntl(F_GETFD) %d %s; ConnectServerInfo(coid %d) %s; close %d %s; "
		"then fcntl(F_GETFD) %d %s, ConnectServerInfo(coid %d) %s; close again %d %s\n",
		what, r, ename(r < 0 ? e : 0), (now_ns() - t0) / 1000000, fl, ename(fl < 0 ? fe : 0), fd, cis, c,
		ename(c < 0 ? clE : 0), fl2, ename(fl2 < 0 ? fe2 : 0), fd,
		ci2 == fd ? "finds it" : ci2 == -1 ? "finds none" : "finds only a higher coid", c2, ename(c2 < 0 ? c2E : 0));
}

static const char *revents(short r) {
	static char b[96];
	snprintf(b, sizeof b, "%#x (%s%s%s%s%s)", r, r & POLLIN ? "POLLIN " : "", r & POLLERR ? "POLLERR " : "",
		r & POLLHUP ? "POLLHUP " : "", r & POLLNVAL ? "POLLNVAL " : "", r & POLLRDNORM ? "POLLRDNORM" : "");
	return b;
}

/* ---- read ---------------------------------------------------------------- */

static void *do_read(void *arg) {
	struct waiter *w = arg;
	char buf[16];
	w->r = read(w->fd, buf, sizeof buf);
	w->e = errno;
	w->t_done = now_ns();
	w->done = 1;
	return NULL;
}

static void point_read(void) {
	printf("\n# read: a thread blocked in read() when the server dies (server %s)\n", server);
	pid_t pid = start_server();
	struct waiter w = { .what = "read()", .fd = open_path(O_RDONLY) };
	pthread_create(&w.t, NULL, do_read, &w);
	msleep(1000);
	printf("  read() %s 1 s after it started\n", w.done ? "had RETURNED" : "is blocked");
	kill_server(pid);
	struct waiter *ws[] = { &w };
	wait_all(ws, 1, 10000);
	if (w.done)
		after("the descriptor", w.fd);
}

/* ---- poll and select ------------------------------------------------------ */

static void *do_poll(void *arg) {
	struct waiter *w = arg;
	struct pollfd p = { .fd = w->fd, .events = POLLIN };
	w->r = poll(&p, 1, -1);
	w->e = errno;
	w->t_done = now_ns();
	char buf[16];
	long r = read(w->fd, buf, sizeof buf);
	int e = errno;
	snprintf(w->extra, sizeof w->extra, "revents %s, then read() %ld %s", revents(p.revents), r, ename(r < 0 ? e : 0));
	w->done = 1;
	return NULL;
}

/* do_poll_timeout polls with a 4 s timeout, then polls again without
 * waiting, then reads. */
static void *do_poll_timeout(void *arg) {
	struct waiter *w = arg;
	struct pollfd p = { .fd = w->fd, .events = POLLIN };
	w->r = poll(&p, 1, 4000);
	w->e = errno;
	w->t_done = now_ns();
	char r1[96];
	snprintf(r1, sizeof r1, "%s", revents(p.revents));
	p.revents = 0;
	int r2 = poll(&p, 1, 0);
	int e2 = errno;
	char buf[16];
	long r = read(w->fd, buf, sizeof buf);
	int e = errno;
	snprintf(w->extra, sizeof w->extra, "revents %s; then poll(POLLIN, 0) %d %s revents %s; then read() %ld %s", r1, r2,
		ename(r2 < 0 ? e2 : 0), revents(p.revents), r, ename(r < 0 ? e : 0));
	w->done = 1;
	return NULL;
}

static void *do_select(void *arg) {
	struct waiter *w = arg;
	fd_set rfds;
	FD_ZERO(&rfds);
	FD_SET(w->fd, &rfds);
	w->r = select(w->fd + 1, &rfds, NULL, NULL, NULL);
	w->e = errno;
	w->t_done = now_ns();
	char buf[16];
	long r = read(w->fd, buf, sizeof buf);
	int e = errno;
	snprintf(w->extra, sizeof w->extra, "descriptor %s in readfds, then read() %ld %s",
		w->r > 0 && FD_ISSET(w->fd, &rfds) ? "set" : "not set", r, ename(r < 0 ? e : 0));
	w->done = 1;
	return NULL;
}

static void point_pollselect(void) {
	printf("\n# pollselect: a thread in poll() and one in select(), each on its own descriptor, when the server dies (server %s)\n", server);
	pid_t pid = start_server();
	struct waiter p = { .what = "poll(POLLIN, -1)", .fd = open_path(O_RDONLY) };
	struct waiter s = { .what = "select(readfds, NULL timeout)", .fd = open_path(O_RDONLY) };
	struct waiter t = { .what = "poll(POLLIN, 4000 ms), started with the others", .fd = open_path(O_RDONLY) };
	pthread_create(&p.t, NULL, do_poll, &p);
	pthread_create(&s.t, NULL, do_select, &s);
	pthread_create(&t.t, NULL, do_poll_timeout, &t);
	msleep(1000);
	printf("  1 s after they started: poll(-1) %s, select() %s, poll(4000) %s\n", p.done ? "had RETURNED" : "is blocked",
		s.done ? "had RETURNED" : "is blocked", t.done ? "had RETURNED" : "is blocked");
	kill_server(pid);
	struct waiter *ws[] = { &p, &s, &t };
	wait_all(ws, 3, 20000);
}

/* ---- ionotify --------------------------------------------------------------- */

/* receive_pulses prints every pulse that arrives on chid until none has
 * arrived for ms milliseconds. It returns how many arrived. */
static int receive_pulses(const char *where, int chid, int ms) {
	int n = 0;
	for (;;) {
		struct _pulse p;
		uint64_t ns = (uint64_t)ms * 1000000;
		TimerTimeout(CLOCK_MONOTONIC, _NTO_TIMEOUT_RECEIVE, NULL, &ns, NULL);
		int r = MsgReceivePulse(chid, &p, sizeof p, NULL);
		if (r == -1) {
			if (errno == EINTR)
				continue;
			if (errno != ETIMEDOUT)
				printf("  %s: MsgReceivePulse: %s\n", where, ename(errno));
			break;
		}
		char b[64];
		printf("  %s: pulse code %d%s value %#lx (sival_int %d) scoid %#x, %s\n", where, p.code,
			p.code == _PULSE_CODE_COIDDEATH ? " (_PULSE_CODE_COIDDEATH)" : "", (long)p.value.sival_long, p.value.sival_int,
			p.scoid, since_kill(b, sizeof b, now_ns()));
		n++;
	}
	printf("  %s: %d pulse(s); none in the last %d ms\n", where, n, ms);
	return n;
}

static const char *nres(int r, int e) {
	static char b[96];
	if (r == -1)
		snprintf(b, sizeof b, "-1 %s", ename(e));
	else
		snprintf(b, sizeof b, "%#x (%s%s)", r, r & _NOTIFY_COND_INPUT ? "INPUT " : "", r & _NOTIFY_COND_OUTPUT ? "OUTPUT" : "");
	return b;
}

static void point_ionotify(void) {
	printf("\n# ionotify: an armed _NOTIFY_ACTION_POLLARM when the server dies (server %s)\n", server);
	pid_t pid = start_server();
	int chid = ChannelCreate(_NTO_CHF_PRIVATE);
	int coid = ConnectAttach(0, 0, chid, _NTO_SIDE_CHANNEL, 0);
	int fd = open_path(O_RDWR), wfd = open_path(O_RDWR);
	struct sigevent ev;
	SIGEV_PULSE_INIT(&ev, coid, SIGEV_PULSE_PRIO_INHERIT, _PULSE_CODE_MINAVAIL, 0);
	ev.sigev_notify |= SIGEV_FLAG_UPDATEABLE;
	int r = MsgRegisterEvent(&ev, _NTO_REGEVENT_ALLOW_ANY_SERVER);
	printf("  MsgRegisterEvent(any server, updateable): %s\n", r == -1 ? ename(errno) : "ok");
	ev.sigev_value.sival_long = 0x1111;
	r = ionotify(fd, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &ev);
	printf("  control: ionotify(POLLARM, INPUT, value 0x1111) -> %s\n", nres(r, errno));
	if (write(wfd, "a", 1) != 1)
		printf("  control: write: %s\n", ename(errno));
	receive_pulses("control, after a write through the second descriptor", chid, 1000);
	char buf[16];
	long n = read(fd, buf, sizeof buf);
	printf("  control: read() %ld %s\n", n, ename(n < 0 ? errno : 0));
	ev.sigev_value.sival_long = 0x2222;
	r = ionotify(fd, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &ev);
	printf("  ionotify(POLLARM, INPUT, value 0x2222) -> %s\n", nres(r, errno));
	msleep(500);
	kill_server(pid);
	receive_pulses("after the kill", chid, 5000);
	r = ionotify(fd, _NOTIFY_ACTION_POLL, _NOTIFY_COND_INPUT, NULL);
	printf("  ionotify(POLL, INPUT) afterwards -> %s\n", nres(r, errno));
	ev.sigev_value.sival_long = 0x3333;
	r = ionotify(fd, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &ev);
	printf("  ionotify(POLLARM, INPUT) afterwards -> %s\n", nres(r, errno));
	after("the armed descriptor", fd);
	close(wfd);
	ConnectDetach(coid);
	ChannelDestroy(chid);
}

/* ---- coid ----------------------------------------------------------------- */

static void point_coid(void) {
	printf("\n# coid: _NTO_CHF_COID_DISCONNECT when the server dies (server %s)\n", server);
	pid_t pid = start_server();
	int chid = ChannelCreate(_NTO_CHF_COID_DISCONNECT | _NTO_CHF_PRIVATE);
	int e1 = errno;
	int chid2 = ChannelCreate(_NTO_CHF_COID_DISCONNECT | _NTO_CHF_PRIVATE);
	int e2 = errno;
	int chid3 = ChannelCreate(_NTO_CHF_PRIVATE);
	printf("  ChannelCreate(_NTO_CHF_COID_DISCONNECT) -> %d %s; a second one in the same process -> %d %s; a plain one -> %d\n",
		chid, ename(chid == -1 ? e1 : 0), chid2, ename(chid2 == -1 ? e2 : 0), chid3);
	int f1 = open_path(O_RDONLY), f2 = open_path(O_RDONLY), f3 = dup(f1);
	struct _server_info si;
	if (ConnectServerInfo(0, f1, &si) != f1) {
		printf("FAIL: ConnectServerInfo: %s\n", ename(errno));
		exit(1);
	}
	int side = ConnectAttach(si.nd, si.pid, si.chid, _NTO_SIDE_CHANNEL, 0);
	printf("  connections to the server (pid %d, chid %d): open %#x, open %#x, dup %#x, side channel %#x\n", si.pid, si.chid,
		f1, f2, f3, side);
	msleep(200);
	kill_server(pid);
	int n = receive_pulses("first COID_DISCONNECT channel", chid, 3000);
	if (chid2 != -1)
		n += receive_pulses("second COID_DISCONNECT channel", chid2, 1000);
	receive_pulses("plain channel", chid3, 500);
	printf("  %d pulse(s) for 4 connections\n", n);
	after("open 1", f1);
	after("open 2", f2);
	after("dup", f3);
	int sp = MsgSendPulse(side, -1, _PULSE_CODE_MINAVAIL, 0);
	int spE = errno;
	int cd = ConnectDetach(side);
	int cdE = errno;
	int cd2 = ConnectDetach(side);
	int cd2E = errno;
	printf("  side channel afterwards: MsgSendPulse %d %s; ConnectDetach %d %s; ConnectDetach again %d %s\n", sp,
		ename(sp == -1 ? spE : 0), cd, ename(cd == -1 ? cdE : 0), cd2, ename(cd2 == -1 ? cd2E : 0));
	ChannelDestroy(chid);
	if (chid2 != -1)
		ChannelDestroy(chid2);
	ChannelDestroy(chid3);
}

/* ---- nameattach ----------------------------------------------------------- */

static void point_nameattach(void) {
	printf("\n# nameattach: the channel of name_attach when the server dies (server %s)\n", server);
	pid_t pid = start_server();
	char name[64];
	snprintf(name, sizeof name, "nto2-sdeath-na-%d", getpid());
	name_attach_t *na = name_attach(NULL, name, 0);
	if (na == NULL) {
		printf("FAIL: name_attach: %s\n", ename(errno));
		exit(1);
	}
	int chid = ChannelCreate(_NTO_CHF_COID_DISCONNECT | _NTO_CHF_PRIVATE);
	int e = errno;
	printf("  name_attach chid %d; then ChannelCreate(_NTO_CHF_COID_DISCONNECT) -> %d %s\n", na->chid, chid,
		ename(chid == -1 ? e : 0));
	int f1 = open_path(O_RDONLY);
	msleep(200);
	kill_server(pid);
	/* the name_attach channel also receives messages, but only pulses are taken here */
	receive_pulses("name_attach channel", na->chid, 3000);
	if (chid != -1)
		receive_pulses("COID_DISCONNECT channel made after it", chid, 1000);
	after("open", f1);
	if (chid != -1)
		ChannelDestroy(chid);
	name_detach(na, 0);
}

int main(int argc, char **argv) {
	setvbuf(stdout, NULL, _IOLBF, 0);
	if (argc != 3) {
		fprintf(stderr, "usage: cclient read|pollselect|ionotify|coid|nameattach|all SERVER\n");
		return 2;
	}
	server = argv[2];
	const char *p = argv[1];
	int all = strcmp(p, "all") == 0;
	if (all || strcmp(p, "read") == 0)
		point_read();
	if (all || strcmp(p, "pollselect") == 0)
		point_pollselect();
	if (all || strcmp(p, "ionotify") == 0)
		point_ionotify();
	if (all || strcmp(p, "coid") == 0)
		point_coid();
	if (all || strcmp(p, "nameattach") == 0)
		point_nameattach();
	return 0;
}
