/*
 * Copyright 2026 The qnx8-go Authors. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 *
 * What clients send to a resource manager that supports I/O notification,
 * and what the C resource-manager framework stores and answers. Package
 * resmgr (qnx/neutrino/resmgr, notify_qnx.go) implements notification
 * against what this program shows. The client side of QNX's own servers
 * is in qnx/tests/facts/ionotify.c and ionotify2.c. This program looks at
 * the server side.
 *
 * The C server is a queue of bytes served with the framework as a C
 * resource manager normally does it:
 *
 *   - io_notify calls iofunc_notify with the conditions met now. Output
 *     is always met, and input is met when the queue holds data.
 *   - io_write appends and calls iofunc_notify_trigger.
 *   - io_read takes from the queue. When the queue is empty, it answers
 *     EAGAIN to a non-blocking open.
 *   - io_close_ocb calls iofunc_notify_remove.
 *
 * Every message is logged as it is received, with the fields of
 * _IO_NOTIFY. Every trigger logs the framework's lists of armed events
 * (iofunc_notify_event_t).
 *
 * Usage: notifyfacts [GOCLIENT]
 *
 * GOCLIENT, if given, is a program run as a client after the C clients.
 * It shows what the Go runtime's poller sends. scripts/neutrino-check.sh
 * gives the resmgr test binary. Its TestNotifyFactsClient opens the path
 * with package os and reads with a deadline that expires. It then reads
 * again while data is written.
 *
 * Run as root, because resmgr_attach needs it.
 *
 * Build: qcc -Wall -Wextra -o notifyfacts notifyfacts.c
 */
#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <pthread.h>
#include <stdarg.h>
#include <stddef.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <unistd.h>
#include <devctl.h>
#include <sys/dcmd_all.h>
#include <sys/dispatch.h>
#include <sys/iofunc.h>
#include <sys/iomsg.h>
#include <sys/neutrino.h>
#include <sys/select.h>
#include <sys/stat.h>
#include <sys/wait.h>

static iofunc_attr_t attr;
static iofunc_notify_t notify[3];
static resmgr_connect_funcs_t cfuncs;
static resmgr_io_funcs_t iofuncs, iodefault;
static dispatch_t *dpp;
static pthread_mutex_t mu = PTHREAD_MUTEX_INITIALIZER; /* the log and the queue */
static char queue[4096];
static size_t qlen;
static char path[64];

static void logf_(const char *fmt, ...) __attribute__((format(printf, 1, 2)));
static void logf_(const char *fmt, ...) {
	va_list ap;
	va_start(ap, fmt);
	vprintf(fmt, ap);
	va_end(ap);
	fflush(stdout);
}

static const char *action(int a) {
	static const char *n[] = { "TRANARM", "CONDARM", "POLL", "POLLARM", "EDGEARM" };
	return (a & _NOTIFY_ACTION_MASK) < 5 ? n[a & _NOTIFY_ACTION_MASK] : "?";
}

static void conds(char *b, size_t n, unsigned f) {
	snprintf(b, n, "%#x (%s%s%s%s)", f, f & _NOTIFY_COND_INPUT ? "INPUT " : "", f & _NOTIFY_COND_OUTPUT ? "OUTPUT " : "",
		f & _NOTIFY_COND_OBAND ? "OBAND " : "", f & _NOTIFY_COND_EXTEN ? "EXTEN" : "");
}

static void event(char *b, size_t n, const struct sigevent *e) {
	snprintf(b, n, "notify %#x (type %d%s%s%s) coid/handle %#x value %#lx code %d priority %d", e->sigev_notify, SIGEV_GET_TYPE(e),
		e->sigev_notify & SIGEV_FLAG_HANDLE ? ", HANDLE" : "", e->sigev_notify & SIGEV_FLAG_UPDATEABLE ? ", UPDATEABLE" : "",
		e->sigev_notify & SIGEV_FLAG_CODE_UPDATEABLE ? ", CODE_UPDATEABLE" : "", e->sigev_coid, e->sigev_value.sival_long,
		e->sigev_code, e->sigev_priority);
}

