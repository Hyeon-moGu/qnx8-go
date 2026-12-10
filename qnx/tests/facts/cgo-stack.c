/* Facts about the stack bounds a thread can read about itself, which
 * x_cgo_getstackbound uses. They are the same on x86_64 and aarch64le.
 *  - __tls() (sys/storage.h) returns the struct _thread_local_storage of
 *    the calling thread. Its __stackaddr is the low end of the thread's
 *    stack, and __stacksize is the size above it. A local variable lies
 *    in [__stackaddr, __stackaddr+__stacksize), and so does the structure
 *    itself. The structure lies a few hundred to about 2000 bytes below
 *    the top.
 *  - These stacks, which the C library allocates, have __guardsize 4096:
 *      - the stack of the main thread, 512 KB
 *      - the stack of a pthread with default attributes, 256 KB
 *      - a stack of the size given to pthread_attr_setstacksize
 *    The guard lies outside the range, directly below __stackaddr, so
 *    reading __stackaddr-1 faults. DCMD_PROC_TIDSTATUS on /proc/self/as
 *    reports the range with the guard:
 *      stkbase = __stackaddr-__guardsize
 *      stksize = __stacksize+__guardsize
 *    Its tls field is the thread pointer, not __tls().
 *  - For a stack the caller supplies with pthread_attr_setstack,
 *    __stackaddr and __stacksize are the buffer as given, and __guardsize
 *    is 0.
 *  - The stack of the main thread does not grow. RLIMIT_STACK is
 *    unlimited, but recursing past __stackaddr kills the process with
 *    SIGSEGV. Its __stackaddr and __stacksize describe all of it.
 * The program exits 1 when an observation differs from these facts. */
#include <devctl.h>
#include <errno.h>
#include <fcntl.h>
#include <pthread.h>
#include <setjmp.h>
#include <signal.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/procfs.h>
#include <sys/resource.h>
#include <sys/storage.h>
#include <sys/wait.h>
#include <unistd.h>

static int bad;

static void fail(const char *what) {
	printf("  FACT DIFFERS: %s\n", what);
	bad = 1;
}

static uintptr_t thread_pointer(void) {
	uintptr_t tp;
#if defined(__x86_64__)
	__asm__ volatile("movq %%fs:0, %0" : "=r"(tp));
#elif defined(__aarch64__)
	__asm__ volatile("mrs %0, tpidr_el0" : "=r"(tp));
#else
#error unsupported architecture
#endif
	return tp;
}

/* ---- probing whether an address can be read ---- */

static __thread sigjmp_buf *probe_jb;

static void onfault(int sig) {
	if (probe_jb)
		siglongjmp(*probe_jb, sig);
	signal(sig, SIG_DFL);
	raise(sig);
}

/* 1 if the byte at a can be read, 0 if reading it faults. */
static int readable(uintptr_t a) {
	sigjmp_buf jb;
	if (sigsetjmp(jb, 1)) {
		probe_jb = NULL;
		return 0;
	}
	probe_jb = &jb;
	(void)*(volatile char *)a;
	probe_jb = NULL;
	return 1;
}

static const char *rd(int r) { return r ? "readable" : "faults"; }

/* ---- one thread's view ---- */

static void *given_stack;
static size_t given_size;
/* The __stacksize and __guardsize the next view expects. */
static size_t want_size, want_guard;

