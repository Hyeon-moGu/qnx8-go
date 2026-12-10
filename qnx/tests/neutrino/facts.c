/*
 * Copyright 2026 The qnx8-go Authors. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 *
 * Facts about QNX 8.0 message passing that qnx/neutrino relies on. Each
 * section prints "fact NAME: ok ..." with what it observed, or "fact
 * NAME: FAIL ...". The exit status is 1 if any section failed. The names
 * are the ones the Go doc comments cite.
 *
 *   r-convention         sign of the error results of the _r kernel calls
 *   eintr-receive        a signal ends MsgReceive with EINTR, and nothing is lost
 *   eintr-send-blocked   after EINTR while SEND-blocked, the message is not
 *                        delivered
 *   eintr-reply-blocked  after EINTR while REPLY-blocked, the message is
 *                        delivered and the reply fails. With _NTO_CHF_UNBLOCK
 *                        the client waits, and the server gets a pulse.
 *   timeout-consumed     TimerTimeout applies to the very next kernel call
 *   send-timeout         a MsgSend timeout, with and without _NTO_CHF_UNBLOCK
 *   destroy              ChannelDestroy ends blocked MsgReceive and MsgSend
 *   detach               ConnectDetach ends a blocked MsgSend
 *   pulse-info           MsgReceive does not write _msg_info for a pulse.
 *                        Pulse codes are 8 bits, and values are 64 bits.
 *   pulse-priority       MsgSendPulse priority -1 is the sender's priority
 *   kill-reply-blocked   a client killed while REPLY-blocked on a channel with
 *                        _NTO_CHF_UNBLOCK remains until the server replies
 *   name-open            what the server sees of name_attach and name_open
 *   disconnect           the scoid stays allocated until ConnectDetach
 *   pathmgr              privilege, removal and the calling process with
 *                        pathmgr_link
 *   combine              where a combined I/O message follows the path
 *   pathmgr-handle       pathmgr_link's handle arrives in every connect message
 *   events               which events MsgDeliverEvent brings to a client, and
 *                        for how long a rcvid can deliver one
 *
 * Run as root, because pathmgr_link needs it.
 *
 * Build: qcc -Wall -Wextra -o facts facts.c
 */
#include <errno.h>
#include <fcntl.h>
#include <pthread.h>
#include <sched.h>
#include <signal.h>
#include <stddef.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <unistd.h>
#include <sys/dispatch.h>
#include <sys/ftype.h>
#include <sys/iomsg.h>
#include <sys/neutrino.h>
#include <sys/pathmgr.h>
#include <sys/stat.h>
#include <sys/wait.h>

static int failed;
static int chid, coid;

#define CHECK(name, cond, ...) do { \
	printf("fact %s: %s ", name, (cond) ? "ok" : "FAIL"); \
	printf(__VA_ARGS__); printf("\n"); \
	if (!(cond)) failed = 1; \
} while (0)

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

static void onsig(int s) { (void)s; }

static void setup(unsigned flags) {
	chid = ChannelCreate(flags);
	coid = ConnectAttach(0, 0, chid, _NTO_SIDE_CHANNEL, 0);
}

static void teardown(void) {
	ConnectDetach(coid);
	ChannelDestroy(chid);
}

/* Receive with a timeout. */
static rcvid_t recv_to(void *buf, size_t n, struct _msg_info *mi, int ms) {
	uint64_t t = (uint64_t)ms * 1000000u;
	TimerTimeout(CLOCK_MONOTONIC, _NTO_TIMEOUT_RECEIVE, NULL, &t, NULL);
	return MsgReceive(chid, buf, n, mi);
}

struct client {
	pthread_t thr;
	int timeout_ms;
	long st;
	int err;
	long ms;
	char reply[16];
};

static void *client_main(void *arg) {
	struct client *c = arg;
	struct timespec t0;
	char msg[8] = "hello";
	clock_gettime(CLOCK_MONOTONIC, &t0);
	if (c->timeout_ms) {
		uint64_t t = (uint64_t)c->timeout_ms * 1000000u;
		TimerTimeout(CLOCK_MONOTONIC, _NTO_TIMEOUT_SEND | _NTO_TIMEOUT_REPLY, NULL, &t, NULL);
	}
	c->st = MsgSend(coid, msg, sizeof msg, c->reply, sizeof c->reply);
	c->err = errno;
	c->ms = ms_since(&t0);
	return NULL;
}

static void start_client(struct client *c) { pthread_create(&c->thr, NULL, client_main, c); }

