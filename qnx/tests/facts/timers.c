/* Facts:
 *   - setitimer supports only ITIMER_REAL.
 *   - The clock resolution is 1 ms, and usleep(3) sleeps about 1 ms.
 *   - getrusage reports ru_maxrss 0. */
#include <errno.h>
#include <stdio.h>
#include <string.h>
#include <sys/resource.h>
#include <sys/time.h>
#include <time.h>
#include <unistd.h>

static double now(void) {
	struct timespec t;
	clock_gettime(CLOCK_MONOTONIC, &t);
	return t.tv_sec + t.tv_nsec / 1e9;
}

int main(void) {
	struct itimerval it = {{0, 0}, {0, 0}};
	int which[] = {ITIMER_REAL, ITIMER_VIRTUAL, ITIMER_PROF};
	const char *name[] = {"ITIMER_REAL", "ITIMER_VIRTUAL", "ITIMER_PROF"};
	for (int i = 0; i < 3; i++)
		printf("setitimer(%s): %s\n", name[i],
		       setitimer(which[i], &it, NULL) < 0 ? strerror(errno) : "ok");

	clockid_t c[] = {CLOCK_REALTIME, CLOCK_MONOTONIC, CLOCK_THREAD_CPUTIME_ID};
	const char *cn[] = {"CLOCK_REALTIME", "CLOCK_MONOTONIC", "CLOCK_THREAD_CPUTIME_ID"};
	for (int i = 0; i < 3; i++) {
		struct timespec r;
		clock_getres(c[i], &r);
		printf("clock_getres(%s): %ld ns\n", cn[i], r.tv_nsec);
	}

	double t0 = now();
	for (int i = 0; i < 100; i++)
		usleep(3);
	printf("usleep(3): %.3f ms per call (average of 100)\n", (now() - t0) * 10);

	struct rusage ru;
	getrusage(RUSAGE_SELF, &ru);
	printf("getrusage: ru_maxrss %ld\n", ru.ru_maxrss);
	return 0;
}