static void view(const char *who) {
	volatile int local;
	struct _thread_local_storage *tls = __tls();
	uintptr_t lo = (uintptr_t)tls->__stackaddr, hi = lo + tls->__stacksize, p = (uintptr_t)&local;
	uintptr_t t = (uintptr_t)tls;
	size_t guard = tls->__guardsize;

	/* An alternate stack for the probes' fault handler. */
	stack_t ss;
	memset(&ss, 0, sizeof ss);
	ss.ss_size = SIGSTKSZ;
	ss.ss_sp = malloc(ss.ss_size);
	sigaltstack(&ss, NULL);

	printf("%s:\n", who);
	printf("  __tls()->__stackaddr %#lx, __stacksize %zu (%zu KB), __guardsize %zu\n", (unsigned long)lo,
	       (size_t)tls->__stacksize, (size_t)tls->__stacksize / 1024, guard);
	printf("  a local variable is at __stackaddr+%ld (%s [__stackaddr, __stackaddr+__stacksize)); __tls() itself is at __stackaddr+%ld, %ld bytes below the top\n",
	       (long)(p - lo), p >= lo && p < hi ? "inside" : "OUTSIDE", (long)(t - lo), (long)(hi - t));
	if (!(p >= lo && p < hi))
		fail("a local variable is outside [__stackaddr, __stackaddr+__stacksize)");
	if (!(t > p && t < hi && hi - t < 4096))
		fail("__tls() is not between the local variable and the top of the stack, within 4 KB of the top");
	if (tls->__stacksize != want_size || guard != want_guard)
		fail("__stacksize or __guardsize is not the expected one");

	int fd = open("/proc/self/as", O_RDONLY);
	procfs_status st;
	memset(&st, 0, sizeof st);
	st.tid = pthread_self();
	int r = fd < 0 ? errno : devctl(fd, DCMD_PROC_TIDSTATUS, &st, sizeof st, NULL);
	if (fd >= 0)
		close(fd);
	if (r != EOK) {
		printf("  DCMD_PROC_TIDSTATUS failed: %s\n", strerror(r));
		fail("DCMD_PROC_TIDSTATUS failed");
	} else {
		printf("  DCMD_PROC_TIDSTATUS on /proc/self/as: stkbase = __stackaddr%+ld, stksize %u = __stacksize%+ld; its tls field is %s\n",
		       (long)(st.stkbase - lo), (unsigned)st.stksize, (long)st.stksize - (long)tls->__stacksize,
		       st.tls == thread_pointer() ? "the thread pointer" : st.tls == t ? "__tls()" : "neither the thread pointer nor __tls()");
		if (st.stkbase != lo - guard || st.stksize != tls->__stacksize + guard)
			fail("DCMD_PROC_TIDSTATUS does not report [__stackaddr-__guardsize, __stackaddr+__stacksize)");
	}

	int top = readable(hi - 1), low = readable(lo);
	printf("  probes: __stackaddr+__stacksize-1 %s, __stackaddr %s", rd(top), rd(low));
	if (!top || !low)
		fail("the stack's own range is not readable");
	if (guard) {
		int g1 = readable(lo - 1), g2 = readable(lo - guard);
		printf(", __stackaddr-1 %s, __stackaddr-__guardsize %s", rd(g1), rd(g2));
		if (g1 || g2)
			fail("the guard below __stackaddr is readable");
	} else {
		printf(" (no guard)");
		if (given_stack && (lo != (uintptr_t)given_stack || tls->__stacksize != given_size))
			fail("a caller-supplied stack is not reported as given");
		printf("; __stackaddr is %s the caller's buffer, __stacksize %s its size",
		       lo == (uintptr_t)given_stack ? "the start of" : "NOT the start of",
		       tls->__stacksize == given_size ? "is" : "is NOT");
	}
	printf("\n");
	memset(&ss, 0, sizeof ss);
	ss.ss_flags = SS_DISABLE;
	sigaltstack(&ss, NULL);
}

static void *thr(void *a) {
	view(a);
	return NULL;
}

static void run(const char *who, pthread_attr_t *at) {
	pthread_t t;
	int r = pthread_create(&t, at, thr, (void *)who);
	if (r != 0) {
		printf("%s: pthread_create failed: %s\n", who, strerror(r));
		fail("pthread_create failed");
	} else
		pthread_join(t, NULL);
}

/* ---- does the main thread's stack grow past __stackaddr? ---- */

static int pfd;

static uintptr_t recurse(int depth, int max) {
	volatile char frame[16 * 1024];
	frame[0] = (char)depth;
	frame[sizeof frame - 1] = (char)depth;
	uintptr_t here = (uintptr_t)frame;
	if (write(pfd, &here, sizeof here) != sizeof here)
		_exit(3);
	if (depth < max)
		return recurse(depth + 1, max) + frame[100];
	return here + frame[200];
}