static void r_convention(void) {
	char b[32] = { 0 };
	struct _msg_info mi;
	struct _pulse p;
	long send = MsgSend_r(0x40001234, b, 1, b, 1);
	int destroy = ChannelDestroy_r(9999), detach = ConnectDetach_r(0x40001234);
	int reply = MsgReply_r(12345, 0, b, 1), error = MsgError_r(12345, 5);
	int pulse = MsgSendPulse_r(0x40001234, -1, 1, 0), info = MsgInfo_r(12345, &mi);
	long recv = MsgReceive_r(9999, b, sizeof b, &mi);
	int rpulse = MsgReceivePulse_r(9999, &p, sizeof p, &mi);
	long rd = MsgRead_r(12345, b, 1, 0), wr = MsgWrite_r(12345, b, 1, 0);
	int create = ChannelCreate_r(0x80000000u), attach = ConnectAttach_r(0, 0, 9999, _NTO_SIDE_CHANNEL, 0);
	CHECK("r-convention", send == -EBADF && recv == -ESRCH && rpulse == -ESRCH && rd == -ESRCH && wr == -ESRCH &&
		create == -EINVAL && attach == -ESRCH && reply == -ESRCH,
		"negative errno: MsgSend_r %ld MsgReceive_r %ld MsgReceivePulse_r %d MsgRead_r %ld MsgWrite_r %ld ChannelCreate_r %d ConnectAttach_r %d MsgReply_r %d",
		send, recv, rpulse, rd, wr, create, attach, reply);
	CHECK("r-convention", destroy == ESRCH && detach == EINVAL && error == ESRCH && pulse == EBADF && info == ESRCH,
		"positive errno: ChannelDestroy_r %d ConnectDetach_r %d MsgError_r %d MsgSendPulse_r %d MsgInfo_r %d",
		destroy, detach, error, pulse, info);
	/* the vectored calls and the event calls */
	struct iovec iov;
	SETIOV(&iov, b, 1);
	struct sigevent ev;
	memset(&ev, 0, sizeof ev);
	SIGEV_PULSE_INIT(&ev, 0x40001234, SIGEV_PULSE_PRIO_INHERIT, 1, 0);
	long sendv = MsgSendv_r(0x40001234, &iov, 1, &iov, 1);
	long readv = MsgReadv_r(12345, &iov, 1, 0), writev = MsgWritev_r(12345, &iov, 1, 0);
	int replyv = MsgReplyv_r(12345, 0, &iov, 1);
	int deliver = MsgDeliverEvent_r(12345, &ev), reg = MsgRegisterEvent_r(&ev, 0x40001234);
	int unreg = MsgUnregisterEvent_r(&ev);
	CHECK("r-convention", sendv == -EBADF && readv == -ESRCH && writev == -ESRCH && replyv == -ESRCH && deliver == ESRCH && reg == EINVAL && unreg == EINVAL,
		"vectored and event calls: MsgSendv_r %ld MsgReadv_r %ld MsgWritev_r %ld MsgReplyv_r %d (negative errno); MsgDeliverEvent_r %d, MsgRegisterEvent_r(bad coid) %d, MsgUnregisterEvent_r(an event never registered) %d (positive errno)",
		sendv, readv, writev, replyv, deliver, reg, unreg);
	/* A negative reply status is indistinguishable from an error. */
	setup(0);
	long statuses[] = { -5, 7 };
	long got[2];
	for (int i = 0; i < 2; i++) {
		struct client c = {0};
		start_client(&c);
		rcvid_t r = MsgReceive(chid, b, sizeof b, &mi);
		MsgReply(r, statuses[i], NULL, 0);
		pthread_join(c.thr, NULL);
		got[i] = c.st == -1 ? -c.err : c.st;
	}
	struct client c = {0};
	start_client(&c);
	rcvid_t r = MsgReceive(chid, b, sizeof b, &mi);
	MsgError(r, ENOSYS);
	pthread_join(c.thr, NULL);
	teardown();
	CHECK("r-convention", got[1] == 7 && c.st == -1 && c.err == ENOSYS,
		"MsgReply status 7 -> MsgSend 7; MsgReply status -5 -> MsgSend %ld (errno %d); MsgError(ENOSYS) -> -1, errno %d",
		got[0], got[0] < 0 ? -(int)got[0] : 0, c.err);
}

static void *kill_after(void *arg) {
	msleep(100);
	pthread_kill(*(pthread_t *)arg, SIGUSR1);
	return NULL;
}

static void eintr_receive(void) {
	char buf[64];
	struct _msg_info mi;
	pthread_t self = pthread_self(), k;
	struct timespec t0;
	setup(0);
	pthread_create(&k, NULL, kill_after, &self);
	clock_gettime(CLOCK_MONOTONIC, &t0);
	rcvid_t r = MsgReceive(chid, buf, sizeof buf, &mi);
	int e = errno;
	long ms = ms_since(&t0);
	pthread_join(k, NULL);
	struct client c = {0};
	start_client(&c);
	rcvid_t r2 = recv_to(buf, sizeof buf, &mi, 1000);
	if (r2 > 0)
		MsgReply(r2, 1, NULL, 0);
	pthread_join(c.thr, NULL);
	teardown();
	CHECK("eintr-receive", r == -1 && e == EINTR && r2 > 0 && c.st == 1,
		"signal after %ld ms -> MsgReceive -1 errno %d (EINTR %d); the next message is received normally", ms, e, EINTR);
}

static void eintr_send_blocked(void) {
	char buf[64];
	struct _msg_info mi;
	setup(0);
	struct client c = {0};
	start_client(&c);
	msleep(100);
	pthread_kill(c.thr, SIGUSR1);
	pthread_join(c.thr, NULL);
	rcvid_t r = recv_to(buf, sizeof buf, &mi, 200);
	int e = errno;
	if (r > 0)
		MsgReply(r, 0, NULL, 0);
	teardown();
	CHECK("eintr-send-blocked", c.st == -1 && c.err == EINTR && r == -1 && e == ETIMEDOUT,
		"signal to a SEND-blocked client -> MsgSend errno %d after %ld ms; server's next MsgReceive: %s",
		c.err, c.ms, r == -1 ? "nothing (ETIMEDOUT)" : "the message");
}

