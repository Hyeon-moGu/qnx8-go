/* Facts about the per-thread CPU profiling timer as the Go runtime creates
 * it in setThreadCPUProfiler (os_qnx.go). The runtime calls
 * timer_create(CLOCK_THREAD_CPUTIME_ID) with SIGEV_SIGNAL_THREAD and
 * SIGPROF.
 *  - Lifetime: the timer is not deleted when the thread that created it
 *    exits, armed or not. Another thread can still read it with
 *    timer_gettime and delete it with timer_delete. timer_settime on it
 *    fails with EINVAL, and it delivers nothing. After timer_delete, the
 *    next timer_create returns the same id.
 *  - Delivery: the timer counts the CPU time of the thread that created
 *    it. SIGEV_SIGNAL_THREAD sends its signal to the thread that last
 *    called timer_settime on it. A timer created by A and armed by B
 *    fires in B while A burns CPU, and never while B burns CPU. A timer
 *    created and armed by A fires in A until B arms it again. It then
 *    fires in B, still on the CPU time of A.
 *  - Limits: a thread can hold one CPU-time timer at a time. This holds
 *    for CLOCK_THREAD_CPUTIME_ID with either notification, and for
 *    CLOCK_PROCESS_CPUTIME_ID. The second timer_create fails with EAGAIN.
 *    Other threads can each create one while a thread holds one.
 *    RLIMIT_TIMERS_NP is unlimited, and 4000 CLOCK_MONOTONIC timers are
 *    created without failure.
 * So a C thread that takes an extra M must not keep the timer that
 * another thread created for that M. A C thread that already holds a
 * CPU-time timer makes the timer_create of the runtime fail.
 * The program exits 1 when an observation differs from these facts. */
#include <errno.h>
#include <pthread.h>
#include <semaphore.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/resource.h>
#include <time.h>
#include <unistd.h>

static int bad;

static void fail(const char *what) {
	printf("  FACT DIFFERS: %s\n", what);
	bad = 1;
}

static const char *ret(int r, int e) {
	static char buf[4][64];
	static int k;
	k = (k + 1) & 3;
	if (r == 0)
		snprintf(buf[k], sizeof buf[k], "0");
	else
		snprintf(buf[k], sizeof buf[k], "-1, errno %d (%s)", e,
			 e == EINVAL ? "EINVAL" : e == ESRCH ? "ESRCH" : e == EAGAIN ? "EAGAIN" : e == ENOMEM ? "ENOMEM" : strerror(e));
	return buf[k];
}

static void msleep(int ms) {
	struct timespec ts = {ms / 1000, (long)(ms % 1000) * 1000000};
	while (nanosleep(&ts, &ts) == -1 && errno == EINTR)
		;
}

static double cputime(void) {
	struct timespec t;
	clock_gettime(CLOCK_THREAD_CPUTIME_ID, &t);
	return t.tv_sec + t.tv_nsec / 1e9;
}

static void burn(double sec) {
	double t0 = cputime();
	while (cputime() - t0 < sec)
		;
}

/* SIGPROF counts per thread id. QNX thread ids are small integers. */
enum { MAXTID = 256 };
static volatile int prof[MAXTID];

static void onprof(int sig) {
	(void)sig;
	int t = (int)pthread_self();
	prof[t < MAXTID ? t : 0]++;
}

static int runtime_timer(timer_t *id) {
	struct sigevent sev;
	memset(&sev, 0, sizeof sev);
	sev.sigev_notify = SIGEV_SIGNAL_THREAD;
	sev.sigev_signo = SIGPROF;
	return timer_create(CLOCK_THREAD_CPUTIME_ID, &sev, id);
}

static int arm(timer_t id, int hz) {
	struct itimerspec its;
	memset(&its, 0, sizeof its);
	if (hz) {
		its.it_interval.tv_nsec = 1000000000L / hz;
		its.it_value = its.it_interval;
	}
	return timer_settime(id, 0, &its, NULL);
}

/* ---- lifetime ---- */

static timer_t a_id;
static int a_arm;