/* logrx logs a received message. */
static void logrx(resmgr_context_t *ctp) {
	const char *m = (const char *)ctp->msg;
	if (ctp->rcvid == 0) {
		logf_("  rx pulse code %d\n", ((const struct _pulse *)m)->code);
		return;
	}
	unsigned t = *(const uint16_t *)m;
	char c[96], e[256];
	switch (t) {
	case _IO_CONNECT: {
		const struct _io_connect *x = (const void *)m;
		logf_("  rx connect subtype %d ioflag %#x (rcvid %#lx)\n", x->subtype, x->ioflag, (long)ctp->rcvid);
		break;
	}
	case _IO_NOTIFY: {
		const struct _io_notify *x = (const void *)m;
		conds(c, sizeof c, (unsigned)x->flags);
		event(e, sizeof e, &x->event);
		logf_("  rx notify %s flags %s; event %s; mgr %d %d; flags_extra_mask %#x flags_exten %#x nfds %d fd_first %d nfds_ready %d timo %lld; msglen %zd, reply buffer %zd (rcvid %#lx, scoid %#x, coid %#x)\n",
			action(x->action), c, e, x->mgr[0], x->mgr[1], x->flags_extra_mask, x->flags_exten, x->nfds, x->fd_first,
			x->nfds_ready, (long long)x->timo, (ssize_t)ctp->info.msglen, (ssize_t)ctp->info.dstmsglen, (long)ctp->rcvid,
			ctp->info.scoid, ctp->info.coid);
		break;
	}
	case _IO_DEVCTL: {
		const struct _io_devctl *x = (const void *)m;
		int data = 0;
		if (ctp->info.msglen >= (ssize_t)(sizeof *x + sizeof data))
			memcpy(&data, m + sizeof *x, sizeof data);
		logf_("  rx devctl dcmd %#x (%s) nbytes %u data %#x; msglen %zd, reply buffer %zd\n", (unsigned)x->dcmd,
			x->dcmd == DCMD_ALL_GETFLAGS ? "DCMD_ALL_GETFLAGS" : x->dcmd == DCMD_ALL_SETFLAGS ? "DCMD_ALL_SETFLAGS" : "other",
			x->nbytes, (unsigned)data, (ssize_t)ctp->info.msglen, (ssize_t)ctp->info.dstmsglen);
		break;
	}
	case _IO_READ:
	case _IO_WRITE: {
		const struct _io_read *x = (const void *)m;
		logf_("  rx %s nbytes %u xtype %u\n", t == _IO_READ ? "read" : "write", x->nbytes, x->xtype);
		break;
	}
	case _IO_CLOSE:
		logf_("  rx close\n");
		break;
	default:
		logf_("  rx message type %#x\n", t);
	}
}

/* lists logs the framework's lists of armed events. */
static void lists(const char *when) {
	static const char *name[] = { "input", "output", "oband" };
	for (int i = 0; i < 3; i++) {
		int k = 0;
		for (iofunc_notify_event_t *e = notify[i].list; e; e = e->next, k++) {
			char ev[256];
			event(ev, sizeof ev, &e->event);
			logf_("     %s: %s list: rcvid %#lx scoid %#x coid %#x cnt %d flags %#x; event %s\n", when, name[i], (long)e->rcvid,
				e->scoid, e->coid, e->cnt, e->flags, ev);
		}
		if (k == 0)
			logf_("     %s: %s list empty (cnt %d)\n", when, name[i], notify[i].cnt);
	}
}

static int io_notify(resmgr_context_t *ctp, io_notify_t *msg, RESMGR_OCB_T *ocb) {
	(void)ocb;
	int trig = _NOTIFY_COND_OUTPUT;
	pthread_mutex_lock(&mu);
	if (qlen > 0)
		trig |= _NOTIFY_COND_INPUT;
	pthread_mutex_unlock(&mu);
	int armed = -1;
	int r = iofunc_notify(ctp, msg, notify, trig, NULL, &armed);
	char c[96];
	conds(c, sizeof c, msg->o.flags);
	logf_("     iofunc_notify(conditions met %#x) -> %d (%s), armed %d, reply flags %s\n", trig, r,
		r == EOK ? "EOK" : r > 0 ? strerror(r) : "reply parts", armed, c);
	lists("after the notify");
	return r;
}