static void eintr_reply_blocked(unsigned flags) {
	char buf[64];
	struct _msg_info mi, mi2;
	struct _pulse p;
	setup(flags);
	struct client c = {0};
	start_client(&c);
	rcvid_t r = MsgReceive(chid, buf, sizeof buf, &mi);
	pthread_kill(c.thr, SIGUSR1);
	msleep(300);
	int x = MsgInfo(r, &mi2);
	int y = MsgReply(r, 42, "late", 5);
	int ye = errno;
	pthread_join(c.thr, NULL);
	rcvid_t r2 = recv_to(&p, sizeof p, &mi, 100);
	teardown();
	if (!flags) {
		CHECK("eintr-reply-blocked", c.st == -1 && c.err == EINTR && c.ms < 250 && y == -1 && ye == ESRCH,
			"no _NTO_CHF_UNBLOCK: server had received the message; client MsgSend -1 errno %d after %ld ms; server's MsgReply then fails, errno %d",
			c.err, c.ms, ye);
	} else {
		CHECK("eintr-reply-blocked", c.st == 42 && c.ms >= 250 && x == 0 && (mi2.flags & _NTO_MI_UNBLOCK_REQ) && r2 == 0 && p.code == _PULSE_CODE_UNBLOCK && p.value.sival_long == r,
			"_NTO_CHF_UNBLOCK: client stays blocked and gets the reply (%ld) after %ld ms; _NTO_MI_UNBLOCK_REQ set; server got pulse code %d value == rcvid: %s",
			c.st, c.ms, r2 == 0 ? p.code : 0, r2 == 0 && p.value.sival_long == r ? "yes" : "no");
	}
}

static void *pulse_after(void *arg) {
	msleep(*(int *)arg);
	MsgSendPulse(coid, -1, 1, 0);
	return NULL;
}

static void timeout_consumed(void) {
	char buf[64];
	struct _msg_info mi;
	struct timespec t0;
	uint64_t t = 100000000u, now;
	int late = 600;
	pthread_t k;
	setup(0);
	clock_gettime(CLOCK_MONOTONIC, &t0);
	rcvid_t r1 = recv_to(buf, sizeof buf, &mi, 100);
	int e1 = errno;
	long ms1 = ms_since(&t0);
	pthread_create(&k, NULL, pulse_after, &late);
	clock_gettime(CLOCK_MONOTONIC, &t0);
	TimerTimeout(CLOCK_MONOTONIC, _NTO_TIMEOUT_RECEIVE, NULL, &t, NULL);
	ClockTime(CLOCK_MONOTONIC, NULL, &now);
	rcvid_t r2 = MsgReceive(chid, buf, sizeof buf, &mi);
	long ms2 = ms_since(&t0);
	pthread_join(k, NULL);
	teardown();
	CHECK("timeout-consumed", r1 == -1 && e1 == ETIMEDOUT && r2 == 0 && ms2 >= 500,
		"TimerTimeout(100 ms) + MsgReceive: ETIMEDOUT after %ld ms; TimerTimeout(100 ms) + ClockTime + MsgReceive: no timeout, returned the pulse sent after %ld ms",
		ms1, ms2);
}

static void send_timeout(unsigned flags) {
	char buf[64];
	struct _msg_info mi;
	struct _pulse p;
	setup(flags);
	struct client c = {0};
	c.timeout_ms = 100;
	start_client(&c);
	rcvid_t r = MsgReceive(chid, buf, sizeof buf, &mi);
	msleep(300);
	int y = MsgReply(r, 42, "late", 5);
	int ye = errno;
	pthread_join(c.thr, NULL);
	rcvid_t r2 = recv_to(&p, sizeof p, &mi, 100);
	teardown();
	if (!flags)
		CHECK("send-timeout", c.st == -1 && c.err == ETIMEDOUT && c.ms < 250 && y == -1 && ye == ESRCH,
			"no _NTO_CHF_UNBLOCK, timeout while REPLY-blocked: client ETIMEDOUT after %ld ms although the server has the message; its MsgReply fails, errno %d",
			c.ms, ye);
	else
		CHECK("send-timeout", c.st == 42 && c.ms >= 250 && r2 == 0 && p.code == _PULSE_CODE_UNBLOCK,
			"_NTO_CHF_UNBLOCK, timeout while REPLY-blocked: client gets the reply %ld after %ld ms; server got pulse code %d",
			c.st, c.ms, r2 == 0 ? p.code : 0);
}

static void *recv_main(void *arg) {
	struct client *c = arg;
	char buf[64];
	struct _msg_info mi;
	struct timespec t0;
	clock_gettime(CLOCK_MONOTONIC, &t0);
	c->st = MsgReceive(chid, buf, sizeof buf, &mi);
	c->err = errno;
	c->ms = ms_since(&t0);
	return NULL;
}

