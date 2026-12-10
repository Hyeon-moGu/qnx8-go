/* Facts about the thread-local variables of a shared library that the
 * executable links (DT_NEEDED), next to the variables of the executable.
 * The SDP's GCC driver links the executable as -no-pie and as the default
 * PIE.
 *  - The variables of the library are reached at the same address
 *    through the executable and through the library itself. The
 *    executable uses initial-exec access. The library uses
 *    general-dynamic and local-dynamic access. The address is at a fixed
 *    offset from the thread pointer, the same in every thread.
 *  - The block of the library lies beyond that of the executable. On
 *    x86_64 it lies below it, with the executable at -16 and -8 and the
 *    library at -40 to -24. On aarch64le it lies above it, with the
 *    executable at 16 and 24 and the library at 32 to 48. The block of the
 *    executable stays next to the thread pointer. Its .tbss variable e_g
 *    is at -8 on x86_64 and at 24 on aarch64le.
 *  - In a new pthread, before any write, initialised variables hold their
 *    initial values and zero variables read 0. This holds whichever way
 *    the first access goes. It also holds in a thread created after
 *    another one wrote its copies and exited.
 * The program exits 1 when an observation differs from these facts. */
#include <pthread.h>
#include <stdio.h>
#include <string.h>

__thread long e_init = 0x1111111111111111;	/* .tdata */
__thread void *e_g;				/* .tbss, like Go's g */

extern __thread long l_init, l_zero;
long *lib_init_addr(void);
long *lib_zero_addr(void);
long *lib_local_addr(void);

static long thread_pointer(void) {
	long tp;
#if defined(__x86_64__)
	__asm__ volatile("movq %%fs:0, %0" : "=r"(tp));
#elif defined(__aarch64__)
	__asm__ volatile("mrs %0, tpidr_el0" : "=r"(tp));
#else
#error unsupported architecture
#endif
	return tp;
}

enum { NV = 5 };
static const char *const vname[NV] = {
	"e_init (executable, .tdata)", "e_g (executable, .tbss)",
	"l_init (library, .tdata)", "l_zero (library, .tbss)", "l_local (library, .tdata, static)"};
static const long vinit[NV] = {0x1111111111111111, 0, 0x5555555555555555, 0, 0x6666666666666666};

static int bad;
static long off0[NV];
static int have_off0;

static void fail(const char *what) {
	printf("  FACT DIFFERS: %s\n", what);
	bad = 1;
}

/* With libfirst set, the first access to the variables of the library in
 * this thread goes through the code of the library, by __tls_get_addr or
 * descriptors. Otherwise it goes through the executable. */
static void report(const char *who, int libfirst, long *keep) {
	long *p[NV], *lp[3], v[NV];
	long tp = thread_pointer();
	if (libfirst) {
		lp[0] = lib_init_addr();
		lp[1] = lib_zero_addr();
		lp[2] = lib_local_addr();
		v[2] = *lp[0], v[3] = *lp[1], v[4] = *lp[2];
		p[2] = &l_init, p[3] = &l_zero;
	} else {
		p[2] = &l_init, p[3] = &l_zero;
		v[2] = *p[2], v[3] = *p[3];
		lp[0] = lib_init_addr();
		lp[1] = lib_zero_addr();
		lp[2] = lib_local_addr();
		v[4] = *lp[2];
	}
	p[0] = &e_init, p[1] = (long *)&e_g, p[4] = lp[2];
	v[0] = *p[0], v[1] = *p[1];
	printf("%s (first access to the library's variables %s):\n", who,
	       libfirst ? "from the library" : "from the executable");
	for (int i = 0; i < NV; i++) {
		long off = (long)p[i] - tp;
		int ok = v[i] == vinit[i];
		printf("  %-34s offset from the thread pointer %6ld, value before any write %#lx%s\n", vname[i], off, v[i],
		       ok ? (vinit[i] ? " (initial value)" : " (zero)") : " (NOT FRESH)");
		if (!ok)
			fail("a variable does not hold its initial value in a fresh thread");
		if (have_off0 && off != off0[i])
			fail("an offset differs from the main thread's");
		if (!have_off0)
			off0[i] = off;
		if (keep)
			keep[i] = (long)p[i];
	}
	have_off0 = 1;
	int same = lp[0] == &l_init && lp[1] == &l_zero;
	printf("  addresses the library computes for l_init, l_zero: %s the executable's\n", same ? "equal to" : "DIFFERENT from");
	if (!same)
		fail("the library and the executable see the library's variables at different addresses");
}

static void scribble(long tag) {
	e_init = tag;
	e_g = (void *)tag;
	l_init = tag;
	l_zero = tag;
	*lib_local_addr() = tag;
}

static long first[NV];

static void *thr1(void *a) {
	report("pthread 1 (new)", 0, first);
	scribble(0x7777);
	return a;
}

static void *thr2(void *a) {
	long p[NV];
	report("pthread 2 (new, created after pthread 1 wrote its copies, exited and was joined)", 1, p);
	printf("  pthread 2's variables are at %s addresses as pthread 1's\n",
	       memcmp(p, first, sizeof p) == 0 ? "the same" : "other");
	scribble(0x8888);
	return a;
}

int main(void) {
	report("main thread", 0, NULL);
	scribble(0x6666);
	pthread_t t;
	pthread_create(&t, NULL, thr1, NULL);
	pthread_join(t, NULL);
	pthread_create(&t, NULL, thr2, NULL);
	pthread_join(t, NULL);
	int kept = e_init == 0x6666 && l_init == 0x6666 && l_zero == 0x6666 && *lib_local_addr() == 0x6666;
	printf("main thread's copies after the pthreads wrote theirs: %s\n", kept ? "unchanged" : "CHANGED");
	if (!kept)
		fail("the main thread's copies changed when other threads wrote theirs");
	long el = off0[2] - off0[0];
	int beyond =
#if defined(__x86_64__)
		el < 0;
#else
		el > 0;
#endif
	printf("library's l_init relative to the executable's e_init: %+ld bytes (%s)\n", el,
	       beyond ? "beyond the executable's block, as stated" : "NOT beyond the executable's block");
	if (!beyond)
		fail("the library's block is not beyond the executable's");
	printf("%s\n", bad ? "result: an observation differs from the stated facts" : "result: as stated");
	return bad;
}
