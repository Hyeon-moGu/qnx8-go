/* Facts about how finely the clocks advance and how long sleeps take:
 *  - clock_getres reports 1 ms (timers.c), but that does not say whether
 *    clock_gettime values move in 1 ms steps or finer. The nanotime and
 *    walltime of Go, trace timestamps and timer granularity depend on the
 *    step. So the program calls clock_gettime a million times in a row
 *    per clock. It counts the distinct values and the steps backwards.
 *  - ClockCycles() and the cycles_per_sec of the syspage are the native
 *    free-running counter of QNX. The program shows its frequency and
 *    checks it against CLOCK_MONOTONIC.
 *  - The crash path of the Go runtime calls usleep with one second or
 *    more, which POSIX allows to fail with EINVAL. The program calls
 *    usleep and nanosleep with 999999, 1000000 and 1500000 us.
 *  - The program shows the mean time that nanosleep of 1 us, 100 us and
 *    1 ms takes. */
#include <errno.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/neutrino.h>
#include <sys/syspage.h>
#include <time.h>
#include <unistd.h>

#define E(x) {x, #x}
static const struct {
	int e;
	const char *name;
} errs[] = {E(EPERM), E(EINTR), E(EINVAL), E(EFAULT), E(ENOSYS), E(ENOTSUP)};

static const char *ename(int e) {
	static char buf[32];
	for (size_t i = 0; i < sizeof errs / sizeof errs[0]; i++)
		if (errs[i].e == e)
			return errs[i].name;
	snprintf(buf, sizeof buf, "errno %d", e);
	return buf;
}

static int64_t nsof(clockid_t c) {
	struct timespec t;
	clock_gettime(c, &t);
	return (int64_t)t.tv_sec * 1000000000 + t.tv_nsec;
}

static int64_t mono(void) { return nsof(CLOCK_MONOTONIC); }

#define NCALLS 1000000	/* clock_gettime calls in a row per clock */

static void step(clockid_t c, const char *name) {
	struct timespec r;
	if (clock_getres(c, &r) < 0)
		printf("clock_getres(%s): failed, %s (%s)\n", name, ename(errno), strerror(errno));
	else
		printf("clock_getres(%s): %lld ns\n", name, (long long)r.tv_sec * 1000000000 + r.tv_nsec);

	int64_t prev = nsof(c), distinct = 1, back = 0;
	for (int i = 1; i < NCALLS; i++) {
		int64_t v = nsof(c);
		if (v != prev) {
			distinct++;
			if (v < prev)
				back++;
			prev = v;
		}
	}
	printf("clock_gettime(%s) called %d times in a row: %lld distinct values, %lld steps backwards\n",
	       name, NCALLS, (long long)distinct, (long long)back);
}

static void cycles(void) {
	uint64_t cps = SYSPAGE_ENTRY(qtime)->cycles_per_sec;
	printf("SYSPAGE_ENTRY(qtime)->cycles_per_sec: %llu Hz\n", (unsigned long long)cps);

	int64_t t0 = mono();
	uint64_t c0 = ClockCycles();
	while (mono() - t0 < 200000000)
		;
	int64_t t1 = mono();
	uint64_t c1 = ClockCycles();
	printf("ClockCycles() advanced %llu cycles in %.3f ms of CLOCK_MONOTONIC: %.0f Hz\n",
	       (unsigned long long)(c1 - c0), (t1 - t0) / 1e6, (c1 - c0) * 1e9 / (t1 - t0));
}

static void longsleeps(void) {
	unsigned us[] = {999999, 1000000, 1500000};
	for (int i = 0; i < 3; i++) {
		errno = 0;
		int64_t t0 = mono();
		int r = usleep(us[i]);
		int e = errno;
		double el = (mono() - t0) / 1e6;
		if (r < 0)
			printf("usleep(%u): returned %d, %s (%s), elapsed %.1f ms\n", us[i], r, ename(e), strerror(e), el);
		else
			printf("usleep(%u): returned %d, elapsed %.1f ms\n", us[i], r, el);
	}
	for (int i = 0; i < 3; i++) {
		struct timespec ts = {us[i] / 1000000, (long)(us[i] % 1000000) * 1000};
		int64_t t0 = mono();
		int r = nanosleep(&ts, NULL);
		int e = errno;
		double el = (mono() - t0) / 1e6;
		if (r < 0)
			printf("nanosleep(%u us): returned %d, %s (%s), elapsed %.1f ms\n", us[i], r, ename(e), strerror(e), el);
		else
			printf("nanosleep(%u us): returned %d, elapsed %.1f ms\n", us[i], r, el);
	}
}

static void shortsleeps(void) {
	long us[] = {1, 100, 1000};
	for (int i = 0; i < 3; i++) {
		struct timespec ts = {0, us[i] * 1000};
		int64_t min = INT64_MAX, max = 0, sum = 0;
		int fails = 0;
		for (int k = 0; k < 100; k++) {
			int64_t t0 = mono();
			if (nanosleep(&ts, NULL) < 0)
				fails++;
			int64_t d = mono() - t0;
			sum += d;
			if (d < min)
				min = d;
			if (d > max)
				max = d;
		}
		printf("nanosleep(%ld us) x100: mean %.1f us, smallest %.1f us, largest %.1f us, %d calls failed\n",
		       us[i], sum / 100 / 1e3, min / 1e3, max / 1e3, fails);
	}
}

int main(void) {
	step(CLOCK_MONOTONIC, "CLOCK_MONOTONIC");
	step(CLOCK_REALTIME, "CLOCK_REALTIME");
	cycles();
	longsleeps();
	shortsleeps();
	return 0;
}