/* Recurse in 16 KB frames towards 4 times the main thread's __stacksize,
 * in a forked child with default signal actions. */
static void growth(void) {
	struct _thread_local_storage *tls = __tls();
	uintptr_t lo = (uintptr_t)tls->__stackaddr, hi = lo + tls->__stacksize;
	struct rlimit rl;
	getrlimit(RLIMIT_STACK, &rl);
	if (rl.rlim_cur == RLIM_INFINITY)
		printf("getrlimit(RLIMIT_STACK): soft limit unlimited\n");
	else
		printf("getrlimit(RLIMIT_STACK): soft limit %llu bytes\n", (unsigned long long)rl.rlim_cur);
	int max = (int)(4 * (hi - lo) / (16 * 1024));
	int fds[2];
	if (pipe(fds) != 0) {
		fail("pipe failed");
		return;
	}
	pid_t pid = fork();
	if (pid == 0) {
		close(fds[0]);
		pfd = fds[1];
		/* The child is meant to die of SIGSEGV. It leaves no core file. */
		struct rlimit nocore = {0, 0};
		setrlimit(RLIMIT_CORE, &nocore);
		recurse(0, max);
		_exit(0);
	}
	close(fds[1]);
	uintptr_t a, lowest = ~(uintptr_t)0;
	int n = 0;
	while (read(fds[0], &a, sizeof a) == sizeof a) {
		n++;
		if (a < lowest)
			lowest = a;
	}
	close(fds[0]);
	int status = 0;
	waitpid(pid, &status, 0);
	char how[64];
	if (WIFEXITED(status))
		snprintf(how, sizeof how, "exited with status %d", WEXITSTATUS(status));
	else if (WIFSIGNALED(status))
		snprintf(how, sizeof how, "killed by signal %d%s", WTERMSIG(status), WTERMSIG(status) == SIGSEGV ? " (SIGSEGV)" : "");
	else
		snprintf(how, sizeof how, "status %#x", status);
	printf("main thread's stack, in a forked child recursing in 16 KB frames towards 4 x __stacksize: %s after %d frames (%d KB); the lowest frame started at __stackaddr%+ld\n",
	       how, n, n * 16, (long)(lowest - lo));
	if (!(WIFSIGNALED(status) && WTERMSIG(status) == SIGSEGV && lowest >= lo && lowest - lo < 16 * 1024))
		fail("the main thread's stack did not end at __stackaddr with SIGSEGV");
}

int main(void) {
	growth();

	struct sigaction sa;
	memset(&sa, 0, sizeof sa);
	sa.sa_handler = onfault;
	sa.sa_flags = SA_ONSTACK;
	sigemptyset(&sa.sa_mask);
	sigaction(SIGSEGV, &sa, NULL);
	sigaction(SIGBUS, &sa, NULL);

	want_size = 512 * 1024, want_guard = 4096;
	view("main thread");
	want_size = 256 * 1024;
	run("pthread with default attributes", NULL);

	pthread_attr_t at;
	pthread_attr_init(&at);
	pthread_attr_setstacksize(&at, 1024 * 1024);
	want_size = 1024 * 1024;
	run("pthread with pthread_attr_setstacksize(1 MB)", &at);
	pthread_attr_destroy(&at);

	given_size = 512 * 1024;
	want_size = given_size, want_guard = 0;
	given_stack = mmap(NULL, given_size, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANON, -1, 0);
	pthread_attr_init(&at);
	int r = pthread_attr_setstack(&at, given_stack, given_size);
	printf("caller-supplied stack: %zu bytes from mmap; pthread_attr_setstack returned %d\n", given_size, r);
	run("pthread on the caller-supplied stack", &at);
	pthread_attr_destroy(&at);

	printf("%s\n", bad ? "result: an observation differs from the stated facts" : "result: as stated");
	return bad;
}
