/*
 * Copyright 2026 The qnx8-go Authors. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 *
 * Facts about devctl() and devctlv() on QNX 8.0 that Devctl, DevctlTimeout
 * and DevctlV of package neutrino rely on. Each section prints "fact NAME:
 * ok ..." with what it observed, or "fact NAME: FAIL ...", as facts.c
 * does. The exit status is 1 if any section failed.
 *
 *   return        devctl returns EOK or a positive error number. It
 *                 leaves errno alone, and dev_info too when it fails.
 *   enosys        a server's ENOSYS reaches the caller as ENOTTY. Other
 *                 error numbers arrive unchanged.
 *   reply-status  a reply with a status other than 0 makes devctl return
 *                 the negated status and leave dev_info alone. A negative
 *                 status cannot be told from an error.
 *   wire          the message a server receives for each direction, and
 *                 where dev_info comes from
 *   devctlv       the size in the message is the larger of the two
 *                 totals, and the parts go and come with a command
 *                 that has no direction bits
 *   timeout       a TimerTimeout armed before devctl applies to its message
 *   eintr         a signal ends devctl with EINTR after the server has
 *                 received the command, and the server's reply then fails
 *
 * devctlfacts calls FILE prints what devctl answers on FILE opened with
 * several flags, and on /dev/null and /proc/self/as. The test
 * TestDevctlQNX of package neutrino prints the same lines from Go and
 * compares them with these.
 *
 * Build: qcc -Wall -Wextra -o devctlfacts devctlfacts.c
 */
#include <devctl.h>
#include <errno.h>
#include <fcntl.h>
#include <pthread.h>
#include <signal.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <unistd.h>
#include <sys/dcmd_all.h>
#include <sys/dcmd_chr.h>
#include <sys/iomsg.h>
#include <sys/neutrino.h>
#include <sys/uio.h>

/* Commands of class _DCMD_MISC that no QNX server answers. */
#define DCMD_TEST_NONE __DION(_DCMD_MISC, 0x61)
#define DCMD_TEST_FROM __DIOF(_DCMD_MISC, 0x62, char[16])
#define DCMD_TEST_TO __DIOT(_DCMD_MISC, 0x63, char[16])
#define DCMD_TEST_TOFROM __DIOTF(_DCMD_MISC, 0x64, char[16])

/* What dev_info holds before a call, to see whether devctl wrote it. */
#define INFO_UNSET (-12345)

static int failed;
static int chid, coid;

#define CHECK(name, cond, ...) do { \
	printf("fact %s: %s ", name, (cond) ? "ok" : "FAIL"); \
	printf(__VA_ARGS__); printf("\n"); \
	if (!(cond)) failed = 1; \
} while (0)

static const char *errname(int e) {
	static char b[8][32];
	static int i;
	switch (e) {
	case EOK: return "EOK";
	case EPERM: return "EPERM";
	case ESRCH: return "ESRCH";
	case EINTR: return "EINTR";
	case EIO: return "EIO";
	case EBADF: return "EBADF";
	case EDOM: return "EDOM";
	case ENOTTY: return "ENOTTY";
	case ENOSYS: return "ENOSYS";
	case ETIMEDOUT: return "ETIMEDOUT";
	}
	i = (i + 1) % 8;
	snprintf(b[i], sizeof b[i], "%d", e);
	return b[i];
}

static long ms_since(const struct timespec *t0) {
	struct timespec t1;
	clock_gettime(CLOCK_MONOTONIC, &t1);
	return (t1.tv_sec - t0->tv_sec) * 1000 + (t1.tv_nsec - t0->tv_nsec) / 1000000;
}

static void onsig(int s) { (void)s; }

/* A client thread that calls devctl, or devctlv with one or two parts on
 * each side, on coid. */
struct client {
	pthread_t thr;
	int cmd;
	char buf[64];
	size_t n;
	int vec;
	size_t s[2], r[2];
	int timeout_ms;
	int ret, err, info;
};