static void *thrA(void *a) {
	int r = runtime_timer(&a_id);
	if (r != 0)
		printf("thread A: timer_create failed: %s\n", strerror(errno));
	else if (a_arm) {
		arm(a_id, 100);
		burn(0.05);
	}
	return a;
}

static void lifetime(int armed) {
	pthread_t t;
	a_arm = armed;
	memset((void *)prof, 0, sizeof prof);
	pthread_create(&t, NULL, thrA, NULL);
	pthread_join(t, NULL);
	int a_tid = (int)t;
	printf("timer %d created in thread A (tid %d)%s; A exited without timer_delete and was joined\n", a_id, a_tid,
	       armed ? ", armed at 100 Hz, A burned 50 ms CPU" : ", never armed");
	if (armed) {
		printf("  SIGPROF received while A ran: A %d\n", prof[a_tid]);
		if (prof[a_tid] < 2)
			fail("the armed timer did not fire in A");
	}

	struct itimerspec cur;
	int r = timer_gettime(a_id, &cur);
	int e = errno;
	printf("  main: timer_gettime(%d) returned %s\n", a_id, ret(r, e));
	if (r != 0)
		fail("timer_gettime on the exited thread's timer failed");
	r = arm(a_id, 100);
	e = errno;
	printf("  main: timer_settime(%d, 100 Hz) returned %s\n", a_id, ret(r, e));
	if (!(r == -1 && e == EINVAL))
		fail("timer_settime on the exited thread's timer did not fail with EINVAL");
	int before = prof[(int)pthread_self()];
	burn(0.05);
	int got = prof[(int)pthread_self()] - before;
	printf("  main burned 50 ms CPU after that: SIGPROF received in main %d\n", got);
	if (got)
		fail("main received SIGPROF from the exited thread's timer");
	r = timer_delete(a_id);
	e = errno;
	printf("  main: timer_delete(%d) returned %s\n", a_id, ret(r, e));
	if (r != 0)
		fail("timer_delete on the exited thread's timer failed");
	timer_t n;
	r = runtime_timer(&n);
	printf("  main: next timer_create returned id %d (%s A's id)\n", n, n == a_id ? "the same as" : "not");
	if (r != 0 || n != a_id)
		fail("the next timer_create did not reuse the deleted id");
	timer_delete(n);
}

/* ---- delivery: worker threads that obey commands ---- */

enum { CREATE = 1, ARM, BURN, DISARM, QUIT };

/* A worker waits in sem_wait, which uses no CPU time, so that an idle
 * worker's CPU-time clock stands still. */
struct worker {
	pthread_t t;
	sem_t go, fin;
	volatile int cmd;
	int rc, err;
};
static timer_t shared_id;

static void *workloop(void *a) {
	struct worker *w = a;
	for (;;) {
		while (sem_wait(&w->go) != 0)
			;
		int c = w->cmd;
		w->rc = 0;
		if (c == CREATE)
			w->rc = runtime_timer(&shared_id);
		else if (c == ARM)
			w->rc = arm(shared_id, 100);
		else if (c == DISARM)
			w->rc = arm(shared_id, 0);
		else if (c == BURN)
			burn(0.3);
		w->err = errno;
		sem_post(&w->fin);
		if (c == QUIT)
			return NULL;
	}
}

static struct worker wa, wb;
static int M;

static void counts(int *c) {
	c[0] = prof[(int)wa.t];
	c[1] = prof[(int)wb.t];
	c[2] = prof[M];
	c[3] = 0;
	for (int i = 0; i < MAXTID; i++)
		c[3] += prof[i];
	c[3] -= c[0] + c[1] + c[2];
}

/* Run one command on w and print the SIGPROF counts it brought. Returns
 * the counts' differences in d (A, B, main, other). */
