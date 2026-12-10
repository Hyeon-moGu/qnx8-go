/*
 * Copyright 2026 The qnx8-go Authors. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 *
 * A C client that waits for a path served by a Go resource manager
 * (package resmgr, a Pollable File) with poll(), select() or a blocking
 * read. The resmgr tests (poll_qnx_test.go) run it.
 *
 *   pollclient poll PATH MS     poll(POLLIN, MS), then read what is there
 *   pollclient select PATH MS   the same with select()
 *   pollclient read PATH        one blocking read
 *   pollclient stress PATH MS   poll(POLLIN, MS) and a non-blocking read,
 *                               again and again until the record "end".
 *                               Every "N\n" record must follow the one
 *                               before.
 *
 * Each mode prints one line. It shows what the call returned, after how
 * many milliseconds it returned and what was read.
 *
 * stress first prints a summary line with these counts:
 *
 *   - the number of records, and the first and last record
 *   - gaps
 *   - polls that timed out
 *   - polls that returned 0 more than 1000 ms after their timeout ("late")
 *
 * It then prints one line for every poll and read that held the client
 * more than 100 ms beyond what it waited for, no matter what the call
 * returned.
 * A poll that timed out waited for its timeout, and any other call waited
 * for nothing. Each line has this form:
 *
 *   wait poll|read START MS RESULT
 *
 * START is in CLOCK_REALTIME nanoseconds. The test compares these waits
 * with those of its Go readers.
 *
 * The exit status is 1 if a record was missing, and 0 otherwise.
 *
 * Build: qcc -Wall -Wextra -o pollclient pollclient.c
 */
#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <unistd.h>
#include <sys/select.h>

static long ms_since(const struct timespec *t0) {
	struct timespec t1;
	clock_gettime(CLOCK_MONOTONIC, &t1);
	return (t1.tv_sec - t0->tv_sec) * 1000 + (t1.tv_nsec - t0->tv_nsec) / 1000000;
}

/* The polls and reads of stress that held the client (note_wait). */
#define MAXWAITS 4096
static struct {
	const char *what;
	long long start; /* CLOCK_REALTIME, ns */
	long ms;
	long result;
} waits[MAXWAITS];
static int nwaits;

static long long realtime_ns(void) {
	struct timespec t;
	clock_gettime(CLOCK_REALTIME, &t);
	return (long long)t.tv_sec * 1000000000LL + t.tv_nsec;
}

/* note_wait records a call that took ms milliseconds if it held the client
   more than 100 ms beyond what it waited for. A poll that timed out (result
   0) waited for its timeout, timeout_ms. Any other call waited for nothing,
   because records come every 20 ms at most. */
static void note_wait(const char *what, long long start, long ms, long result, long timeout_ms) {
	long held = result == 0 ? ms - timeout_ms : ms;
	if (held > 100 && nwaits < MAXWAITS) {
		waits[nwaits].what = what;
		waits[nwaits].start = start;
		waits[nwaits].ms = ms;
		waits[nwaits].result = result;
		nwaits++;
	}
}

static int stress(int fd, int ms) {
	char buf[4096], line[64];
	size_t ll = 0;
	long first = -1, last = -1, n = 0, gaps = 0, timeouts = 0, late = 0, maxms = 0;
	for (;;) {
		struct pollfd p = { fd, POLLIN, 0 };
		struct timespec t0;
		long long start = realtime_ns();
		clock_gettime(CLOCK_MONOTONIC, &t0);
		int r = poll(&p, 1, ms);
		long el = ms_since(&t0);
		if (el > maxms)
			maxms = el;
		note_wait("poll", start, el, r == -1 ? -errno : r, ms);
		if (r == -1 && errno == EINTR)
			continue;
		if (r == 0) {
			timeouts++;
			if (el > ms + 1000)
				late++;
			continue;
		}
		start = realtime_ns();
		clock_gettime(CLOCK_MONOTONIC, &t0);
		ssize_t k = read(fd, buf, sizeof buf);
		note_wait("read", start, ms_since(&t0), k == -1 ? -errno : (long)k, 0);
		if (k == -1 && (errno == EAGAIN || errno == EINTR))
			continue;
		if (k <= 0) {
			printf("pollclient: read: %s\n", k == 0 ? "end of file" : strerror(errno));
			return 1;
		}
		for (ssize_t i = 0; i < k; i++) {
			if (buf[i] != '\n') {
				if (ll < sizeof line - 1)
					line[ll++] = buf[i];
				continue;
			}
			line[ll] = 0;
			ll = 0;
			if (strcmp(line, "end") == 0) {
				printf("pollclient: records %ld first %ld last %ld gaps %ld timeouts %ld late %ld longest poll %ld ms\n", n,
					first, last, gaps, timeouts, late, maxms);
				for (int j = 0; j < nwaits; j++)
					printf("wait %s %lld %ld %ld\n", waits[j].what, waits[j].start, waits[j].ms, waits[j].result);
				return gaps ? 1 : 0;
			}
			long v = strtol(line, NULL, 10);
			if (first < 0)
				first = v;
			else if (v != last + 1)
				gaps++;
			last = v;
			n++;
		}
	}
}

int main(int argc, char **argv) {
	setvbuf(stdout, NULL, _IOLBF, 0);
	if (argc < 3) {
		fprintf(stderr, "usage: pollclient poll|select PATH MS | read PATH | stress PATH MS\n");
		return 2;
	}
	const char *mode = argv[1];
	int ms = argc > 3 ? atoi(argv[3]) : 0;
	int fd = open(argv[2], strcmp(mode, "read") == 0 ? O_RDONLY : O_RDONLY | O_NONBLOCK);
	if (fd == -1) {
		printf("pollclient: open %s: %s\n", argv[2], strerror(errno));
		return 1;
	}
	if (strcmp(mode, "stress") == 0)
		return stress(fd, ms);
	char buf[256];
	struct timespec t0;
	clock_gettime(CLOCK_MONOTONIC, &t0);
	int r;
	if (strcmp(mode, "poll") == 0) {
		struct pollfd p = { fd, POLLIN, 0 };
		r = poll(&p, 1, ms);
		printf("pollclient: poll -> %d, revents %#x, after %ld ms", r, (unsigned)p.revents, ms_since(&t0));
	} else if (strcmp(mode, "select") == 0) {
		fd_set rs;
		FD_ZERO(&rs);
		FD_SET(fd, &rs);
		struct timeval tv = { ms / 1000, (ms % 1000) * 1000 };
		r = select(fd + 1, &rs, NULL, NULL, &tv);
		printf("pollclient: select -> %d, readable %d, after %ld ms", r, r > 0 && FD_ISSET(fd, &rs), ms_since(&t0));
	} else if (strcmp(mode, "read") == 0) {
		r = 1;
		printf("pollclient: blocking read");
	} else {
		fprintf(stderr, "pollclient: unknown mode %s\n", mode);
		return 2;
	}
	if (r > 0) {
		ssize_t k = read(fd, buf, sizeof buf - 1);
		if (k >= 0) {
			buf[k] = 0;
			if (k > 0 && buf[k - 1] == '\n')
				buf[--k] = 0;
		}
		printf("; read -> %zd %s%s%s after %ld ms\n", k, k >= 0 ? "\"" : "(", k >= 0 ? buf : strerror(errno), k >= 0 ? "\"" : ")",
			ms_since(&t0));
	} else
		printf("\n");
	close(fd);
	return 0;
}