static void *client_main(void *arg) {
	struct client *c = arg;
	c->info = INFO_UNSET;
	if (c->timeout_ms) {
		uint64_t t = (uint64_t)c->timeout_ms * 1000000u;
		TimerTimeout(CLOCK_MONOTONIC, _NTO_TIMEOUT_SEND | _NTO_TIMEOUT_REPLY, NULL, &t, NULL);
	}
	errno = EDOM;
	if (c->vec) {
		iov_t sv[2], rv[2];
		SETIOV(&sv[0], c->buf, c->s[0]);
		SETIOV(&sv[1], c->buf + c->s[0], c->s[1]);
		SETIOV(&rv[0], c->buf, c->r[0]);
		SETIOV(&rv[1], c->buf + c->r[0], c->r[1]);
		c->ret = devctlv(coid, c->cmd, 2, 2, sv, rv, &c->info);
	} else {
		c->ret = devctl(coid, c->cmd, c->n ? c->buf : NULL, c->n, &c->info);
	}
	c->err = errno;
	return NULL;
}

static void start(struct client *c, int cmd, size_t n, const char *data) {
	memset(c, 0, sizeof *c);
	c->cmd = cmd;
	c->n = n;
	snprintf(c->buf, sizeof c->buf, "%s", data);
	pthread_create(&c->thr, NULL, client_main, c);
}

static void startv(struct client *c, int cmd, size_t s0, size_t s1, size_t r0, size_t r1) {
	memset(c, 0, sizeof *c);
	c->cmd = cmd;
	c->vec = 1;
	c->s[0] = s0;
	c->s[1] = s1;
	c->r[0] = r0;
	c->r[1] = r1;
	snprintf(c->buf, sizeof c->buf, "sent by the client");
	pthread_create(&c->thr, NULL, client_main, c);
}

/* The message a server received. */
struct rx {
	rcvid_t rcvid;
	struct _io_devctl hdr;
	char data[64];
	struct _msg_info info;
};

static void receive(struct rx *x) {
	char msg[sizeof x->hdr + sizeof x->data];
	memset(msg, 0, sizeof msg);
	memset(x, 0, sizeof *x);
	x->rcvid = MsgReceive(chid, msg, sizeof msg, &x->info);
	memcpy(&x->hdr, msg, sizeof x->hdr);
	memcpy(x->data, msg + sizeof x->hdr, sizeof x->data);
}

/* reply answers with dev_info info and the bytes of data. */
static void reply(struct rx *x, long status, int info, const char *data) {
	struct {
		struct _io_devctl_reply o;
		char data[16];
	} r;
	memset(&r, 0, sizeof r);
	r.o.ret_val = info;
	r.o.nbytes = sizeof r.data;
	snprintf(r.data, sizeof r.data, "%s", data);
	MsgReply(x->rcvid, status, &r, sizeof r);
}

static void return_fact(void) {
	int fd = open("/dev/null", O_RDWR);
	char b[16] = { 0 };
	int fl = 0, info = INFO_UNSET;
	errno = EDOM;
	int unknown = devctl(fd, DCMD_TEST_TOFROM, b, sizeof b, &info);
	int e1 = errno, info1 = info;
	int get = devctl(fd, DCMD_ALL_GETFLAGS, &fl, sizeof fl, &info);
	int e2 = errno;
	close(fd);
	info = INFO_UNSET;
	int closed = devctl(fd, DCMD_ALL_GETFLAGS, &fl, sizeof fl, &info);
	int e3 = errno, info3 = info;
	CHECK("return", unknown == ENOTTY && get == EOK && closed == EBADF && e1 == EDOM && e2 == EDOM && e3 == EDOM &&
		info1 == INFO_UNSET && info3 == INFO_UNSET,
		"devctl on /dev/null returns %s for a command it does not know and %s for DCMD_ALL_GETFLAGS, %s on a closed "
		"descriptor. errno stays %s, and dev_info is left alone by the failures (%d, %d).",
		errname(unknown), errname(get), errname(closed), errname(e1 == e2 && e2 == e3 ? e1 : -1), info1, info3);
}