static int io_write(resmgr_context_t *ctp, io_write_t *msg, RESMGR_OCB_T *ocb) {
	int nonblock, r;
	if ((r = iofunc_write_verify(ctp, msg, ocb, &nonblock)) != EOK)
		return r;
	size_t n = msg->i.nbytes;
	pthread_mutex_lock(&mu);
	int tran = qlen == 0; /* data into an empty queue is a transition (TRANARM) */
	if (n > sizeof queue - qlen)
		n = sizeof queue - qlen;
	resmgr_msgread(ctp, queue + qlen, n, sizeof msg->i);
	qlen += n;
	size_t len = qlen;
	pthread_mutex_unlock(&mu);
	_IO_SET_WRITE_NBYTES(ctp, n);
	logf_("     write: %zu bytes queued, %zu in the queue\n", n, len);
	if (IOFUNC_NOTIFY_INPUT_CHECK(notify, (int)len, tran)) {
		lists("before the trigger");
		iofunc_notify_trigger(notify, (int)len, IOFUNC_NOTIFY_INPUT);
		lists("after iofunc_notify_trigger(input)");
	}
	return EOK;
}

static int io_read(resmgr_context_t *ctp, io_read_t *msg, RESMGR_OCB_T *ocb) {
	int nonblock, r;
	if ((r = iofunc_read_verify(ctp, msg, ocb, &nonblock)) != EOK)
		return r;
	pthread_mutex_lock(&mu);
	size_t n = qlen < msg->i.nbytes ? qlen : msg->i.nbytes;
	char out[sizeof queue];
	memcpy(out, queue, n);
	memmove(queue, queue + n, qlen - n);
	qlen -= n;
	pthread_mutex_unlock(&mu);
	if (n == 0) {
		/* This server does not block readers. An empty queue is EAGAIN for
		 * a non-blocking open, and the end of the data otherwise. */
		logf_("     read: queue empty, %s\n", nonblock ? "non-blocking open: EAGAIN" : "end of data");
		if (nonblock)
			return EAGAIN;
	} else
		logf_("     read: %zu bytes\n", n);
	MsgReply(ctp->rcvid, (long)n, out, n);
	return _RESMGR_NOREPLY;
}

static int io_devctl(resmgr_context_t *ctp, io_devctl_t *msg, RESMGR_OCB_T *ocb) {
	iofunc_ocb_t *o = ocb;
	unsigned before = o->ioflag;
	int r = iodefault.devctl(ctp, msg, ocb);
	char rep[96] = "";
	if (r == _RESMGR_NPARTS(1)) {
		/* the reply the framework sends is the first part of ctp->iov */
		const struct _io_devctl_reply *x = GETIOVBASE(&ctp->iov[0]);
		size_t len = GETIOVLEN(&ctp->iov[0]);
		int data = 0;
		if (len >= sizeof *x + sizeof data)
			memcpy(&data, (const char *)x + sizeof *x, sizeof data);
		snprintf(rep, sizeof rep, "; reply %zu bytes: ret_val %d nbytes %u data %#x", len, x->ret_val, x->nbytes, (unsigned)data);
	}
	logf_("     iofunc_devctl_default -> %d (%s); ocb ioflag %#x -> %#x%s\n", r,
		r == EOK ? "EOK, no data" : r > 0 ? strerror(r) : "reply parts", before, o->ioflag, rep);
	return r;
}

static int io_close_ocb(resmgr_context_t *ctp, void *reserved, RESMGR_OCB_T *ocb) {
	lists("close_ocb, before iofunc_notify_remove");
	iofunc_notify_remove(ctp, notify);
	lists("after iofunc_notify_remove");
	return iodefault.close_ocb(ctp, reserved, ocb);
}