static void destroy(void) {
	char buf[64];
	struct _msg_info mi;
	struct client rc = {0}, s1 = {0}, s2 = {0};
	setup(0);
	pthread_create(&rc.thr, NULL, recv_main, &rc);
	msleep(100);
	ChannelDestroy(chid);
	pthread_join(rc.thr, NULL);
	ConnectDetach(coid);
	setup(0);
	start_client(&s1);
	msleep(100);
	ChannelDestroy(chid);
	pthread_join(s1.thr, NULL);
	ConnectDetach(coid);
	setup(0);
	start_client(&s2);
	rcvid_t r = MsgReceive(chid, buf, sizeof buf, &mi);
	ChannelDestroy(chid);
	pthread_join(s2.thr, NULL);
	int y = MsgReply(r, 0, NULL, 0);
	int ye = errno;
	ConnectDetach(coid);
	CHECK("destroy", rc.st == -1 && rc.err == ESRCH && s1.err == ESRCH && s2.err == ESRCH && s2.ms < 100 && y == -1 && ye == ESRCH,
		"ChannelDestroy: blocked MsgReceive -> errno %d; SEND-blocked client -> errno %d; REPLY-blocked client -> errno %d after %ld ms, and MsgReply on its rcvid -> errno %d",
		rc.err, s1.err, s2.err, s2.ms, ye);
}

static void detach(void) {
	char buf[64];
	struct _msg_info mi;
	struct client s1 = {0}, s2 = {0};
	setup(0);
	start_client(&s1);
	msleep(100);
	ConnectDetach(coid);
	pthread_join(s1.thr, NULL);
	rcvid_t r = recv_to(buf, sizeof buf, &mi, 200);
	ChannelDestroy(chid);
	setup(0);
	start_client(&s2);
	rcvid_t r2 = MsgReceive(chid, buf, sizeof buf, &mi);
	ConnectDetach(coid);
	pthread_join(s2.thr, NULL);
	int y = MsgReply(r2, 5, NULL, 0);
	int ye = errno;
	ChannelDestroy(chid);
	CHECK("detach", s1.err == EBADF && r == -1 && s2.err == EBADF && s2.ms < 100 && y == -1 && ye == ESRCH,
		"ConnectDetach: SEND-blocked client -> errno %d, message %s; REPLY-blocked client -> errno %d after %ld ms, MsgReply -> errno %d",
		s1.err, r == -1 ? "not delivered" : "delivered", s2.err, s2.ms, ye);
}

static void pulse_info(void) {
	union { struct _pulse p; char b[64]; } u;
	struct _msg_info mi;
	setup(0);
	int x = MsgSendPulse(coid, -1, 7, (long)0x123456789abcLL);
	memset(&mi, 0xaa, sizeof mi);
	rcvid_t r = MsgReceive(chid, &u, sizeof u, &mi);
	int untouched = 1;
	for (size_t i = 0; i < sizeof mi; i++)
		if (((unsigned char *)&mi)[i] != 0xaa)
			untouched = 0;
	long value = u.p.value.sival_long;
	MsgSendPulse(coid, -1, 200, 1);
	recv_to(&u, sizeof u, &mi, 100);
	int code200 = u.p.code;
	int bad = MsgSendPulse(coid, 1000, 1, 1);
	int bade = errno;
	teardown();
	CHECK("pulse-info", x == 0 && r == 0 && untouched && value == 0x123456789abcLL && code200 == -56 && bad == -1 && bade == EINVAL,
		"rcvid 0; _msg_info %s by a pulse; value 0x123456789abc arrives as %#lx; code 200 arrives as %d; priority 1000 -> errno %d",
		untouched ? "not written" : "written", value, code200, bade);
}

static int prio_seen[3];
static void *prio_rx(void *arg) {
	(void)arg;
	struct sched_param sp = { .sched_priority = 5 };
	pthread_setschedparam(pthread_self(), SCHED_RR, &sp);
	for (int i = 0; i < 3; i++) {
		struct _pulse p;
		struct _msg_info mi;
		int pol;
		MsgReceive(chid, &p, sizeof p, &mi);
		pthread_getschedparam(pthread_self(), &pol, &sp);
		prio_seen[i] = sp.sched_priority;
	}
	return NULL;
}

static void pulse_priority(void) {
	pthread_t t;
	struct sched_param sp = { .sched_priority = 10 }, old;
	int pol;
	pthread_getschedparam(pthread_self(), &pol, &old);
	setup(0);
	pthread_setschedparam(pthread_self(), SCHED_RR, &sp);
	pthread_create(&t, NULL, prio_rx, NULL);
	msleep(100);
	MsgSendPulse(coid, -1, 1, 0);
	msleep(100);
	MsgSendPulse(coid, 20, 2, 0);
	msleep(100);
	MsgSendPulse(coid, 3, 3, 0);
	pthread_join(t, NULL);
	pthread_setschedparam(pthread_self(), pol, &old);
	teardown();
	CHECK("pulse-priority", prio_seen[0] == 10 && prio_seen[1] == 20 && prio_seen[2] == 3,
		"receiver at priority 5, sender at 10: after a pulse with priority -1 it runs at %d, with 20 at %d, with 3 at %d",
		prio_seen[0], prio_seen[1], prio_seen[2]);
}