static void enosys_fact(void) {
	static const int errs[] = { ENOSYS, EPERM, ENOTTY, EIO };
	int got[4];
	char line[256];
	size_t off = 0;
	for (size_t i = 0; i < 4; i++) {
		struct client c;
		struct rx x;
		start(&c, DCMD_TEST_TOFROM, 16, "ping");
		receive(&x);
		MsgError(x.rcvid, errs[i]);
		pthread_join(c.thr, NULL);
		got[i] = c.ret;
		off += snprintf(line + off, sizeof line - off, "%s%s -> %s", i ? ", " : "", errname(errs[i]), errname(c.ret));
	}
	CHECK("enosys", got[0] == ENOTTY && got[1] == EPERM && got[2] == ENOTTY && got[3] == EIO,
		"MsgError of the server, what devctl returns: %s", line);
}

static void reply_status_fact(void) {
	struct client c;
	struct rx x;
	start(&c, DCMD_TEST_TOFROM, 16, "ping");
	receive(&x);
	reply(&x, 77, 5, "abc");
	pthread_join(c.thr, NULL);
	int pos = c.ret, posinfo = c.info;
	start(&c, DCMD_TEST_TOFROM, 16, "ping");
	receive(&x);
	MsgReply(x.rcvid, -EIO, NULL, 0);
	pthread_join(c.thr, NULL);
	int neg = c.ret;
	CHECK("reply-status", pos == -77 && posinfo == INFO_UNSET && neg == EIO,
		"a reply with status 77 and ret_val 5: devctl returns %d, dev_info %d. A reply with status -EIO: devctl returns %s.",
		pos, posinfo, errname(neg));
}

static void wire_fact(void) {
	static const struct {
		const char *name;
		int cmd;
		size_t n;
	} cases[] = {
		{ "none", DCMD_TEST_NONE, 0 },
		{ "none with nbytes 16", DCMD_TEST_NONE, 16 },
		{ "to", DCMD_TEST_TO, 16 },
		{ "from", DCMD_TEST_FROM, 16 },
		{ "to and from", DCMD_TEST_TOFROM, 16 },
	};
	const ssize_t hdr = sizeof(struct _io_devctl), rhdr = sizeof(struct _io_devctl_reply);
	for (size_t i = 0; i < sizeof cases / sizeof cases[0]; i++) {
		struct client c;
		struct rx x;
		unsigned dir = get_device_direction(cases[i].cmd);
		start(&c, cases[i].cmd, cases[i].n, "ping");
		receive(&x);
		reply(&x, 0, 5, "pong");
		pthread_join(c.thr, NULL);
		ssize_t wsrc = hdr + ((dir & DEVDIR_TO) ? (ssize_t)cases[i].n : 0);
		ssize_t wdst = rhdr + ((dir & DEVDIR_FROM) ? (ssize_t)cases[i].n : 0);
		int sent = strcmp(x.data, "ping") == 0, back = strcmp(c.buf, "pong") == 0;
		CHECK("wire",
			x.hdr.type == _IO_DEVCTL && x.hdr.combine_len == hdr && (unsigned)x.hdr.dcmd == (unsigned)cases[i].cmd &&
				x.hdr.nbytes == cases[i].n && (ssize_t)x.info.srcmsglen == wsrc && (ssize_t)x.info.dstmsglen == wdst &&
				sent == ((dir & DEVDIR_TO) != 0) && back == ((dir & DEVDIR_FROM) != 0) && c.ret == EOK && c.info == 5,
			"%s (%#x), nbytes %zu: the server gets _IO_DEVCTL, combine_len %u, nbytes %u, %zd bytes sent, room for %zd "
			"in the reply, data %s. devctl returns %s, dev_info %d from ret_val, data %s.",
			cases[i].name, (unsigned)cases[i].cmd, cases[i].n, x.hdr.combine_len, x.hdr.nbytes, (ssize_t)x.info.srcmsglen,
			(ssize_t)x.info.dstmsglen, sent ? "sent" : "not sent", errname(c.ret), c.info, back ? "back" : "not back");
	}
}