static void *serve(void *arg) {
	(void)arg;
	dispatch_context_t *ctp = dispatch_context_alloc(dpp);
	for (;;) {
		dispatch_context_t *c = dispatch_block(ctp);
		if (c == NULL) {
			if (errno == EINTR)
				continue;
			break;
		}
		ctp = c;
		logrx(&ctp->resmgr_context);
		if (ctp->resmgr_context.rcvid == 0 && ((struct _pulse *)ctp->resmgr_context.msg)->code == _PULSE_CODE_DISCONNECT)
			lists("disconnect pulse, before the framework");
		dispatch_handler(ctp);
		if (ctp->resmgr_context.rcvid == 0 && ((struct _pulse *)ctp->resmgr_context.msg)->code == _PULSE_CODE_DISCONNECT)
			lists("after the framework handled the disconnect");
	}
	return NULL;
}

/* ---- the clients -------------------------------------------------------- */

static int chid, self; /* the clients' pulse channel and a connection to it */
static struct sigevent ev;

static long ms_since(const struct timespec *t0) {
	struct timespec t1;
	clock_gettime(CLOCK_MONOTONIC, &t1);
	return (t1.tv_sec - t0->tv_sec) * 1000 + (t1.tv_nsec - t0->tv_nsec) / 1000000;
}

static void msleep(int ms) {
	struct timespec ts = { ms / 1000, (ms % 1000) * 1000000L };
	while (nanosleep(&ts, &ts) == -1 && errno == EINTR)
		;
}

/* pulses prints the pulses that arrive within ms. */
static void pulses(const char *what, int ms) {
	char b[512] = "";
	for (;;) {
		struct _pulse p;
		uint64_t t = (uint64_t)ms * 1000000u;
		TimerTimeout(CLOCK_MONOTONIC, _NTO_TIMEOUT_RECEIVE, NULL, &t, NULL);
		if (MsgReceivePulse(chid, &p, sizeof p, NULL) == -1)
			break;
		size_t l = strlen(b);
		snprintf(b + l, sizeof b - l, " code %d value %#lx;", p.code, p.value.sival_long);
	}
	logf_("  %s: pulses received:%s\n", what, b[0] ? b : " none");
}

static void put(const char *s) {
	int fd = open(path, O_WRONLY);
	write(fd, s, strlen(s));
	close(fd);
}

static void drain(void) {
	pthread_mutex_lock(&mu);
	qlen = 0;
	pthread_mutex_unlock(&mu);
}

static void *put_later(void *arg) {
	msleep(*(int *)arg);
	logf_("  (a writer adds data)\n");
	put("late\n");
	return NULL;
}

static void step(const char *s) {
	logf_("\n== %s\n", s);
}

static void arm(int fd, int act, int flags, long value, const char *what) {
	struct sigevent e = ev;
	e.sigev_value.sival_long = value;
	int r = ionotify(fd, act, flags, &e);
	char c[96];
	conds(c, sizeof c, r == -1 ? 0 : (unsigned)r);
	logf_("  ionotify(%s, %s) -> %s%s\n", action(act), what, r == -1 ? strerror(errno) : "", r == -1 ? "" : c);
}

