/* Facts about the thread and signal behaviour the Go runtime relies on.
 *  - what pthread_kill does with thread id 0 and with the id of a thread
 *    that has exited and been joined. Go sends signals to threads by id
 *    for preemption and profiling. Three threads with SIGUSR1 unblocked
 *    show which one runs the handler.
 *  - the default thread attributes and the stack a thread created with
 *    them really gets. Go sizes g0 stacks from it. The attributes are:
 *      - stack size
 *      - guard size
 *      - inherit scheduling
 *      - policy
 *      - priority
 *  - whether a new thread takes the policy and priority of its creator
 *    when the creator changed them. Go creates its Ms from any thread
 *    that runs newm.
 *  - whether sysconf(_SC_NPROCESSORS_ONLN) follows a runmask that
 *    restricts the thread to one CPU. Go picks GOMAXPROCS from it when
 *    there is no affinity call. */
#include <dlfcn.h>
#include <errno.h>
#include <fcntl.h>
#include <pthread.h>
#include <sched.h>
#include <signal.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/neutrino.h>
#include <sys/procfs.h>
#include <sys/syspage.h>
#include <time.h>
#include <unistd.h>

#define E(x) {x, #x}
static const struct {
	int e;
	const char *name;
} errs[] = {E(EOK), E(EPERM), E(ESRCH), E(EINTR), E(EAGAIN), E(EINVAL), E(EFAULT),
	    E(ENOSYS), E(ENOTSUP), E(EBADRUNMASK)};

static const char *ename(int e) {
	static char buf[32];
	for (size_t i = 0; i < sizeof errs / sizeof errs[0]; i++)
		if (errs[i].e == e)
			return errs[i].name;
	snprintf(buf, sizeof buf, "errno %d", e);
	return buf;
}

/* "0 (EOK)" or "3 (ESRCH: No such process)" */
static const char *rv(int r) {
	static char buf[2][96];
	static int k;
	k ^= 1;
	if (r == 0)
		snprintf(buf[k], sizeof buf[k], "0 (EOK)");
	else
		snprintf(buf[k], sizeof buf[k], "%d (%s: %s)", r, ename(r), strerror(r));
	return buf[k];
}

static const char *polname(int p) {
	static char buf[16];
	switch (p) {
	case SCHED_NOCHANGE: return "SCHED_NOCHANGE";
	case SCHED_FIFO: return "SCHED_FIFO";
	case SCHED_RR: return "SCHED_RR";
	case SCHED_OTHER: return "SCHED_OTHER";
	case SCHED_SPORADIC: return "SCHED_SPORADIC";
	}
	snprintf(buf, sizeof buf, "policy %d", p);
	return buf;
}

static void msleep(int ms) {
	struct timespec ts = {ms / 1000, (long)(ms % 1000) * 1000000};
	nanosleep(&ts, NULL);
}

/* ---- pthread_kill ---- */

static volatile sig_atomic_t who, stop;
static pthread_t tmain, ta, tb;

static void handler(int s) {
	(void)s;
	who = (sig_atomic_t)pthread_self();
}

static void *waiter(void *a) {
	while (!stop)
		pause();
	return a;
}

static void *nothing(void *a) { return a; }

static const char *label(sig_atomic_t w) {
	static char buf[32];
	if (w == 0)
		return "none";
	if (w == (sig_atomic_t)tmain)
		return "main";
	if (w == (sig_atomic_t)ta)
		return "A";
	if (w == (sig_atomic_t)tb)
		return "B";
	snprintf(buf, sizeof buf, "thread %d", (int)w);
	return buf;
}

/* Wait up to 200 ms for the handler to run. Return the thread that ran it. */
static sig_atomic_t delivered(void) {
	for (int i = 0; i < 200 && who == 0; i++)
		msleep(1);
	return who;
}

/* Send SIGUSR1 20 times with how(). Print return values and handlers. */
static void distribution(const char *what, int (*how)(void)) {
	int n[5] = {0}, ret[20];
	for (int i = 0; i < 20; i++) {
		who = 0;
		ret[i] = how();
		sig_atomic_t w = delivered();
		n[w == 0 ? 0 : w == (sig_atomic_t)tmain ? 1 : w == (sig_atomic_t)ta ? 2 : w == (sig_atomic_t)tb ? 3 : 4]++;
	}
	int same = 1;
	for (int i = 1; i < 20; i++)
		same &= ret[i] == ret[0];
	printf("%s x20 (main waiting in nanosleep, A and B in pause): returned %s%s; handler ran in main %d, A %d, B %d, other %d, none within 200 ms %d\n",
	       what, rv(ret[0]), same ? " every time" : " the first time, other values later", n[1], n[2], n[3], n[4], n[0]);
}

