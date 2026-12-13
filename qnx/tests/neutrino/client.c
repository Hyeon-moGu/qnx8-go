/*
 * Copyright 2026 The qnx8-go Authors. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 *
 * An ordinary C client for the request and reply protocol of
 * qnx/neutrino/examples/msgserver (a Go server) and of server.c here:
 *
 *   request = uint16 type, then the payload
 *   0x201 upper      status len(payload), data the payload upper-cased
 *   0x202 stats      status 0, data uint64 messages served, uint64 pulses
 *   0x203 quit       status 0, and the server exits
 *   0x204 subscribe  at offset 8 a struct sigevent, registered for the
 *                    server with MsgRegisterEvent. The status is 0. The
 *                    server keeps the event and the rcvid of the message
 *                    until the client disconnects.
 *   0x205 notify     at offset 8 an int64 value. The server delivers every
 *                    kept event with MsgDeliverEvent and that value. The
 *                    value arrives if the event is updateable. The status
 *                    is the number of events delivered.
 *
 * The client checks every reply byte for byte. It runs these steps:
 *
 *   - find the server with name_open
 *   - send pulses with MsgSendPulse
 *   - subscribe to the server and have it deliver three events
 *   - measure the round-trip time of 10000 small requests, unless
 *     -nolatency is given
 *   - send quit
 *
 * It prints one line per step and exits 1 at the first mismatch.
 *
 * Usage: client [-nolatency] [NAME]   (default go-msg-demo)
 */
#include <ctype.h>
#include <errno.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <sys/dispatch.h>
#include <sys/neutrino.h>

enum { MSG_UPPER = 0x201, MSG_STATS = 0x202, MSG_QUIT = 0x203, MSG_SUBSCRIBE = 0x204, MSG_NOTIFY = 0x205, MSG_UNKNOWN = 0x2ff };

static int coid;

static void fail(const char *step, const char *why) {
	printf("client: %s: FAIL: %s\n", step, why);
	exit(1);
}

/* upper sends payload with MSG_UPPER and checks status and reply. */
static void upper(const char *step, const char *payload, size_t n) {
	char *msg = malloc(n + 2), *want = malloc(n + 1), *got = malloc(n + 1);
	uint16_t type = MSG_UPPER;
	memcpy(msg, &type, 2);
	memcpy(msg + 2, payload, n);
	for (size_t i = 0; i < n; i++)
		want[i] = (char)toupper((unsigned char)payload[i]);
	memset(got, 0, n + 1);
	long st = MsgSend(coid, msg, n + 2, got, n);
	if (st == -1)
		fail(step, strerror(errno));
	if (st != (long)n)
		fail(step, "wrong status");
	if (memcmp(got, want, n) != 0)
		fail(step, "reply differs");
	printf("client: %s: ok (%zu bytes, status %ld, reply matches byte for byte)\n", step, n, st);
	free(msg);
	free(want);
	free(got);
}

static void stats(uint64_t *served, uint64_t *pulses) {
	uint16_t type = MSG_STATS;
	uint64_t r[2] = { 0, 0 };
	if (MsgSend(coid, &type, sizeof type, r, sizeof r) == -1)
		fail("stats", strerror(errno));
	*served = r[0];
	*pulses = r[1];
}

/* subscribe subscribes to the server with a pulse event to a channel of
 * this process, asks the server three times to notify, and checks each
 * pulse. */
static void subscribe(void) {
	int ch = ChannelCreate(0);
	int self = ConnectAttach(0, 0, ch, _NTO_SIDE_CHANNEL, 0);
	if (ch == -1 || self == -1)
		fail("subscribe", strerror(errno));
	struct {
		uint16_t type;
		uint16_t zero[3];
		struct sigevent ev;
	} s;
	memset(&s, 0, sizeof s);
	s.type = MSG_SUBSCRIBE;
	SIGEV_PULSE_INIT(&s.ev, self, SIGEV_PULSE_PRIO_INHERIT, 7, 0);
	s.ev.sigev_notify |= SIGEV_FLAG_UPDATEABLE; /* the server chooses the value */
	if (MsgRegisterEvent(&s.ev, coid) == -1)
		fail("subscribe: MsgRegisterEvent", strerror(errno));
	if (MsgSend(coid, &s, sizeof s, NULL, 0) == -1)
		fail("subscribe", strerror(errno));
	for (int i = 1; i <= 3; i++) {
		struct {
			uint16_t type;
			uint16_t zero[3];
			int64_t value;
		} n = { MSG_NOTIFY, { 0, 0, 0 }, 1000 + i };
		long st = MsgSend(coid, &n, sizeof n, NULL, 0);
		if (st < 1)
			fail("notify", st == -1 ? strerror(errno) : "no event delivered");
		struct _pulse p;
		uint64_t t = 2000000000u;
		TimerTimeout(CLOCK_MONOTONIC, _NTO_TIMEOUT_RECEIVE, NULL, &t, NULL);
		if (MsgReceivePulse(ch, &p, sizeof p, NULL) == -1)
			fail("notify", "no pulse within 2 s");
		if (p.code != 7 || p.value.sival_long != 1000 + i)
			fail("notify", "wrong pulse");
	}
	printf("client: subscribe: ok (3 events delivered by the server after its reply to the subscription, values 1001-1003)\n");
	MsgUnregisterEvent(&s.ev);
	ConnectDetach(self);
	ChannelDestroy(ch);
}

