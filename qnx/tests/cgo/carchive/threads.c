/* A C program whose own threads call Go at the same time. The Go runtime
 * did not create these threads. GoWork allocates, starts a goroutine and
 * asks for a collection now and then, so collections run while other C
 * threads are inside Go.
 *   - 8 threads make 2000 calls each, the main thread too
 *   - the threads exit, and a second set of 8 threads does the same
 *   - a thread with a 64 KB stack calls Go
 *   - a detached thread calls Go and exits by itself
 * Every result is checked. It exits with status 1 if a check failed. */
#include <pthread.h>
#include <stdio.h>
#include <stdlib.h>
#include <unistd.h>

#include "libgolib.h"

#define NTHREADS 8
#define NCALLS 2000

static int failed;

static void check(const char *what, int ok) {
	printf("%s: %s\n", ok ? "ok" : "FAIL", what);
	if (!ok)
		failed = 1;
}

/* work makes NCALLS calls and returns the number of wrong results. */
static void *work(void *arg) {
	int id = (int)(long)arg;
	long bad = 0;
	for (int i = 0; i < NCALLS; i++) {
		int n = 1 + (i + id) % 200;
		if (GoWork(id, n) != (long)n * (n + 1) / 2)
			bad++;
	}
	return (void *)bad;
}

/* generation runs NTHREADS threads and the calling thread through work
 * and returns the number of wrong results. */
static long generation(int base) {
	pthread_t t[NTHREADS];
	long bad = 0;
	for (int i = 0; i < NTHREADS; i++)
		if (pthread_create(&t[i], NULL, work, (void *)(long)(base + i)) != 0) {
			perror("pthread_create");
			exit(1);
		}
	bad += (long)work((void *)(long)(base + NTHREADS));
	for (int i = 0; i < NTHREADS; i++) {
		void *r;
		pthread_join(t[i], &r);
		bad += (long)r;
	}
	return bad;
}

static volatile int detached_done;

static void *detached(void *arg) {
	if (GoWork(99, 100) == 5050)
		detached_done = 1;
	else
		detached_done = -1;
	return NULL;
}

int main(void) {
	unsigned gc0 = GoNumGC();
	long bad = generation(0);
	printf("first set: %d threads and main, %d calls each, %ld wrong results\n", NTHREADS, NCALLS, bad);
	check("calls from 8 C threads and main at the same time", bad == 0);

	bad = generation(100);
	printf("second set, after the first threads exited: %ld wrong results\n", bad);
	check("calls from a second set of C threads", bad == 0);

	pthread_attr_t attr;
	pthread_t t;
	void *r = (void *)1L;
	pthread_attr_init(&attr);
	pthread_attr_setstacksize(&attr, 64 * 1024);
	int err = pthread_create(&t, &attr, work, (void *)200L);
	if (err == 0)
		pthread_join(t, &r);
	check("calls from a C thread with a 64 KB stack", err == 0 && r == NULL);

	pthread_attr_setdetachstate(&attr, PTHREAD_CREATE_DETACHED);
	err = pthread_create(&t, &attr, detached, NULL);
	for (int i = 0; err == 0 && i < 3000 && !detached_done; i++)
		usleep(10000);
	check("a call from a detached C thread", err == 0 && detached_done == 1);

	unsigned gc1 = GoNumGC();
	printf("collections while the threads ran: %u\n", gc1 - gc0);
	check("the Go side collected garbage during the calls", gc1 - gc0 >= 100);

	printf("%s\n", failed ? "FAIL" : "PASS");
	return failed;
}