static int kill0(void) { return pthread_kill(0, SIGUSR1); }
static int killpid(void) { return kill(getpid(), SIGUSR1) < 0 ? errno : 0; }

static void signals(void) {
	struct sigaction sa;
	memset(&sa, 0, sizeof sa);
	sa.sa_handler = handler;
	sigemptyset(&sa.sa_mask);
	sigaction(SIGUSR1, &sa, NULL);
	sigset_t set;
	sigemptyset(&set);
	sigaddset(&set, SIGUSR1);
	pthread_sigmask(SIG_UNBLOCK, &set, NULL);

	tmain = pthread_self();
	pthread_create(&ta, NULL, waiter, NULL);
	pthread_create(&tb, NULL, waiter, NULL);
	msleep(50);
	printf("thread ids: main %d, A %d, B %d (all with SIGUSR1 unblocked and handled)\n", (int)tmain, (int)ta, (int)tb);

	who = 0;
	int r = pthread_kill(0, 0);
	printf("pthread_kill(0, 0): returned %s\n", rv(r));
	who = 0;
	r = pthread_kill(ta, SIGUSR1);
	printf("pthread_kill(A, SIGUSR1) for reference: returned %s, handler ran in %s\n", rv(r), label(delivered()));
	distribution("pthread_kill(0, SIGUSR1)", kill0);
	distribution("kill(getpid(), SIGUSR1) for reference", killpid);

	pthread_t t;
	pthread_create(&t, NULL, nothing, NULL);
	pthread_join(t, NULL);
	r = pthread_kill(t, 0);
	printf("pthread_kill(id %d of a thread that exited and was joined, 0): returned %s\n", (int)t, rv(r));
	who = 0;
	r = pthread_kill(t, SIGUSR1);
	printf("pthread_kill(id %d of a thread that exited and was joined, SIGUSR1): returned %s, handler ran in %s\n",
	       (int)t, rv(r), label(delivered()));

	stop = 1;
	pthread_kill(ta, SIGUSR1);
	pthread_kill(tb, SIGUSR1);
	pthread_join(ta, NULL);
	pthread_join(tb, NULL);
}

/* ---- default attributes and the real stack ---- */

static void stackof(const char *who) {
	int local;
	int fd = open("/proc/self/as", O_RDONLY);
	if (fd < 0) {
		printf("%s: open(\"/proc/self/as\") failed: %s (%s)\n", who, ename(errno), strerror(errno));
		return;
	}
	procfs_status st;
	memset(&st, 0, sizeof st);
	st.tid = pthread_self();
	int r = devctl(fd, DCMD_PROC_TIDSTATUS, &st, sizeof st, NULL);
	close(fd);
	if (r != EOK) {
		printf("%s: devctl(DCMD_PROC_TIDSTATUS) returned %s\n", who, rv(r));
		return;
	}
	uintptr_t p = (uintptr_t)&local;
	printf("%s: devctl(/proc/self/as, DCMD_PROC_TIDSTATUS) reports stksize %u bytes (%u KB); a local variable is %s [stkbase, stkbase+stksize)\n",
	       who, (unsigned)st.stksize, (unsigned)st.stksize / 1024,
	       p >= st.stkbase && p < st.stkbase + st.stksize ? "inside" : "OUTSIDE");
}

typedef int (*getattr_fn)(pthread_t, pthread_attr_t *);

static void *stackthr(void *a) {
	stackof("thread created with default attributes");
	getattr_fn f = (getattr_fn)dlsym(RTLD_DEFAULT, "pthread_getattr_np");
	if (f) {
		pthread_attr_t at;
		size_t sz = 0;
		int r = f(pthread_self(), &at);
		if (r == 0)
			pthread_attr_getstacksize(&at, &sz);
		printf("thread created with default attributes: pthread_getattr_np returned %s, stack size %zu bytes\n", rv(r), sz);
	}
	return a;
}