static void kill_reply_blocked(void) {
	char buf[64];
	struct _msg_info mi;
	struct _pulse p;
	setup(_NTO_CHF_UNBLOCK | _NTO_CHF_DISCONNECT);
	pid_t pid = fork();
	if (pid == 0) {
		int c = ConnectAttach(0, getppid(), chid, _NTO_SIDE_CHANNEL, 0);
		MsgSend(c, "x", 1, NULL, 0);
		_exit(0);
	}
	rcvid_t r = MsgReceive(chid, buf, sizeof buf, &mi);
	kill(pid, SIGKILL);
	msleep(300);
	int status;
	pid_t early = waitpid(pid, &status, WNOHANG);
	rcvid_t pr = recv_to(&p, sizeof p, &mi, 100);
	int y = MsgReply(r, 0, NULL, 0);
	pid_t late = waitpid(pid, &status, 0);
	teardown();
	CHECK("kill-reply-blocked", r > 0 && early == 0 && pr == 0 && p.code == _PULSE_CODE_UNBLOCK && y == 0 && late == pid && WIFSIGNALED(status),
		"SIGKILL to a client REPLY-blocked on a _NTO_CHF_UNBLOCK channel: 300 ms later it has %s, the server has pulse code %d, and MsgReply -> %d releases it (killed by signal %d)",
		early == 0 ? "not ended" : "ended", pr == 0 ? p.code : 0, y, WIFSIGNALED(status) ? WTERMSIG(status) : 0);
}

/* name-open and disconnect. A name_attach server runs here, and clients
 * run in child processes. */
static void name_open_fact(void) {
	char name[64], path[96];
	snprintf(name, sizeof name, "qnx8go-facts-%d", getpid());
	snprintf(path, sizeof path, "/dev/name/local/%s", name);
	name_attach_t *na = name_attach(NULL, name, 0);
	if (!na) {
		CHECK("name-open", 0, "name_attach: %s", strerror(errno));
		return;
	}
	struct stat st;
	int s = stat(path, &st);
	mode_t mode = st.st_mode;
	pid_t pid = fork();
	if (pid == 0) {
		/* The client calls name_open, opens the path and sends one
		 * message. It exits without name_close after a second message,
		 * which is interrupted. */
		int fd = name_open(name, 0);
		int ofd = open(path, O_RDONLY);
		char r[8];
		long st1 = MsgSend(fd, "\x01\x02", 2, r, sizeof r);
		printf("  (child: name_open -> %#x, side channel %s; open(%s) -> %d)\n", fd, (fd & _NTO_SIDE_CHANNEL) ? "yes" : "no", path, ofd);
		fflush(stdout);
		/* a second message, interrupted while REPLY-blocked */
		struct sigaction sa;
		memset(&sa, 0, sizeof sa);
		sa.sa_handler = onsig;
		sigaction(SIGUSR1, &sa, NULL);
		pthread_t self = pthread_self(), k;
		pthread_create(&k, NULL, kill_after, &self);
		long st2 = MsgSend(fd, "\x02\x02", 2, r, sizeof r);
		_exit(st1 == 1 && st2 == 2 ? 0 : 1);
	}
	union { struct _pulse p; uint16_t type; char b[256]; } m;
	struct _msg_info mi;
	int connects = 0, msgs = 0, unblock = 0, disc = 0, again = -2, againe = 0;
	long held_ms = 0;
	struct timespec t0;
	for (;;) {
		uint64_t t = 3000000000u;
		TimerTimeout(CLOCK_MONOTONIC, _NTO_TIMEOUT_RECEIVE, NULL, &t, NULL);
		rcvid_t r = MsgReceive(na->chid, &m, sizeof m, &mi);
		if (r == -1)
			break;
		if (r == 0) {
			if (m.p.code == _PULSE_CODE_UNBLOCK)
				unblock++;
			if (m.p.code == _PULSE_CODE_DISCONNECT) {
				disc++;
				ConnectDetach(m.p.scoid);
				again = ConnectDetach(m.p.scoid);
				againe = errno;
				break;
			}
			continue;
		}
		if (m.type == _IO_CONNECT) {
			connects++;
			MsgReply(r, EOK, NULL, 0);
			continue;
		}
		msgs++;
		if (m.type == 0x0202) {
			/* hold the reply while the client is signalled */
			clock_gettime(CLOCK_MONOTONIC, &t0);
			msleep(300);
			held_ms = ms_since(&t0);
			MsgReply(r, 2, NULL, 0);
		} else {
			MsgReply(r, 1, NULL, 0);
		}
	}
	int status = -1;
	waitpid(pid, &status, 0);
	int d = name_detach(na, 0);
	int after = stat(path, &st);
	CHECK("name-open", s == 0 && S_ISNAM(mode) && connects == 0 && msgs == 2 && WIFEXITED(status) && WEXITSTATUS(status) == 0,
		"name_attach chid %d; stat(%s) mode %#o (S_IFNAM); the server saw %d _IO_CONNECT for name_open and open() of the path, and %d messages",
		na->chid, path, (unsigned)mode, connects, msgs);
	CHECK("name-open", unblock == 1 && held_ms >= 250 && disc == 1,
		"name_attach's channel: client signalled while REPLY-blocked waited for the reply (%ld ms) and the server got _PULSE_CODE_UNBLOCK (_NTO_CHF_UNBLOCK); client exit gave _PULSE_CODE_DISCONNECT (_NTO_CHF_DISCONNECT)",
		held_ms);
	CHECK("name-open", d == 0 && after == -1,
		"name_detach -> %d; %s afterwards: %s", d, path, after == -1 ? "gone" : "still there");
	CHECK("disconnect", again == -1 && againe == EINVAL,
		"after _PULSE_CODE_DISCONNECT, ConnectDetach(scoid) succeeds and a second one fails with errno %d: the scoid was held until detached",
		againe);
}

