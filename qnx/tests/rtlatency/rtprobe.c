/* rtprobe measures how late a periodic real-time thread wakes up.
 *
 * Usage: rtprobe [-p PRIORITY] [-u PERIOD_US] [-s SECONDS] [-l LABEL] [-t TOLERANCE_NS]
 *
 * A thread with the policy SCHED_FIFO and the given priority (default
 * 60) sleeps until an absolute time on CLOCK_MONOTONIC, once per period
 * (default 1000 microseconds), for the given time (default 10 seconds).
 * After each sleep it reads the clock. The lateness of a wake-up is the
 * time read minus the time asked for. The program prints the number of
 * wake-ups and the least, median, 99th percentile, 99.9th percentile
 * and greatest lateness in microseconds, on one line that starts with
 * the label.
 *
 * rtprobe.c is also compiled into the Go program rtgo, which calls
 * rtprobe_run from a goroutine. The thread is then a C thread of a Go
 * process. */
#include <errno.h>
#include <pthread.h>
#include <sched.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/neutrino.h>
#include <sys/siginfo.h>
#include <time.h>
#include <unistd.h>

struct probe {
	int priority;
	long period_us;
	long count;
	long tolerance_ns;
	uint32_t *late; /* nanoseconds, at most UINT32_MAX */
	int err;
};

static int cmp(const void *a, const void *b)
{
	uint32_t x = *(const uint32_t *)a, y = *(const uint32_t *)b;
	return x < y ? -1 : x > y;
}

static void *loop(void *arg)
{
	struct probe *p = arg;
	struct timespec next, now;

	struct sigevent ev;
	struct itimerspec its = {{0, 0}, {0, 0}};
	struct _pulse pulse;
	timer_t timer;
	int chid = ChannelCreate(_NTO_CHF_PRIVATE);
	int coid = ConnectAttach(0, 0, chid, _NTO_SIDE_CHANNEL, 0);

	SIGEV_PULSE_INIT(&ev, coid, p->priority, 1, 0);
	if (chid < 0 || coid < 0 || timer_create(CLOCK_MONOTONIC, &ev, &timer) != 0) {
		p->err = errno;
		return 0;
	}
	if (p->tolerance_ns > 0) {
		its.it_value.tv_nsec = p->tolerance_ns;
		if (timer_settime(timer, TIMER_TOLERANCE, &its, 0) != 0) {
			p->err = errno;
			return 0;
		}
	}
	clock_gettime(CLOCK_MONOTONIC, &next);
	for (long i = 0; i < p->count; i++) {
		next.tv_nsec += p->period_us * 1000;
		while (next.tv_nsec >= 1000000000) {
			next.tv_nsec -= 1000000000;
			next.tv_sec++;
		}
		its.it_value = next;
		if (timer_settime(timer, TIMER_ABSTIME, &its, 0) != 0 || MsgReceivePulse(chid, &pulse, sizeof pulse, 0) != 0) {
			p->err = errno;
			return 0;
		}
		clock_gettime(CLOCK_MONOTONIC, &now);
		int64_t d = (int64_t)(now.tv_sec - next.tv_sec) * 1000000000 + (now.tv_nsec - next.tv_nsec);
		if (d < 0)
			d = 0;
		p->late[i] = d > UINT32_MAX ? UINT32_MAX : (uint32_t)d;
	}
	return 0;
}

/* rtprobe_run runs the measurement and prints the result line. It
 * returns 0, or an error number. */
int rtprobe_run(const char *label, int priority, long period_us, long seconds, long tolerance_ns)
{
	struct probe p = {priority, period_us, seconds * 1000000 / period_us, tolerance_ns, 0, 0};
	struct sched_param sp = {0};
	pthread_attr_t attr;
	pthread_t t;
	int rc;

	p.late = calloc(p.count, sizeof *p.late);
	if (p.late == 0)
		return ENOMEM;
	memset(p.late, 0xff, p.count * sizeof *p.late); /* touches every page before the measurement */
	sp.sched_priority = priority;
	pthread_attr_init(&attr);
	pthread_attr_setinheritsched(&attr, PTHREAD_EXPLICIT_SCHED);
	pthread_attr_setschedpolicy(&attr, SCHED_FIFO);
	pthread_attr_setschedparam(&attr, &sp);
	rc = pthread_create(&t, &attr, loop, &p);
	pthread_attr_destroy(&attr);
	if (rc != 0)
		return rc;
	pthread_join(t, 0);
	if (p.err != 0)
		return p.err;
	qsort(p.late, p.count, sizeof *p.late, cmp);
	printf("%s: SCHED_FIFO priority %d, period %ld us, %ld wake-ups, lateness in us: min %.1f median %.1f p99 %.1f p99.9 %.1f max %.1f\n",
	       label, priority, period_us, p.count,
	       p.late[0] / 1e3, p.late[p.count / 2] / 1e3, p.late[p.count * 99 / 100] / 1e3,
	       p.late[p.count * 999 / 1000] / 1e3, p.late[p.count - 1] / 1e3);
	fflush(stdout);
	free(p.late);
	return 0;
}

#ifndef RTPROBE_NO_MAIN
int main(int argc, char **argv)
{
	const char *label = "rtprobe";
	int priority = 60, c, rc;
	long period_us = 1000, seconds = 10, tolerance_ns = 0;

	while ((c = getopt(argc, argv, "p:u:s:l:t:")) != -1) {
		switch (c) {
		case 'p': priority = atoi(optarg); break;
		case 'u': period_us = atol(optarg); break;
		case 's': seconds = atol(optarg); break;
		case 'l': label = optarg; break;
		case 't': tolerance_ns = atol(optarg); break;
		default:
			fprintf(stderr, "usage: rtprobe [-p PRIORITY] [-u PERIOD_US] [-s SECONDS] [-l LABEL] [-t TOLERANCE_NS]\n");
			return 2;
		}
	}
	if (period_us <= 0 || seconds <= 0) {
		fprintf(stderr, "rtprobe: the period and the time must be positive\n");
		return 2;
	}
	rc = rtprobe_run(label, priority, period_us, seconds, tolerance_ns);
	if (rc != 0) {
		fprintf(stderr, "rtprobe: %s\n", strerror(rc));
		return 1;
	}
	return 0;
}
#endif
