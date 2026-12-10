/* Facts about alternate signal stacks and threads that never set one. C
 * threads in a cgo program run the SA_ONSTACK handlers of Go.
 *  - A new pthread does not inherit the alternate signal stack of its
 *    creator. sigaltstack(NULL, &old) in it reports SS_DISABLE.
 *  - sigaction accepts SA_ONSTACK | SA_SIGINFO even though the threads
 *    that will receive the signal have no alternate stack.
 *  - On such a thread, the handler runs on the normal stack of the
 *    thread. This holds for pthread_kill, and for kill(getpid()) while
 *    every other thread blocks the signal. On a thread with an alternate
 *    stack, the handler runs on that stack.
 *  - Inside a handler on the alternate stack, sigaltstack(NULL, &cur)
 *    reports SS_ONSTACK, and SS_DISABLE fails there with EPERM. After the
 *    handler has returned, SS_DISABLE succeeds and the thread reports
 *    SS_DISABLE.
 * The same holds on x86_64 and aarch64le. So a signal that arrives on a C
 * thread with no alternate stack runs the SA_ONSTACK handler of Go on the
 * normal stack of that thread, like Linux does. A thread that wants an
 * alternate stack must set one itself. The thread stacks are taken from
 * __tls() (see cgo-stack.c).
 * The program exits 1 when an observation differs from these facts. */
#include <errno.h>
#include <pthread.h>
#include <signal.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/storage.h>
#include <time.h>
#include <unistd.h>

static int bad;

static void fail(const char *what) {
	printf("  FACT DIFFERS: %s\n", what);
	bad = 1;
}

static void msleep(int ms) {
	struct timespec ts = {ms / 1000, (long)(ms % 1000) * 1000000};
	nanosleep(&ts, NULL);
}

static const char *flags(int f) {
	static char buf[2][64];
	static int k;
	k ^= 1;
	snprintf(buf[k], sizeof buf[k], "%s%s%s", f == 0 ? "0" : "", f & SS_ONSTACK ? "SS_ONSTACK " : "",
		 f & SS_DISABLE ? "SS_DISABLE " : "");
	size_t n = strlen(buf[k]);
	if (n && buf[k][n - 1] == ' ')
		buf[k][n - 1] = 0;
	return buf[k];
}

static const char *ret(int r, int e) {
	static char buf[2][64];
	static int k;
	k ^= 1;
	if (r == 0)
		snprintf(buf[k], sizeof buf[k], "0");
	else
		snprintf(buf[k], sizeof buf[k], "-1, errno %d (%s)", e, e == EPERM ? "EPERM" : e == EINVAL ? "EINVAL" : e == ENOMEM ? "ENOMEM" : strerror(e));
	return buf[k];
}

/* What the handler saw. */
static volatile int hits;
static volatile pthread_t h_tid;
static volatile uintptr_t h_sp;
static volatile int h_flags, h_dis_r, h_dis_e, h_try_disable;
static volatile uintptr_t h_ss_sp;
static volatile size_t h_ss_size;

static void handler(int sig, siginfo_t *si, void *ctx) {
	(void)sig, (void)si, (void)ctx;
	volatile int local;
	stack_t cur;
	h_tid = pthread_self();
	h_sp = (uintptr_t)&local;
	if (sigaltstack(NULL, &cur) == 0) {
		h_flags = cur.ss_flags;
		h_ss_sp = (uintptr_t)cur.ss_sp;
		h_ss_size = cur.ss_size;
	} else
		h_flags = -1;
	if (h_try_disable) {
		stack_t d;
		memset(&d, 0, sizeof d);
		d.ss_flags = SS_DISABLE;
		h_dis_r = sigaltstack(&d, NULL);
		h_dis_e = errno;
	}
	hits++;
}

/* Wait up to 2 s for the handler to run once more than before. */
static int wait_hit(int before) {
	for (int i = 0; i < 2000 && hits == before; i++)
		msleep(1);
	return hits != before;
}

struct region {
	const char *name;
	uintptr_t lo, hi;
};
static struct region regions[8];
static int nregions;