/* Receive one message and answer it with ENOSYS. */
static void *answer_one(void *arg) {
	struct client *c = arg;
	char buf[256];
	struct _msg_info mi;
	c->st = MsgReceive(chid, buf, sizeof buf, &mi);
	if (c->st > 0)
		MsgError(c->st, ENOSYS);
	return NULL;
}

static int child_stat(const char *path, int uid) {
	pid_t pid = fork();
	if (pid == 0) {
		struct stat st;
		if (uid >= 0) {
			setuid(uid);
			int chid2 = ChannelCreate(0);
			int id = pathmgr_link("/dev/qnx8go-facts-user", 0, 0, chid2, 0, _FTYPE_ANY, 0);
			_exit(id == -1 ? errno : 0);
		}
		_exit(stat(path, &st) == 0 ? 0 : errno);
	}
	int status;
	waitpid(pid, &status, 0);
	return WIFEXITED(status) ? WEXITSTATUS(status) : -1;
}

static void pathmgr(void) {
	char path[64];
	struct stat st;
	snprintf(path, sizeof path, "/dev/qnx8go-facts-%d", getpid());
	setup(_NTO_CHF_DISCONNECT | _NTO_CHF_UNBLOCK);
	int id = pathmgr_link(path, 0, 0, chid, 0, _FTYPE_ANY, 0);
	int own = stat(path, &st);
	int owne = errno;
	/* A child's stat would block on our channel, so answer it from a thread. */
	pthread_t t;
	struct client rc = {0};
	pthread_create(&t, NULL, answer_one, &rc);
	int child = child_stat(path, -1);
	pthread_join(t, NULL);
	int user = child_stat(path, 1000);
	int un = pathmgr_unlink(path);
	int une = errno;
	int c = close(id);
	int gone = child_stat(path, -1);
	teardown();
	CHECK("pathmgr", id >= 0 && (id & _NTO_SIDE_CHANNEL) && own == -1 && owne == ENOENT && rc.st > 0 && user == EPERM,
		"as root pathmgr_link -> %#x (a side-channel connection); the process's own stat() -> errno %d (no PATHMGR_FLAG_SELF); a child's stat() reached the server; as uid 1000 pathmgr_link -> errno %d",
		id, owne, user);
	CHECK("pathmgr", un == -1 && une == ENOSYS && c == 0 && gone == ENOENT,
		"pathmgr_unlink -> errno %d; close(link id) -> %d, after which a child's stat() -> errno %d (child before close: %d)",
		une, c, gone, child);
}

static void combine(void) {
	char path[64], sub[96];
	snprintf(path, sizeof path, "/dev/qnx8go-facts-dir-%d", getpid());
	snprintf(sub, sizeof sub, "%s/abcdefgh", path);
	setup(_NTO_CHF_DISCONNECT | _NTO_CHF_UNBLOCK);
	int id = pathmgr_link(path, 0, 0, chid, 7, _FTYPE_ANY, PATHMGR_FLAG_DIR);
	pid_t pid = fork();
	if (pid == 0) {
		struct stat st;
		stat(sub, &st);
		_exit(0);
	}
	union { struct _io_connect c; char b[512]; } m;
	struct _msg_info mi;
	size_t at = 0, hdr = offsetof(struct _io_connect, path);
	int sub_type = 0, subtype = -1, plen = 0, elen = 0;
	unsigned handle = 0;
	for (;;) {
		rcvid_t r = recv_to(&m, sizeof m, &mi, 3000);
		if (r == -1)
			break;
		if (r == 0) {
			struct _pulse *p = (struct _pulse *)&m;
			if (p->code == _PULSE_CODE_DISCONNECT) {
				ConnectDetach(p->scoid);
				if (subtype >= 0)
					break;
			}
			continue;
		}
		if (m.c.type == _IO_CONNECT && subtype < 0) {
			subtype = m.c.subtype;
			plen = m.c.path_len;
			elen = m.c.extra_len;
			handle = m.c.handle;
			at = (hdr + plen + 7) & ~(size_t)7;
			sub_type = *(uint16_t *)(m.b + at);
		}
		MsgError(r, ENOSYS);
	}
	int status;
	waitpid(pid, &status, 0);
	close(id);
	teardown();
	CHECK("combine", subtype == _IO_CONNECT_COMBINE_CLOSE && plen == 9 && sub_type == _IO_STAT && elen == (int)sizeof(struct _io_stat) && at == 56,
		"stat() of a path 8 bytes below a directory registration: _IO_CONNECT subtype %d, path_len %d, extra_len %d, message type %#x at offset %zu = header %zu + path_len rounded up to 8",
		subtype, plen, elen, sub_type, at, hdr);
	CHECK("pathmgr-handle", handle == 7,
		"the connect message carries the handle given to pathmgr_link (7): %u", handle);
}