static void step(struct worker *w, int cmd, const char *what, int *d) {
	int c0[4], c1[4];
	counts(c0);
	w->cmd = cmd;
	sem_post(&w->go);
	while (sem_wait(&w->fin) != 0)
		;
	msleep(20);
	counts(c1);
	for (int i = 0; i < 4; i++)
		d[i] = c1[i] - c0[i];
	if (cmd == BURN)
		printf("  %s: SIGPROF in A %d, B %d, main %d, other %d\n", what, d[0], d[1], d[2], d[3]);
	else
		printf("  %s: returned %s\n", what, ret(w->rc, w->err));
}

static void delivery(void) {
	int d[4];
	M = (int)pthread_self();
	memset((void *)prof, 0, sizeof prof);
	sem_init(&wa.go, 0, 0);
	sem_init(&wa.fin, 0, 0);
	sem_init(&wb.go, 0, 0);
	sem_init(&wb.fin, 0, 0);
	pthread_create(&wa.t, NULL, workloop, &wa);
	pthread_create(&wb.t, NULL, workloop, &wb);

	printf("timer created by A, armed by B (100 Hz):\n");
	step(&wa, CREATE, "A: timer_create as the runtime does", d);
	step(&wb, ARM, "B: timer_settime", d);
	step(&wb, BURN, "B burns 300 ms CPU, A idle", d);
	int bburn_any = d[0] + d[1] + d[2] + d[3];
	step(&wa, BURN, "A burns 300 ms CPU, B idle", d);
	int aburn_b = d[1], aburn_a = d[0];
	step(&wa, DISARM, "A: timer_settime(0) (disarm)", d);
	timer_delete(shared_id);

	printf("timer created and armed by A, then armed again by B (100 Hz):\n");
	step(&wa, CREATE, "A: timer_create as the runtime does", d);
	step(&wa, ARM, "A: timer_settime", d);
	step(&wa, BURN, "A burns 300 ms CPU, B idle", d);
	int self_a = d[0];
	step(&wb, ARM, "B: timer_settime", d);
	step(&wa, BURN, "A burns 300 ms CPU, B idle", d);
	int rearm_b = d[1], rearm_a = d[0];
	step(&wb, BURN, "B burns 300 ms CPU, A idle", d);
	int rearm_bburn = d[0] + d[1] + d[2] + d[3];
	step(&wb, DISARM, "B: timer_settime(0) (disarm)", d);
	timer_delete(shared_id);

	step(&wa, QUIT, "A exits", d);
	step(&wb, QUIT, "B exits", d);
	pthread_join(wa.t, NULL);
	pthread_join(wb.t, NULL);
	/* 300 ms at 100 Hz is 30 signals. 10 or more count as "fires". */
	if (bburn_any != 0 || aburn_a != 0 || aburn_b < 10)
		fail("the timer created by A and armed by B did not fire in B on A's CPU time only");
	if (self_a < 10)
		fail("the timer created and armed by A did not fire in A");
	if (rearm_a != 0 || rearm_b < 10 || rearm_bburn != 0)
		fail("after B armed it again the timer did not fire in B on A's CPU time only");
}

/* ---- limits ---- */

enum { CAP = 4000, NTHR = 32 };

static int count_timers(clockid_t clk, int notify, int cap, int *err) {
	static timer_t ids[CAP];
	struct sigevent sev;
	memset(&sev, 0, sizeof sev);
	sev.sigev_notify = notify;
	sev.sigev_signo = SIGPROF;
	int n = 0;
	*err = 0;
	for (; n < cap; n++)
		if (timer_create(clk, &sev, &ids[n]) != 0) {
			*err = errno;
			break;
		}
	for (int i = 0; i < n; i++)
		timer_delete(ids[i]);
	return n;
}

static void print_count(const char *what, int n, int cap, int e) {
	if (n == cap)
		printf("  %s: %d created without failure (the program stops there)\n", what, n);
	else
		printf("  %s: %d created, the next failed with %s\n", what, n, ret(-1, e));
}

static volatile int thr_go;
static int thr_rc[NTHR], thr_err[NTHR];
static timer_t thr_id[NTHR];

static void *holder(void *a) {
	int i = (int)(long)a;
	thr_rc[i] = runtime_timer(&thr_id[i]);
	thr_err[i] = errno;
	while (!thr_go)
		msleep(1);
	if (thr_rc[i] == 0)
		timer_delete(thr_id[i]);
	return NULL;
}