static void add_region(const char *name, uintptr_t lo, size_t size) {
	regions[nregions++] = (struct region){name, lo, lo + size};
}

static const char *where(uintptr_t p) {
	for (int i = 0; i < nregions; i++)
		if (p >= regions[i].lo && p < regions[i].hi)
			return regions[i].name;
	return "none of the known stacks";
}

/* ---- threads ---- */

static volatile int stop;
static pthread_t tmain, tT, tU;
static volatile int t_ready, u_ready, u_step, u_done;
static volatile int t_old_flags = -2;
static void *t_old_sp;
static size_t t_old_size;

/* T never calls sigaltstack except to read it. */
static void *thrT(void *a) {
	stack_t old;
	struct _thread_local_storage *tls = __tls();
	add_region("T's own stack", (uintptr_t)tls->__stackaddr, tls->__stacksize);
	if (sigaltstack(NULL, &old) == 0) {
		t_old_flags = old.ss_flags;
		t_old_sp = old.ss_sp;
		t_old_size = old.ss_size;
	} else
		t_old_flags = -1;
	t_ready = 1;
	while (!stop)
		msleep(1);
	return a;
}

/* U sets an alternate stack, then disables it on request. */
static void *thrU(void *a) {
	struct _thread_local_storage *tls = __tls();
	add_region("U's own stack", (uintptr_t)tls->__stackaddr, tls->__stacksize);
	stack_t ss;
	memset(&ss, 0, sizeof ss);
	ss.ss_size = SIGSTKSZ;
	ss.ss_sp = malloc(ss.ss_size);
	add_region("U's alternate stack", (uintptr_t)ss.ss_sp, ss.ss_size);
	if (sigaltstack(&ss, NULL) != 0)
		printf("U: sigaltstack failed: %s\n", strerror(errno));
	u_ready = 1;
	while (u_step == 0)
		msleep(1);
	stack_t d, cur;
	memset(&d, 0, sizeof d);
	d.ss_flags = SS_DISABLE;
	int r = sigaltstack(&d, NULL);
	int e = errno;
	sigaltstack(NULL, &cur);
	printf("(d) U after the handler returned: sigaltstack(SS_DISABLE) returned %s; sigaltstack(NULL, &cur) then reports ss_flags %s\n",
	       ret(r, e), flags(cur.ss_flags));
	if (r != 0 || cur.ss_flags != SS_DISABLE)
		fail("SS_DISABLE after the handler did not succeed");
	u_done = 1;
	while (!stop)
		msleep(1);
	return a;
}

static const char *who(pthread_t t) {
	return t == tmain ? "main" : t == tT ? "T" : t == tU ? "U" : "another thread";
}