/* events. A client process passes a pulse sigevent in a message, and the
 * server delivers it with MsgDeliverEvent after replying. Each step sends
 * an event with a separate value. The client then waits 300 ms and
 * reports the pulses that arrived in its next message. */
enum { EV_STEP = 0x0301, EV_REPORT = 0x0302 };
struct evmsg {
	uint16_t type;
	uint16_t step;
	int32_t got;    /* EV_REPORT: pulses received in the step */
	int32_t code;   /* EV_REPORT: code of the last one */
	int32_t pad;
	int64_t value;  /* EV_REPORT: its value */
	struct sigevent ev; /* EV_STEP: the event */
};

enum {
	EV_UNREG = 1, /* not registered */
	EV_SELF,      /* registered for this server */
	EV_OTHER,     /* registered for another server process */
	EV_ANY,       /* registered for any server */
	EV_FIXED,     /* registered, and the server changes the value */
	EV_UPD,       /* registered updateable, and the server changes the value */
	EV_OLD,       /* registered, and delivered later in step EV_NEXT */
	EV_NEXT,      /* the server delivers EV_OLD's event with EV_OLD's rcvid */
	EV_DETACHED,  /* the client detaches the connection it sent the event on */
	EV_STALE,     /* on a new connection, the server delivers with EV_DETACHED's rcvid */
	EV_NSTEPS
};

static void ev_client(int chid_server) {
	int ch = ChannelCreate(0);
	int self = ConnectAttach(0, 0, ch, _NTO_SIDE_CHANNEL, 0);
	int srv = ConnectAttach(0, getppid(), chid_server, _NTO_SIDE_CHANNEL, 0);
	int other = open("/dev/null", O_RDONLY); /* a connection to procnto */
	for (int step = EV_UNREG; step < EV_NSTEPS; step++) {
		struct evmsg m, r;
		memset(&m, 0, sizeof m);
		m.type = EV_STEP;
		m.step = (uint16_t)step;
		SIGEV_PULSE_INIT(&m.ev, self, SIGEV_PULSE_PRIO_INHERIT, 1, 0x10 + step);
		if (step == EV_UPD)
			m.ev.sigev_notify |= SIGEV_FLAG_UPDATEABLE;
		if (step == EV_OTHER)
			MsgRegisterEvent(&m.ev, other);
		else if (step == EV_ANY)
			MsgRegisterEvent(&m.ev, _NTO_REGEVENT_ALLOW_ANY_SERVER);
		else if (step != EV_UNREG)
			MsgRegisterEvent(&m.ev, srv);
		MsgSend(srv, &m, sizeof m, NULL, 0);
		if (step == EV_DETACHED) {
			ConnectDetach(srv); /* this process's only connection to the server */
			srv = -1;
		}
		memset(&r, 0, sizeof r);
		r.type = EV_REPORT;
		r.step = (uint16_t)step;
		for (;;) {
			struct _pulse p;
			uint64_t t = 300000000u;
			TimerTimeout(CLOCK_MONOTONIC, _NTO_TIMEOUT_RECEIVE, NULL, &t, NULL);
			if (MsgReceivePulse(ch, &p, sizeof p, NULL) == -1)
				break;
			r.got++;
			r.code = p.code;
			r.value = p.value.sival_long;
		}
		if (srv == -1)
			srv = ConnectAttach(0, getppid(), chid_server, _NTO_SIDE_CHANNEL, 0);
		MsgSend(srv, &r, sizeof r, NULL, 0);
	}
	_exit(0);
}