static void clients(const char *goclient) {
	chid = ChannelCreate(0);
	self = ConnectAttach(0, 0, chid, _NTO_SIDE_CHANNEL, 0);
	SIGEV_PULSE_INIT(&ev, self, SIGEV_PULSE_PRIO_INHERIT, 3, 0);
	ev.sigev_notify |= SIGEV_FLAG_UPDATEABLE;
	MsgRegisterEvent(&ev, _NTO_REGEVENT_ALLOW_ANY_SERVER); /* as the Go runtime does */
	char ev_s[256];
	event(ev_s, sizeof ev_s, &ev);
	logf_("# the clients' event, registered for any server: %s\n", ev_s);

	step("open, fcntl(F_GETFL), fcntl(F_SETFL, O_NONBLOCK), fcntl(F_GETFL), read() of an empty queue");
	int fd = open(path, O_RDWR);
	int f1 = fcntl(fd, F_GETFL);
	int s = fcntl(fd, F_SETFL, f1 | O_NONBLOCK);
	int f2 = fcntl(fd, F_GETFL);
	char b[64];
	ssize_t n = read(fd, b, sizeof b);
	int e = errno;
	logf_("  F_GETFL %#x; F_SETFL -> %d; F_GETFL %#x (O_NONBLOCK %#x, O_RDWR %#x); read -> %zd (%s)\n", f1, s, f2, O_NONBLOCK, O_RDWR, n,
		n == -1 ? strerror(e) : "data");
	close(fd);

	step("poll(POLLIN, 300 ms) with nothing to read");
	fd = open(path, O_RDONLY);
	struct pollfd p = { fd, POLLIN, 0 };
	struct timespec t0;
	clock_gettime(CLOCK_MONOTONIC, &t0);
	int r = poll(&p, 1, 300);
	logf_("  poll -> %d, revents %#x, after %ld ms\n", r, p.revents, ms_since(&t0));
	step("poll(POLLIN, 1 s), data written after 200 ms");
	int late = 200;
	pthread_t w;
	pthread_create(&w, NULL, put_later, &late);
	clock_gettime(CLOCK_MONOTONIC, &t0);
	r = poll(&p, 1, 1000);
	logf_("  poll -> %d, revents %#x, after %ld ms\n", r, p.revents, ms_since(&t0));
	pthread_join(w, NULL);
	step("poll(POLLIN|POLLOUT, 0) with data there");
	p.events = POLLIN | POLLOUT;
	r = poll(&p, 1, 0);
	logf_("  poll -> %d, revents %#x\n", r, p.revents);
	drain();
	step("select(read, 300 ms) with nothing to read, then select(read, 1 s), data written after 200 ms");
	fd_set rs;
	FD_ZERO(&rs);
	FD_SET(fd, &rs);
	struct timeval tv = { 0, 300000 };
	clock_gettime(CLOCK_MONOTONIC, &t0);
	r = select(fd + 1, &rs, NULL, NULL, &tv);
	logf_("  select -> %d after %ld ms\n", r, ms_since(&t0));
	pthread_create(&w, NULL, put_later, &late);
	FD_ZERO(&rs);
	FD_SET(fd, &rs);
	tv.tv_sec = 1;
	tv.tv_usec = 0;
	clock_gettime(CLOCK_MONOTONIC, &t0);
	r = select(fd + 1, &rs, NULL, NULL, &tv);
	logf_("  select -> %d, readable %d, after %ld ms\n", r, FD_ISSET(fd, &rs), ms_since(&t0));
	pthread_join(w, NULL);
	drain();

	step("ionotify actions with the registered updateable event");
	arm(fd, _NOTIFY_ACTION_POLL, _NOTIFY_COND_INPUT | _NOTIFY_COND_OUTPUT, 0x10, "INPUT|OUTPUT, nothing to read");
	arm(fd, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, 0x11, "INPUT, nothing to read");
	put("a\n");
	pulses("after a write", 100);
	put("b\n");
	pulses("after a second write", 100);
	arm(fd, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, 0x12, "INPUT, data there");
	pulses("after the arm", 100);
	drain();
	arm(fd, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, 0x13, "INPUT, nothing to read");
	arm(fd, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, 0x14, "INPUT again, a new value");
	put("c\n");
	pulses("after a write", 100);
	drain();
	arm(fd, _NOTIFY_ACTION_CONDARM, _NOTIFY_COND_INPUT, 0x15, "INPUT, nothing to read");
	put("d\n");
	pulses("after a write", 100);
	arm(fd, _NOTIFY_ACTION_CONDARM, _NOTIFY_COND_INPUT, 0x16, "INPUT, data there");
	drain();
	arm(fd, _NOTIFY_ACTION_TRANARM, _NOTIFY_COND_INPUT, 0x17, "INPUT, nothing to read");
	put("e\n");
	pulses("after a write", 100);
	arm(fd, _NOTIFY_ACTION_TRANARM, _NOTIFY_COND_INPUT, 0x18, "INPUT, data there");
	put("f\n");
	pulses("after another write", 100);
	drain();
	arm(fd, _NOTIFY_ACTION_EDGEARM, _NOTIFY_COND_INPUT, 0x19, "INPUT, nothing to read");
	put("g\n");
	pulses("after a write", 100);
	drain();
	arm(fd, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_OUTPUT, 0x1a, "OUTPUT, always met here");
	arm(fd, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT | _NOTIFY_COND_EXTEN, 0x1b, "INPUT|EXTEN");
	arm(fd, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, 0x1c, "INPUT, nothing to read");
	int r2 = ionotify(fd, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, NULL);
	logf_("  ionotify(POLLARM, INPUT, NULL event) -> %d\n", r2);
	put("h\n");
	pulses("after a write", 100);
	drain();

	step("two descriptors: an open and a dup of it, each armed");
	int d = dup(fd);
	int other = open(path, O_RDONLY);
	arm(fd, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, 0x20, "fd");
	arm(d, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, 0x21, "its dup");
	arm(other, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, 0x22, "a second open");
	put("i\n");
	pulses("after a write", 100);
	drain();

	step("close with an arm pending");
	arm(other, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, 0x23, "the second open");
	close(other);
	pulses("after the close", 100);
	put("j\n");
	pulses("after a write", 100);
	drain();
	arm(d, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, 0x24, "the dup");
	close(d);
	pulses("after closing the dup (fd still open)", 100);
	put("k\n");
	pulses("after a write", 100);
	drain();
	close(fd);

	step("a client process that ends with an arm pending");
	pid_t pid = fork();
	if (pid == 0) {
		int f = open(path, O_RDONLY);
		struct sigevent e2;
		int ch2 = ChannelCreate(0), co2 = ConnectAttach(0, 0, ch2, _NTO_SIDE_CHANNEL, 0);
		SIGEV_PULSE_INIT(&e2, co2, SIGEV_PULSE_PRIO_INHERIT, 3, 0x30);
		MsgRegisterEvent(&e2, f);
		ionotify(f, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &e2);
		_exit(0);
	}
	int status;
	waitpid(pid, &status, 0);
	msleep(100);
	put("l\n");
	msleep(100);
	drain();

	if (goclient) {
		step("the Go runtime's poller: package os opens the path, reads with a 300 ms deadline, then reads while data is written after 200 ms");
		char cmd[512];
		snprintf(cmd, sizeof cmd, "%s -test.run='^TestNotifyFactsClient$' -test.v -notifyfacts=%s 2>&1 | grep -v '^=== RUN'", goclient, path);
		pid = fork();
		if (pid == 0) {
			execl("/bin/sh", "sh", "-c", cmd, (char *)NULL);
			_exit(127);
		}
		msleep(600);
		logf_("  (a writer adds data)\n");
		put("go\n");
		waitpid(pid, &status, 0);
		msleep(100);
		logf_("  the Go client exited with %d\n", WIFEXITED(status) ? WEXITSTATUS(status) : -1);
	}
}