int main(void) {
	tmain = pthread_self();
	struct _thread_local_storage *tls = __tls();
	add_region("main's own stack", (uintptr_t)tls->__stackaddr, tls->__stacksize);

	/* main's alternate stack */
	stack_t ss, old;
	memset(&ss, 0, sizeof ss);
	ss.ss_size = SIGSTKSZ;
	ss.ss_sp = malloc(ss.ss_size);
	add_region("main's alternate stack", (uintptr_t)ss.ss_sp, ss.ss_size);
	int r = sigaltstack(&ss, NULL);
	printf("main: sigaltstack(%zu-byte stack) returned %s\n", (size_t)ss.ss_size, ret(r, errno));

	/* (a) */
	pthread_create(&tT, NULL, thrT, NULL);
	while (!t_ready)
		msleep(1);
	printf("(a) T, created by main after main set its alternate stack: sigaltstack(NULL, &old) reports ss_flags %s, ss_sp %s, ss_size %zu\n",
	       t_old_flags < 0 ? "(call failed)" : flags(t_old_flags),
	       t_old_sp == ss.ss_sp ? "main's alternate stack" : t_old_sp == NULL ? "NULL" : "another address", t_old_size);
	if (t_old_flags != SS_DISABLE)
		fail("a new thread does not report SS_DISABLE");

	/* (b) */
	struct sigaction sa;
	memset(&sa, 0, sizeof sa);
	sa.sa_sigaction = handler;
	sa.sa_flags = SA_ONSTACK | SA_SIGINFO;
	sigemptyset(&sa.sa_mask);
	r = sigaction(SIGUSR1, &sa, NULL);
	printf("(b) sigaction(SIGUSR1, SA_ONSTACK | SA_SIGINFO) with T having no alternate stack: returned %s\n", ret(r, errno));
	if (r != 0)
		fail("sigaction with SA_ONSTACK was refused");

	/* (c) */
	int h = hits;
	r = pthread_kill(tT, SIGUSR1);
	int ok = wait_hit(h);
	printf("(c) pthread_kill(T, SIGUSR1): returned %d; handler %s in %s, on %s; sigaltstack in the handler reports ss_flags %s\n",
	       r, ok ? "ran" : "did NOT run", ok ? who(h_tid) : "-", ok ? where(h_sp) : "-", ok ? flags(h_flags) : "-");
	if (!ok || h_tid != tT || strcmp(where(h_sp), "T's own stack") != 0)
		fail("the handler did not run on T's own stack");

	sigset_t set;
	sigemptyset(&set);
	sigaddset(&set, SIGUSR1);
	pthread_sigmask(SIG_BLOCK, &set, NULL);
	h = hits;
	r = kill(getpid(), SIGUSR1);
	ok = wait_hit(h);
	printf("(c) kill(getpid(), SIGUSR1) with main blocking SIGUSR1: returned %d; handler %s in %s, on %s; sigaltstack in the handler reports ss_flags %s\n",
	       r, ok ? "ran" : "did NOT run", ok ? who(h_tid) : "-", ok ? where(h_sp) : "-", ok ? flags(h_flags) : "-");
	if (!ok || h_tid != tT || strcmp(where(h_sp), "T's own stack") != 0)
		fail("the process-directed signal did not run on T's own stack");
	pthread_sigmask(SIG_UNBLOCK, &set, NULL);

	h = hits;
	r = pthread_kill(tmain, SIGUSR1);
	ok = wait_hit(h);
	printf("(c) reference: pthread_kill(main, SIGUSR1): returned %d; handler %s in %s, on %s; sigaltstack in the handler reports ss_flags %s\n",
	       r, ok ? "ran" : "did NOT run", ok ? who(h_tid) : "-", ok ? where(h_sp) : "-", ok ? flags(h_flags) : "-");
	if (!ok || h_tid != tmain || strcmp(where(h_sp), "main's alternate stack") != 0)
		fail("the handler did not run on main's alternate stack");

	/* (d) */
	pthread_create(&tU, NULL, thrU, NULL);
	while (!u_ready)
		msleep(1);
	h_try_disable = 1;
	h = hits;
	r = pthread_kill(tU, SIGUSR1);
	ok = wait_hit(h);
	h_try_disable = 0;
	printf("(d) pthread_kill(U, SIGUSR1), U with its own alternate stack: handler %s in %s, on %s; sigaltstack(NULL, &cur) in the handler reports ss_flags %s, ss_size %zu; sigaltstack(SS_DISABLE) in the handler returned %s\n",
	       ok ? "ran" : "did NOT run", ok ? who(h_tid) : "-", ok ? where(h_sp) : "-", ok ? flags(h_flags) : "-",
	       (size_t)h_ss_size, ok ? ret(h_dis_r, h_dis_e) : "-");
	if (!ok || strcmp(where(h_sp), "U's alternate stack") != 0)
		fail("the handler did not run on U's alternate stack");
	if (!(h_flags & SS_ONSTACK))
		fail("sigaltstack inside the handler does not report SS_ONSTACK");
	if (!(h_dis_r == -1 && h_dis_e == EPERM))
		fail("SS_DISABLE inside the handler did not fail with EPERM");
	u_step = 1;
	while (!u_done)
		msleep(1);

	stop = 1;
	pthread_join(tT, NULL);
	pthread_join(tU, NULL);
	printf("%s\n", bad ? "result: an observation differs from the stated facts" : "result: as stated");
	return bad;
}
