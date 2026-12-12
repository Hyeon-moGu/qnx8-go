/* CPU-time timers of busy threads, armed as the Go runtime arms them for
 * CPU profiling: each thread has a timer on CLOCK_THREAD_CPUTIME_ID with
 * SIGEV_SIGNAL_THREAD that sends it SIGPROF every 10 ms of its CPU time.
 *
 * 1, 2 and 4 threads spin for 5 s each. For every round the program
 * prints the CPU time of the threads, the CPU time of the process as
 * getrusage reports it, the number of expirations that CPU time calls
 * for, the signals that arrived and the expirations that
 * timer_getoverrun reports as merged. The handler also reads the CPU
 * time of its thread, and the program prints how often one, two and
 * more periods of CPU time lay between two signals. A last round of 4
 * threads has a period of 20 ms.
 *
 * TestCPUProfileMultithreadMagnitude of runtime/pprof compares the same
 * two things: the samples of a CPU profile, one per signal, with the CPU
 * time of getrusage. The program checks the platform, not Go. It ends
 * with status 0 whatever the numbers are. */
#include <pthread.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/resource.h>
#include <time.h>

#define SECONDS 5.0
#define MAXTHREADS 4

static long period_ns;
static volatile unsigned long sink;
static __thread timer_t mytimer;
static __thread volatile long nsig, nover;
static __thread double last;
static __thread long gaps[3]; /* one period, two, three or more */

struct res {
	double cpu;
	long sig, over;
	long gaps[3];
};

static double now(clockid_t id) {
	struct timespec ts;

	if (clock_gettime(id, &ts) != 0) {
		perror("clock_gettime");
		exit(1);
	}
	return ts.tv_sec + ts.tv_nsec / 1e9;
}

static double rusage_now(void) {
	struct rusage ru;

	getrusage(RUSAGE_SELF, &ru);
	return ru.ru_utime.tv_sec + ru.ru_utime.tv_usec / 1e6 +
	    ru.ru_stime.tv_sec + ru.ru_stime.tv_usec / 1e6;
}

static void onprof(int sig) {
	struct timespec ts;
	double t;
	int o, k;

	(void)sig;
	nsig++;
	o = timer_getoverrun(mytimer);
	if (o > 0)
		nover += o;
	clock_gettime(CLOCK_THREAD_CPUTIME_ID, &ts);
	t = ts.tv_sec + ts.tv_nsec / 1e9;
	k = (int)((t - last) / (period_ns / 1e9) + 0.5);
	last = t;
	gaps[k < 2 ? 0 : k == 2 ? 1 : 2]++;
}

static void *spin(void *arg) {
	struct res *r = arg;
	struct sigevent sev;
	struct itimerspec its;
	unsigned long x = 1;
	double c0, t0;

	memset(&sev, 0, sizeof sev);
	sev.sigev_notify = SIGEV_SIGNAL_THREAD;
	sev.sigev_signo = SIGPROF;
	if (timer_create(CLOCK_THREAD_CPUTIME_ID, &sev, &mytimer) != 0) {
		perror("timer_create");
		exit(1);
	}
	memset(&its, 0, sizeof its);
	its.it_interval.tv_nsec = period_ns;
	its.it_value = its.it_interval;
	nsig = nover = 0;
	memset(gaps, 0, sizeof gaps);
	c0 = now(CLOCK_THREAD_CPUTIME_ID);
	last = c0;
	if (timer_settime(mytimer, 0, &its, NULL) != 0) {
		perror("timer_settime");
		exit(1);
	}
	t0 = now(CLOCK_MONOTONIC);
	while (now(CLOCK_MONOTONIC) - t0 < SECONDS) {
		for (int i = 0; i < 100000; i++)
			x = x * 6364136223846793005UL + 1442695040888963407UL;
		sink += x;
	}
	memset(&its, 0, sizeof its);
	timer_settime(mytimer, 0, &its, NULL);
	r->cpu = now(CLOCK_THREAD_CPUTIME_ID) - c0;
	r->sig = nsig;
	r->over = nover;
	memcpy(r->gaps, gaps, sizeof gaps);
	timer_delete(mytimer);
	return NULL;
}

static void round_of(int n, int period_ms) {
	pthread_t th[MAXTHREADS];
	struct res r[MAXTHREADS];
	double cpu = 0, want, wall, ru;
	long sig = 0, over = 0, g[3] = {0, 0, 0};

	period_ns = period_ms * 1000000L;
	wall = now(CLOCK_MONOTONIC);
	ru = rusage_now();
	for (int i = 0; i < n; i++) {
		if (pthread_create(&th[i], NULL, spin, &r[i]) != 0) {
			perror("pthread_create");
			exit(1);
		}
	}
	for (int i = 0; i < n; i++) {
		pthread_join(th[i], NULL);
		cpu += r[i].cpu;
		sig += r[i].sig;
		over += r[i].over;
		for (int k = 0; k < 3; k++)
			g[k] += r[i].gaps[k];
	}
	wall = now(CLOCK_MONOTONIC) - wall;
	ru = rusage_now() - ru;
	want = cpu / (period_ns / 1e9);
	printf("%d thread%s for %.2f s, period %d ms: CPU time of the threads %.2f s, of the process by getrusage %.2f s\n",
	    n, n == 1 ? "" : "s", wall, period_ms, cpu, ru);
	printf("   expirations that CPU time calls for %.0f, signals delivered %ld (%.1f%%), overruns reported %ld\n",
	    want, sig, 100 * sig / want, over);
	printf("   CPU time between two signals: one period %ld times, two periods %ld, more %ld\n",
	    g[0], g[1], g[2]);
}

int main(void) {
	struct sigaction sa;

	memset(&sa, 0, sizeof sa);
	sa.sa_handler = onprof;
	sigaction(SIGPROF, &sa, NULL);
	round_of(1, 10);
	round_of(2, 10);
	round_of(4, 10);
	round_of(4, 10);
	round_of(4, 20);
	return 0;
}