static void events(void) {
	setup(_NTO_CHF_UNBLOCK | _NTO_CHF_DISCONNECT);
	pid_t pid = fork();
	if (pid == 0)
		ev_client(chid);
	int rc[EV_NSTEPS], got[EV_NSTEPS], code[EV_NSTEPS];
	long long val[EV_NSTEPS];
	rcvid_t first = 0, old = 0, stale = 0;
	struct sigevent firstev, oldev;
	for (int i = 0; i < EV_NSTEPS; i++)
		rc[i] = -999, got[i] = code[i] = 0, val[i] = 0;
	memset(&firstev, 0, sizeof firstev);
	memset(&oldev, 0, sizeof oldev);
	int reported = 0, discs = 0;
	for (;;) {
		union { struct evmsg m; struct _pulse p; } u;
		struct _msg_info mi;
		rcvid_t r = recv_to(&u, sizeof u, &mi, 5000);
		if (r == -1)
			break;
		if (r == 0) {
			if (u.p.code == _PULSE_CODE_DISCONNECT) {
				ConnectDetach(u.p.scoid);
				discs++;
				if (reported == EV_NSTEPS - 1)
					break; /* the client has ended */
			}
			continue;
		}
		int s = u.m.step;
		if (s <= 0 || s >= EV_NSTEPS || (u.m.type != EV_STEP && u.m.type != EV_REPORT)) {
			MsgError(r, EINVAL);
			continue;
		}
		MsgReply(r, 0, NULL, 0);
		if (u.m.type == EV_REPORT) {
			got[s] = u.m.got;
			code[s] = u.m.code;
			val[s] = u.m.value;
			reported = s;
			continue;
		}
		/* every delivery below is made after the reply */
		struct sigevent ev = u.m.ev;
		switch (s) {
		case EV_SELF:
			first = r;
			firstev = ev;
			break;
		case EV_FIXED:
		case EV_UPD:
			ev.sigev_value.sival_long = 0x50 + s;
			break;
		case EV_OLD:
			old = r;
			oldev = ev;
			continue;
		case EV_NEXT:
			rc[EV_OLD] = MsgDeliverEvent_r(old, &oldev);
			continue;
		case EV_DETACHED:
			stale = r;
			msleep(100); /* the client detaches its connection meanwhile */
			break;
		case EV_STALE:
			rc[s] = MsgDeliverEvent_r(stale, &ev);
			continue;
		}
		rc[s] = MsgDeliverEvent_r(r, &ev);
	}
	int status;
	waitpid(pid, &status, 0);
	/* the client has ended, so try the rcvid of step EV_SELF again */
	int after = MsgDeliverEvent_r(first, &firstev);
	teardown();
	static const char *what[EV_NSTEPS] = { "", "not registered", "registered for this server",
		"registered for another server (procnto, through a descriptor of /dev/null)", "registered with _NTO_REGEVENT_ALLOW_ANY_SERVER",
		"registered; value changed by the server, no SIGEV_FLAG_UPDATEABLE", "registered with SIGEV_FLAG_UPDATEABLE; value changed by the server",
		"registered; not delivered now", "the server delivers the previous step's event with the previous step's rcvid",
		"registered; the client then detaches the only connection it has to the server, which delivers 100 ms later",
		"on a new connection: the server delivers this event with the previous step's rcvid" };
	for (int s = EV_UNREG; s < EV_NSTEPS; s++) {
		printf("  (events %d, %s: ", s, what[s]);
		if (rc[s] != -999)
			printf("MsgDeliverEvent_r -> %d; ", rc[s]);
		printf("the client received %d pulse(s)", got[s]);
		if (got[s])
			printf(", code %d value %#llx", code[s], val[s]);
		printf(")\n");
	}
	CHECK("events", rc[EV_UNREG] == EACCES && got[EV_UNREG] == 0 && rc[EV_SELF] == 0 && got[EV_SELF] == 1 && val[EV_SELF] == 0x10 + EV_SELF &&
		rc[EV_OTHER] == EACCES && got[EV_OTHER] == 0 && rc[EV_ANY] == 0 && got[EV_ANY] == 1,
		"MsgDeliverEvent_r of a pulse event to another process, after the reply: not registered -> %d (EACCES %d), %d pulses; registered for this server -> %d, %d pulse; for another server -> %d, %d pulses; for any server -> %d, %d pulse",
		rc[EV_UNREG], EACCES, got[EV_UNREG], rc[EV_SELF], got[EV_SELF], rc[EV_OTHER], got[EV_OTHER], rc[EV_ANY], got[EV_ANY]);
	CHECK("events", got[EV_FIXED] == 1 && val[EV_FIXED] == 0x10 + EV_FIXED && got[EV_UPD] == 1 && val[EV_UPD] == 0x50 + EV_UPD,
		"value changed by the server before delivery: without SIGEV_FLAG_UPDATEABLE the registered value arrives (%#llx), with it the server's (%#llx)",
		val[EV_FIXED], val[EV_UPD]);
	CHECK("events", got[EV_OLD] == 0 && rc[EV_OLD] == 0 && got[EV_NEXT] == 1 && val[EV_NEXT] == 0x10 + EV_OLD,
		"the rcvid of a message replied to earlier still delivers after the client has sent other messages (-> %d, %d pulse, value %#llx)",
		rc[EV_OLD], got[EV_NEXT], val[EV_NEXT]);
	CHECK("events", rc[EV_DETACHED] == ESRCH && got[EV_DETACHED] == 0 && rc[EV_STALE] == 0 && got[EV_STALE] == 1 && after == ESRCH && discs == 2,
		"after the client detached its only connection -> %d (ESRCH %d), %d pulses; that stale rcvid once the client has connected again -> %d, %d pulse (it reached the new connection); after the client ended -> %d",
		rc[EV_DETACHED], ESRCH, got[EV_DETACHED], rc[EV_STALE], got[EV_STALE], after);
}

int main(void) {
	setvbuf(stdout, NULL, _IOLBF, 0);
	struct sigaction sa;
	memset(&sa, 0, sizeof sa);
	sa.sa_handler = onsig;
	sigaction(SIGUSR1, &sa, NULL);
	r_convention();
	eintr_receive();
	eintr_send_blocked();
	eintr_reply_blocked(0);
	eintr_reply_blocked(_NTO_CHF_UNBLOCK);
	timeout_consumed();
	send_timeout(0);
	send_timeout(_NTO_CHF_UNBLOCK);
	destroy();
	detach();
	pulse_info();
	pulse_priority();
	kill_reply_blocked();
	name_open_fact();
	pathmgr();
	combine();
	events();
	printf("facts: %s\n", failed ? "FAIL" : "all ok");
	return failed;
}