static int cmp(const void *a, const void *b) {
	long x = *(const long *)a, y = *(const long *)b;
	return x < y ? -1 : x > y;
}

int main(int argc, char **argv) {
	setvbuf(stdout, NULL, _IOLBF, 0);
	int latency = 1;
	if (argc > 1 && strcmp(argv[1], "-nolatency") == 0) {
		latency = 0;
		argc--;
		argv++;
	}
	const char *name = argc > 1 ? argv[1] : "go-msg-demo";
	coid = name_open(name, 0);
	if (coid == -1) {
		printf("client: name_open(%s): FAIL: %s\n", name, strerror(errno));
		return 1;
	}
	printf("client: name_open(%s): ok (coid %#x)\n", name, coid);

	upper("upper", "hello from c", 12);
	upper("upper empty", "", 0);
	char big[6000];
	for (size_t i = 0; i < sizeof big; i++)
		big[i] = "abcdefghijklmnopqrstuvwxyz0123456789"[i % 36];
	upper("upper 6000 bytes (longer than the server's receive buffer)", big, sizeof big);

	/* The server may have had other clients, so compare with its counts now. */
	uint64_t served0, pulses0, served = 0, pulses = 0;
	stats(&served0, &pulses0);
	for (int i = 1; i <= 3; i++)
		if (MsgSendPulse(coid, -1, i, 100 + i) == -1)
			fail("pulse", strerror(errno));
	printf("client: MsgSendPulse x3 (codes 1-3): ok\n");

	/* The pulses are queued, and the server counts them when it receives them. */
	for (int i = 0; i < 100; i++) {
		stats(&served, &pulses);
		if (pulses >= pulses0 + 3)
			break;
		struct timespec ts = { 0, 10000000 };
		nanosleep(&ts, NULL);
	}
	if (pulses != pulses0 + 3 || served <= served0)
		fail("stats", "unexpected counts");
	printf("client: stats: ok (server counts %llu messages served, %llu pulses received; +3 pulses since this client's first stats request)\n",
		(unsigned long long)served, (unsigned long long)pulses);

	uint16_t unknown = MSG_UNKNOWN;
	if (MsgSend(coid, &unknown, sizeof unknown, NULL, 0) != -1 || errno != ENOSYS)
		fail("unknown request", "want ENOSYS");
	printf("client: unknown request: ok (ENOSYS)\n");

	subscribe();

	if (latency) {
		enum { N = 10000 };
		static long ns[N];
		char msg[16] = { 0x01, 0x02, 'p', 'i', 'n', 'g' }, reply[16];
		for (int i = 0; i < N; i++) {
			struct timespec t0, t1;
			clock_gettime(CLOCK_MONOTONIC, &t0);
			if (MsgSend(coid, msg, sizeof msg, reply, sizeof reply) != (long)sizeof msg - 2)
				fail("latency", "bad reply");
			clock_gettime(CLOCK_MONOTONIC, &t1);
			ns[i] = (t1.tv_sec - t0.tv_sec) * 1000000000L + (t1.tv_nsec - t0.tv_nsec);
		}
		qsort(ns, N, sizeof ns[0], cmp);
		printf("client: latency: ok (%d round trips of 16 bytes: median %.2f us, p99 %.2f us)\n", N, ns[N / 2] / 1e3, ns[N * 99 / 100] / 1e3);
	}

	uint16_t quit = MSG_QUIT;
	long st = MsgSend(coid, &quit, sizeof quit, NULL, 0);
	if (st != 0)
		fail("quit", st == -1 ? strerror(errno) : "wrong status");
	printf("client: quit: ok\n");
	name_close(coid);
	return 0;
}