static void devctlv_fact(void) {
	static const size_t sizes[][4] = { { 24, 8, 4, 4 }, { 4, 4, 16, 8 }, { 0, 0, 0, 0 } };
	const ssize_t hdr = sizeof(struct _io_devctl), rhdr = sizeof(struct _io_devctl_reply);
	for (size_t i = 0; i < sizeof sizes / sizeof sizes[0]; i++) {
		const size_t *z = sizes[i];
		size_t st = z[0] + z[1], rt = z[2] + z[3], want = st > rt ? st : rt;
		struct client c;
		struct rx x;
		startv(&c, DCMD_TEST_NONE, z[0], z[1], z[2], z[3]);
		receive(&x);
		reply(&x, 0, 9, "pong");
		pthread_join(c.thr, NULL);
		int back = rt >= 4 ? memcmp(c.buf, "pong", 4) == 0 : 1;
		CHECK("devctlv", x.hdr.nbytes == want && (ssize_t)x.info.srcmsglen == hdr + (ssize_t)st && (ssize_t)x.info.dstmsglen == rhdr + (ssize_t)rt &&
				back && c.ret == EOK && c.info == 9,
			"%s (%#x) with parts of %zu+%zu bytes to send and %zu+%zu to receive: nbytes %u, %zd bytes sent, room for %zd in "
			"the reply. devctlv returns %s, dev_info %d.",
			"none", (unsigned)DCMD_TEST_NONE, z[0], z[1], z[2], z[3], x.hdr.nbytes, (ssize_t)x.info.srcmsglen,
			(ssize_t)x.info.dstmsglen, errname(c.ret), c.info);
	}
}

static void timeout_fact(void) {
	struct client c;
	struct timespec t0;
	clock_gettime(CLOCK_MONOTONIC, &t0);
	memset(&c, 0, sizeof c);
	c.cmd = DCMD_TEST_TOFROM;
	c.n = 16;
	c.timeout_ms = 50;
	pthread_create(&c.thr, NULL, client_main, &c);
	pthread_join(c.thr, NULL);
	long ms = ms_since(&t0);
	char msg[64];
	struct _msg_info mi;
	uint64_t t = 10 * 1000000u;
	TimerTimeout(CLOCK_MONOTONIC, _NTO_TIMEOUT_RECEIVE, NULL, &t, NULL);
	rcvid_t r = MsgReceive(chid, msg, sizeof msg, &mi);
	int e = errno;
	CHECK("timeout", c.ret == ETIMEDOUT && ms >= 45 && ms < 2000 && r == -1 && e == ETIMEDOUT,
		"a TimerTimeout of 50 ms armed just before devctl, nobody receiving: devctl returns %s after %ld ms, and "
		"the channel then holds %s", errname(c.ret), ms, r == -1 && e == ETIMEDOUT ? "nothing" : "a message");
}

static void eintr_fact(void) {
	struct sigaction sa;
	memset(&sa, 0, sizeof sa);
	sa.sa_handler = onsig;
	sigaction(SIGUSR1, &sa, NULL);
	struct client c;
	struct rx x;
	start(&c, DCMD_TEST_TOFROM, 16, "ping");
	receive(&x);
	struct timespec ts = { 0, 20 * 1000000L };
	nanosleep(&ts, NULL);
	pthread_kill(c.thr, SIGUSR1);
	pthread_join(c.thr, NULL);
	int r = MsgReply(x.rcvid, 0, NULL, 0);
	int e = errno;
	CHECK("eintr", x.rcvid > 0 && c.ret == EINTR && r == -1 && e == ESRCH,
		"a signal while the server holds the command (channel without _NTO_CHF_UNBLOCK): devctl returns %s, and the "
		"server's reply then fails with %s",
		errname(c.ret), r == -1 ? errname(e) : "nothing");
}