static void defaults(void) {
	pthread_attr_t at;
	size_t ss = 0, gs = 0;
	int inh = -1, pol = -1;
	struct sched_param sp = {0};
	pthread_attr_init(&at);
	int r1 = pthread_attr_getstacksize(&at, &ss);
	int r2 = pthread_attr_getguardsize(&at, &gs);
	int r3 = pthread_attr_getinheritsched(&at, &inh);
	int r4 = pthread_attr_getschedpolicy(&at, &pol);
	int r5 = pthread_attr_getschedparam(&at, &sp);
	printf("pthread_attr_init defaults: getstacksize %zu bytes (returned %s)\n", ss, rv(r1));
	printf("pthread_attr_init defaults: getguardsize %zu bytes (returned %s)\n", gs, rv(r2));
	printf("pthread_attr_init defaults: getinheritsched %s (returned %s)\n",
	       inh == PTHREAD_INHERIT_SCHED ? "PTHREAD_INHERIT_SCHED" : inh == PTHREAD_EXPLICIT_SCHED ? "PTHREAD_EXPLICIT_SCHED" : "other",
	       rv(r3));
	printf("pthread_attr_init defaults: getschedpolicy %s (returned %s)\n", polname(pol), rv(r4));
	printf("pthread_attr_init defaults: getschedparam priority %d (returned %s)\n", sp.sched_priority, rv(r5));
	pthread_attr_destroy(&at);

	const char *names[] = {"pthread_getattr_np", "pthread_attr_get_np"};
	for (int i = 0; i < 2; i++)
		printf("dlsym(RTLD_DEFAULT, \"%s\"): %s\n", names[i], dlsym(RTLD_DEFAULT, names[i]) ? "found" : "not found");
	stackof("main thread");
	pthread_t t;
	pthread_create(&t, NULL, stackthr, NULL);
	pthread_join(t, NULL);
}

/* ---- inheritance of policy and priority ---- */

static void *schedthr(void *a) {
	int pol;
	struct sched_param sp;
	int r = pthread_getschedparam(pthread_self(), &pol, &sp);
	printf("  new thread with default attributes: %s priority %d (pthread_getschedparam returned %s)\n",
	       polname(pol), sp.sched_priority, rv(r));
	return a;
}

static void newthread(void) {
	pthread_t t;
	int r = pthread_create(&t, NULL, schedthr, NULL);
	if (r != 0)
		printf("  pthread_create returned %s\n", rv(r));
	else
		pthread_join(t, NULL);
}

static void inherit(void) {
	int pol, p2;
	struct sched_param sp, s2;
	int r = pthread_getschedparam(pthread_self(), &pol, &sp);
	printf("main thread: %s priority %d (pthread_getschedparam returned %s); %s priority range %d..%d\n",
	       polname(pol), sp.sched_priority, rv(r), polname(pol), sched_get_priority_min(pol), sched_get_priority_max(pol));
	printf("main thread unchanged:\n");
	newthread();

	int np = sp.sched_priority - 1 >= sched_get_priority_min(pol) ? sp.sched_priority - 1 : sp.sched_priority + 1;
	s2 = sp;
	s2.sched_priority = np;
	r = pthread_setschedparam(pthread_self(), pol, &s2);
	pthread_getschedparam(pthread_self(), &p2, &s2);
	printf("main thread set to %s priority %d: returned %s, now %s priority %d\n",
	       polname(pol), np, rv(r), polname(p2), s2.sched_priority);
	if (r == 0)
		newthread();
	pthread_setschedparam(pthread_self(), pol, &sp);

	int fp = pol == SCHED_FIFO ? SCHED_RR : SCHED_FIFO;
	s2 = sp;
	r = pthread_setschedparam(pthread_self(), fp, &s2);
	pthread_getschedparam(pthread_self(), &p2, &s2);
	printf("main thread set to %s priority %d: returned %s, now %s priority %d\n",
	       polname(fp), sp.sched_priority, rv(r), polname(p2), s2.sched_priority);
	if (r == 0)
		newthread();

	r = pthread_setschedparam(pthread_self(), pol, &sp);
	pthread_getschedparam(pthread_self(), &p2, &s2);
	printf("main thread restored: returned %s, now %s priority %d\n", rv(r), polname(p2), s2.sched_priority);
}

/* ---- runmask and CPU count ---- */

static int ncpu, rsz;

static int popcount(const unsigned *m) {
	int n = 0;
	for (int i = 0; i < ncpu; i++)
		n += RMSK_ISSET(i, m) != 0;
	return n;
}

static const char *hexmask(const unsigned *m) {
	static char buf[2][128];
	static int k;
	k ^= 1;
	int o = snprintf(buf[k], sizeof buf[k], "0x");
	for (int i = rsz - 1; i >= 0 && o < (int)sizeof buf[k] - 9; i--)
		o += snprintf(buf[k] + o, sizeof buf[k] - o, i == rsz - 1 ? "%x" : "%08x", m[i]);
	return buf[k];
}