static void limit(void) {
	struct rlimit rl;
	if (getrlimit(RLIMIT_TIMERS_NP, &rl) == 0) {
		if (rl.rlim_cur == RLIM_INFINITY && rl.rlim_max == RLIM_INFINITY)
			printf("getrlimit(RLIMIT_TIMERS_NP): unlimited (soft and hard)\n");
		else
			printf("getrlimit(RLIMIT_TIMERS_NP): soft %lld, hard %lld\n", (long long)rl.rlim_cur, (long long)rl.rlim_max);
	} else
		printf("getrlimit(RLIMIT_TIMERS_NP) failed: %s\n", strerror(errno));
	printf("sysconf(_SC_TIMER_MAX): %ld\n", sysconf(_SC_TIMER_MAX));

	int e, n;
	printf("timers one thread can hold at once:\n");
	n = count_timers(CLOCK_THREAD_CPUTIME_ID, SIGEV_SIGNAL_THREAD, 16, &e);
	print_count("CLOCK_THREAD_CPUTIME_ID, SIGEV_SIGNAL_THREAD (as the runtime)", n, 16, e);
	if (!(n == 1 && e == EAGAIN))
		fail("a thread could not hold exactly one CLOCK_THREAD_CPUTIME_ID timer");
	n = count_timers(CLOCK_THREAD_CPUTIME_ID, SIGEV_SIGNAL, 16, &e);
	print_count("CLOCK_THREAD_CPUTIME_ID, SIGEV_SIGNAL", n, 16, e);
	if (!(n == 1 && e == EAGAIN))
		fail("a thread could not hold exactly one CLOCK_THREAD_CPUTIME_ID timer");
	n = count_timers(CLOCK_PROCESS_CPUTIME_ID, SIGEV_SIGNAL, 16, &e);
	print_count("CLOCK_PROCESS_CPUTIME_ID, SIGEV_SIGNAL", n, 16, e);
	if (!(n == 1 && e == EAGAIN))
		fail("a thread could not hold exactly one CLOCK_PROCESS_CPUTIME_ID timer");
	n = count_timers(CLOCK_MONOTONIC, SIGEV_SIGNAL_THREAD, CAP, &e);
	print_count("CLOCK_MONOTONIC, SIGEV_SIGNAL_THREAD", n, CAP, e);
	if (n != CAP)
		fail("fewer CLOCK_MONOTONIC timers than the program's cap");

	timer_t mine;
	int r = runtime_timer(&mine);
	printf("main holds one timer as the runtime creates it (timer_create returned %s); %d other threads each create one:\n",
	       ret(r, errno), NTHR);
	pthread_t t[NTHR];
	for (int i = 0; i < NTHR; i++)
		pthread_create(&t[i], NULL, holder, (void *)(long)i);
	msleep(200);
	int ok = 0, first_err = 0;
	for (int i = 0; i < NTHR; i++) {
		ok += thr_rc[i] == 0;
		if (thr_rc[i] != 0 && !first_err)
			first_err = thr_err[i];
	}
	printf("  %d of %d succeeded%s%s\n", ok, NTHR, ok == NTHR ? "" : ", the first failure: ", ok == NTHR ? "" : ret(-1, first_err));
	if (ok != NTHR)
		fail("not every thread could create its own CPU-time timer");
	thr_go = 1;
	for (int i = 0; i < NTHR; i++)
		pthread_join(t[i], NULL);
	if (r == 0)
		timer_delete(mine);
}

int main(void) {
	struct sigaction sa;
	memset(&sa, 0, sizeof sa);
	sa.sa_handler = onprof;
	sigemptyset(&sa.sa_mask);
	sigaction(SIGPROF, &sa, NULL);

	lifetime(1);
	lifetime(0);
	delivery();
	limit();
	printf("%s\n", bad ? "result: an observation differs from the stated facts" : "result: as stated");
	return bad;
}