int main(int argc, char **argv) {
	setvbuf(stdout, NULL, _IOLBF, 0);
	snprintf(path, sizeof path, "/dev/nto2-nfacts-%d", getpid());
	iofunc_attr_init(&attr, S_IFCHR | 0666, NULL, NULL);
	IOFUNC_NOTIFY_INIT(notify);
	iofunc_func_init(_RESMGR_CONNECT_NFUNCS, &cfuncs, _RESMGR_IO_NFUNCS, &iofuncs);
	iodefault = iofuncs;
	iofuncs.notify = io_notify;
	iofuncs.write = io_write;
	iofuncs.read = io_read;
	iofuncs.devctl = io_devctl;
	iofuncs.close_ocb = io_close_ocb;
	resmgr_attr_t ra;
	memset(&ra, 0, sizeof ra);
	ra.nparts_max = 1;
	ra.msg_max_size = 2048;
	if (!(dpp = dispatch_create()) ||
	    resmgr_attach(dpp, &ra, path, _FTYPE_ANY, _RESMGR_FLAG_SELF, &cfuncs, &iofuncs, &attr) == -1) {
		printf("resmgr_attach %s: %s\n", path, strerror(errno));
		return 1;
	}
	logf_("# a C framework server with notification at %s (character device)\n", path);
	pthread_t t;
	pthread_create(&t, NULL, serve, NULL);
	clients(argc > 1 ? argv[1] : NULL);
	return 0; /* the path goes with the process */
}