static void *maskthr(void *a) {
	/* Restrict this thread to CPU 0 too and get its previous (inherited) mask. */
	unsigned *m = calloc(1 + 2 * rsz, sizeof(unsigned));
	((int *)m)[0] = rsz;
	RMSK_SET(0, m + 1);
	RMSK_SET(0, m + 1 + rsz);
	long nproc = sysconf(_SC_NPROCESSORS_ONLN);
	if (ThreadCtl(_NTO_TCTL_RUNMASK_GET_AND_SET_INHERIT, m) == -1)
		printf("  new thread: ThreadCtl(_NTO_TCTL_RUNMASK_GET_AND_SET_INHERIT) failed: %s (%s); sysconf(_SC_NPROCESSORS_ONLN) %ld\n",
		       ename(errno), strerror(errno), nproc);
	else
		printf("  new thread: runmask it started with %s (%d CPUs), inherit mask %s; sysconf(_SC_NPROCESSORS_ONLN) %ld\n",
		       hexmask(m + 1), popcount(m + 1), hexmask(m + 1 + rsz), nproc);
	free(m);
	return a;
}

static void masknewthread(void) {
	pthread_t t;
	int r = pthread_create(&t, NULL, maskthr, NULL);
	if (r != 0)
		printf("  pthread_create returned %s\n", rv(r));
	else
		pthread_join(t, NULL);
}

static void runmask(void) {
	ncpu = _syspage_ptr->num_cpu;
	rsz = RMSK_SIZE(ncpu);
	printf("sysconf(_SC_NPROCESSORS_ONLN) %ld, sysconf(_SC_NPROCESSORS_CONF) %ld, _syspage_ptr->num_cpu %d\n",
	       sysconf(_SC_NPROCESSORS_ONLN), sysconf(_SC_NPROCESSORS_CONF), ncpu);

	printf("before any change:\n");
	masknewthread();

	int r = ThreadCtl(_NTO_TCTL_RUNMASK, (void *)(uintptr_t)1);
	int e = errno;
	printf("ThreadCtl(_NTO_TCTL_RUNMASK, 0x1) on the main thread: %s; sysconf(_SC_NPROCESSORS_ONLN) now %ld\n",
	       r == -1 ? ename(e) : "ok", sysconf(_SC_NPROCESSORS_ONLN));
	printf("after _NTO_TCTL_RUNMASK (main thread runmask only):\n");
	masknewthread();

	unsigned *m = calloc(1 + 2 * rsz, sizeof(unsigned));
	((int *)m)[0] = rsz;
	RMSK_SET(0, m + 1);
	RMSK_SET(0, m + 1 + rsz);
	r = ThreadCtl(_NTO_TCTL_RUNMASK_GET_AND_SET_INHERIT, m);
	e = errno;
	if (r == -1)
		printf("ThreadCtl(_NTO_TCTL_RUNMASK_GET_AND_SET_INHERIT, runmask 0x1, inherit mask 0x1) on the main thread: %s (%s)\n",
		       ename(e), strerror(e));
	else
		printf("ThreadCtl(_NTO_TCTL_RUNMASK_GET_AND_SET_INHERIT, runmask 0x1, inherit mask 0x1) on the main thread: ok, previous runmask %s, previous inherit mask %s\n",
		       hexmask(m + 1), hexmask(m + 1 + rsz));
	printf("after _NTO_TCTL_RUNMASK_GET_AND_SET_INHERIT: main thread sysconf(_SC_NPROCESSORS_ONLN) %ld\n",
	       sysconf(_SC_NPROCESSORS_ONLN));
	masknewthread();

	/* Read the main thread's masks back (setting the same values again). */
	memset(m + 1, 0, 2 * rsz * sizeof(unsigned));
	RMSK_SET(0, m + 1);
	RMSK_SET(0, m + 1 + rsz);
	if (ThreadCtl(_NTO_TCTL_RUNMASK_GET_AND_SET_INHERIT, m) != -1)
		printf("main thread masks read back: runmask %s (%d CPUs), inherit mask %s\n",
		       hexmask(m + 1), popcount(m + 1), hexmask(m + 1 + rsz));
	free(m);

	const char *names[] = {"sched_getaffinity", "pthread_getaffinity_np", "get_nprocs"};
	char found[128] = "";
	for (int i = 0; i < 3; i++)
		if (dlsym(RTLD_DEFAULT, names[i])) {
			strcat(found, " ");
			strcat(found, names[i]);
		}
	printf("libc call that reports the CPUs this thread may run on: dlsym(RTLD_DEFAULT) finds %s of sched_getaffinity, pthread_getaffinity_np, get_nprocs; the runmask itself can be read with ThreadCtl(_NTO_TCTL_RUNMASK_GET_AND_SET_INHERIT), as the lines above do\n",
	       found[0] ? found + 1 : "none");
}

int main(void) {
	signals();
	defaults();
	inherit();
	runmask();
	return 0;
}