/* calls prints what devctl answers on file and on two servers of QNX. */
static int calls(const char *file) {
	static const struct {
		int flags;
		const char *name;
	} opens[] = {
		{ O_RDONLY, "O_RDONLY" },
		{ O_WRONLY, "O_WRONLY" },
		{ O_RDWR, "O_RDWR" },
		{ O_RDWR | O_APPEND, "O_RDWR|O_APPEND" },
		{ O_RDONLY | O_NONBLOCK, "O_RDONLY|O_NONBLOCK" },
		{ O_WRONLY | O_APPEND | O_NONBLOCK, "O_WRONLY|O_APPEND|O_NONBLOCK" },
	};
	static const struct {
		int cmd;
		size_t n;
		const char *name;
	} cmds[] = {
		{ DCMD_CHR_ISATTY, 0, "DCMD_CHR_ISATTY" },
		{ DCMD_TEST_NONE, 0, "none" },
		{ DCMD_TEST_FROM, 16, "from" },
		{ DCMD_TEST_TO, 16, "to" },
		{ DCMD_TEST_TOFROM, 16, "to and from" },
	};
	static const char *const paths[] = { "/dev/null", "FILE", "/proc/self/as" };
	for (size_t i = 0; i < sizeof opens / sizeof opens[0]; i++) {
		int fd = open(file, opens[i].flags);
		if (fd == -1) {
			printf("open FILE %s: %d\n", opens[i].name, errno);
			return 1;
		}
		int fl = 0;
		int r = devctl(fd, DCMD_ALL_GETFLAGS, &fl, sizeof fl, NULL);
		printf("open FILE %s: DCMD_ALL_GETFLAGS %d, flags %#x\n", opens[i].name, r, (unsigned)fl);
		close(fd);
	}
	int fd = open(file, O_RDWR);
	static const struct {
		int flags;
		const char *name;
	} sets[] = { { O_APPEND | O_NONBLOCK, "O_APPEND|O_NONBLOCK" }, { 0, "0" } };
	for (size_t i = 0; i < sizeof sets / sizeof sets[0]; i++) {
		int fl = sets[i].flags;
		int r1 = devctl(fd, DCMD_ALL_SETFLAGS, &fl, sizeof fl, NULL);
		fl = 0;
		int r2 = devctl(fd, DCMD_ALL_GETFLAGS, &fl, sizeof fl, NULL);
		printf("open FILE O_RDWR, set %s: DCMD_ALL_SETFLAGS %d, DCMD_ALL_GETFLAGS %d, flags %#x\n", sets[i].name, r1, r2,
			(unsigned)fl);
	}
	close(fd);
	for (size_t i = 0; i < sizeof paths / sizeof paths[0]; i++) {
		const char *p = strcmp(paths[i], "FILE") == 0 ? file : paths[i];
		fd = open(p, O_RDONLY);
		for (size_t j = 0; j < sizeof cmds / sizeof cmds[0]; j++) {
			char b[16] = "ping";
			int info = 0;
			int r = devctl(fd, cmds[j].cmd, cmds[j].n ? b : NULL, cmds[j].n, &info);
			printf("%s %s (%#x): %d\n", paths[i], cmds[j].name, (unsigned)cmds[j].cmd, r);
		}
		close(fd);
	}
	fd = open(file, O_RDONLY);
	close(fd);
	int fl = 0;
	printf("closed descriptor DCMD_ALL_GETFLAGS: %d\n", devctl(fd, DCMD_ALL_GETFLAGS, &fl, sizeof fl, NULL));
	return 0;
}

int main(int argc, char **argv) {
	if (argc == 3 && strcmp(argv[1], "calls") == 0)
		return calls(argv[2]);
	if (argc != 1) {
		fprintf(stderr, "usage: devctlfacts [calls FILE]\n");
		return 2;
	}
	chid = ChannelCreate(0);
	coid = ConnectAttach(0, 0, chid, _NTO_SIDE_CHANNEL, 0);
	return_fact();
	enosys_fact();
	reply_status_fact();
	wire_fact();
	devctlv_fact();
	timeout_fact();
	eintr_fact();
	return failed;
}
