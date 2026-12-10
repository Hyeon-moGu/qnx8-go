/* Facts about what a thread stack costs on QNX 8.0. runtime/cgo, and the
 * runtime without cgo, give their threads the default stack of the C
 * library.
 *  - The default thread attributes give a 256 KB stack and a 4 KB guard.
 *  - A stack that the C library allocates is one mapping of __stacksize
 *    bytes. This holds for the default attributes and for any size set
 *    with pthread_attr_setstacksize. The program shows it for 256 KB,
 *    1 MB and 8 MB. The mapping has PROT_READ|PROT_WRITE, MAP_PRIVATE,
 *    MAP_ANON and MAP_STACK, without MAP_LAZY.
 *  - All of such a stack is present as soon as the thread runs, before
 *    the thread touches it. DCMD_PROC_PAGEDATA reports it as PG_HWMAPPED.
 *    So the whole size is allocated when the thread is created, not when
 *    the stack is used. It is given back when the thread is joined.
 *  - Below the stack lies a guard of __guardsize bytes. It is a PROT_NONE
 *    mapping with no page present, which costs no memory. Reading the
 *    byte below __stackaddr faults.
 *  - MAP_LAZY does not make a stack lazy either. A stack that the caller
 *    supplies with pthread_attr_setstack, mapped with MAP_LAZY, has no
 *    MAP_LAZY in its mapping. All of it is present before the thread
 *    touches it. A guard page made in that mapping with
 *    mprotect(PROT_NONE) stays present.
 * The program also prints how much of the system's free memory has been
 * consumed since before the threads were created. It prints this after
 * the threads started, after they touched their stacks and after they
 * were joined. The free memory is st_size of stat("/proc"), which is the
 * FreeMem of "pidin info". It is system-wide, so other activity on the
 * target shows up in it. Each kind runs three rounds, and the program
 * prints the median. The checks use the per-process page data only.
 *
 * Usage: cgo-threadstack [N]
 * Each round starts N threads, 32 by default. Each thread records its
 * stack bounds from __tls() and blocks. Then each writes one byte to
 * every page of its stack below its current frames, and blocks again.
 * Then the threads are joined. The program exits 1 when an observation
 * differs from these facts. */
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
#include <sys/stat.h>
#include <sys/storage.h>
#include <unistd.h>

#define ROUNDS 3
#define KB(x) ((size_t)(x) << 10)

static int bad;
static size_t pg;
static int asfd;

static void fail(const char *what) {
	printf("  FACT DIFFERS: %s\n", what);
	bad = 1;
}

static long long freemem(void) {
	struct stat st;
	if (stat("/proc", &st) != 0)
		return -1;
	return st.st_size;
}

/* ---- the threads ---- */

struct th {
	pthread_t t;
	void *map;		/* the mapping of a caller-supplied stack */
	uintptr_t lo, hi;	/* [__stackaddr, __stackaddr+__stacksize) */
	size_t guard;		/* bytes of guard below lo */
	size_t touched;		/* bytes of the stack written to */
};

static pthread_mutex_t mu = PTHREAD_MUTEX_INITIALIZER;
static pthread_cond_t cv = PTHREAD_COND_INITIALIZER;
static int phase, arrived;

static void arrive_and_wait(int until) {
	pthread_mutex_lock(&mu);
	arrived++;
	pthread_cond_broadcast(&cv);
	while (phase < until)
		pthread_cond_wait(&cv, &mu);
	pthread_mutex_unlock(&mu);
}

/* Write one byte to every page of the stack from its low end up to two
 * pages below the current frame. */
static __attribute__((noinline)) void touch(struct th *t) {
	volatile char here;
	uintptr_t top = ((uintptr_t)&here & ~(uintptr_t)(pg - 1)) - 2 * pg, p;
	for (p = t->lo; p < top; p += pg)
		*(volatile char *)p = 1;
	t->touched = top > t->lo ? top - t->lo : 0;
}

static void *run(void *arg) {
	struct th *t = arg;
	struct _thread_local_storage *tls = __tls();
	t->lo = (uintptr_t)tls->__stackaddr;
	t->hi = t->lo + tls->__stacksize;
	if (t->map == NULL)
		t->guard = tls->__guardsize;
	arrive_and_wait(1);
	touch(t);
	arrive_and_wait(2);
	return NULL;
}

static void wait_arrived(int n) {
	pthread_mutex_lock(&mu);
	while (arrived < n)
		pthread_cond_wait(&cv, &mu);
	pthread_mutex_unlock(&mu);
}

static void set_phase(int p) {
	pthread_mutex_lock(&mu);
	phase = p;
	pthread_cond_broadcast(&cv);
	pthread_mutex_unlock(&mu);
}

/* ---- the address space ---- */

static procfs_mapinfo *maps;
static int nmaps, capmaps;

/* Read DCMD_PROC_MAPINFO or DCMD_PROC_PAGEDATA into maps. */
static int readmaps(int dcmd) {
	for (;;) {
		int n = 0, r = devctl(asfd, dcmd, maps, capmaps * sizeof *maps, &n);
		if (r != EOK)
			return r;
		if (n <= capmaps) {
			nmaps = n;
			return EOK;
		}
		capmaps = n + 1024;
		maps = realloc(maps, capmaps * sizeof *maps);
	}
}

/* Bytes of [lo, hi) that the entries in maps with all of flags cover. */
static size_t covered(uintptr_t lo, uintptr_t hi, unsigned flags) {
	size_t c = 0;
	for (int i = 0; i < nmaps; i++) {
		uint64_t s = maps[i].vaddr, e = s + maps[i].size;
		if (e <= lo || s >= hi || (maps[i].flags & flags) != flags)
			continue;
		c += (e < hi ? e : hi) - (s > lo ? s : lo);
	}
	return c;
}

/* present returns the bytes present in the stacks [lo, hi) of the n
 * threads. It stores the bytes present in their guards [lo-guard, lo) in
 * *g. */
static size_t present(struct th *ts, int n, size_t *g) {
	size_t c = 0;
	*g = 0;
	if (readmaps(DCMD_PROC_PAGEDATA) != EOK) {
		fail("DCMD_PROC_PAGEDATA works");
		return 0;
	}
	for (int i = 0; i < n; i++) {
		c += covered(ts[i].lo, ts[i].hi, PG_HWMAPPED);
		*g += covered(ts[i].lo - ts[i].guard, ts[i].lo, PG_HWMAPPED);
	}
	return c;
}

static void flagnames(unsigned f, char *buf, size_t len) {
	unsigned prot = f & PROT_MASK;
	snprintf(buf, len, "%#x (%s%s%s%s%s%s)", f,
		 prot == PROT_NONE ? "PROT_NONE" : (prot & PROT_WRITE) ? "PROT_READ|PROT_WRITE" : "PROT_READ",
		 (f & MAP_PRIVATE) ? " MAP_PRIVATE" : "", (f & MAP_ANON) ? " MAP_ANON" : "",
		 (f & MAP_STACK) ? " MAP_STACK" : "", (f & MAP_LAZY) ? " MAP_LAZY" : "",
		 (f & MAP_SYSRAM) ? " MAP_SYSRAM" : "");
}

/* Describe the mapping entries of [lo, hi), relative to base. Returns the
 * number of entries and, in *flags, the flags of the last one. */
static int describe(const char *what, uintptr_t base, uintptr_t lo, uintptr_t hi, unsigned *flags) {
	char buf[160];
	int any = 0;
	*flags = 0;
	if (readmaps(DCMD_PROC_MAPINFO) != EOK) {
		printf("  %s: DCMD_PROC_MAPINFO failed\n", what);
		return 0;
	}
	for (int i = 0; i < nmaps; i++) {
		uint64_t s = maps[i].vaddr, e = s + maps[i].size;
		if (e <= lo || s >= hi)
			continue;
		flagnames(maps[i].flags, buf, sizeof buf);
		printf("  %s: mapping [__stackaddr%+lld, __stackaddr%+lld), %llu KB, flags %s\n", what,
		       (long long)(s - base), (long long)(e - base), (unsigned long long)(e - s) / 1024, buf);
		*flags = maps[i].flags;
		any++;
	}
	if (!any)
		printf("  %s: not mapped\n", what);
	return any;
}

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

/* ---- one kind of stack ---- */

enum how { DEFAULT, SETSIZE, LAZY };

struct result {
	long long started, touched, joined; /* free memory consumed, bytes */
	size_t pstarted, ptouched, pguard;  /* bytes present */
	size_t stacksize, guard, writes;
};

/* Tenths of a MB, as "+1.5". */
static const char *mbs(long long b, char *buf) {
	long long t = b * 10 / (1 << 20);
	sprintf(buf, "%s%lld.%lld", t < 0 ? "-" : "+", llabs(t) / 10, llabs(t) % 10);
	return buf;
}

static int cmpll(const void *a, const void *b) {
	long long x = *(const long long *)a, y = *(const long long *)b;
	return x < y ? -1 : x > y;
}

static long long median3(long long a, long long b, long long c) {
	long long v[3] = {a, b, c};
	qsort(v, 3, sizeof v[0], cmpll);
	return v[1];
}

/* one runs a round of n threads with stacks of the kind. It returns how
 * many started. */
static int one(enum how how, size_t size, int n, int round, int show, struct result *res) {
	pthread_attr_t attr;
	struct th *ts = calloc(n, sizeof *ts);
	long long f0, f1, f2, f3;
	char b1[32], b2[32], b3[32];
	int i, r;

	phase = arrived = 0;
	sleep(1);
	f0 = freemem();
	for (i = 0; i < n; i++) {
		pthread_attr_init(&attr);
		r = 0;
		if (how == SETSIZE)
			r = pthread_attr_setstacksize(&attr, size);
		if (how == LAZY) {
			/* A guard page, then the stack. */
			ts[i].map = mmap(NULL, size + pg, PROT_READ | PROT_WRITE,
					 MAP_PRIVATE | MAP_ANON | MAP_STACK | MAP_LAZY, -1, 0);
			if (ts[i].map == MAP_FAILED) {
				printf("  mmap: %s\n", strerror(errno));
				ts[i].map = NULL;
				r = -1;
			} else {
				mprotect(ts[i].map, pg, PROT_NONE);
				ts[i].guard = pg;
				r = pthread_attr_setstack(&attr, (char *)ts[i].map + pg, size);
			}
		}
		if (r == 0)
			r = pthread_create(&ts[i].t, &attr, run, &ts[i]);
		pthread_attr_destroy(&attr);
		if (r != 0) {
			printf("  thread %d: %s\n", i, r > 0 ? strerror(r) : "no stack");
			n = i;
			break;
		}
	}
	wait_arrived(n);
	sleep(1);
	f1 = freemem();
	res->pstarted = present(ts, n, &res->pguard);
	if (show && n > 0) {
		unsigned fs, fg;
		int ns = describe("stack of thread 1", ts[0].lo, ts[0].lo, ts[0].hi, &fs);
		int ng = describe("guard of thread 1", ts[0].lo, ts[0].lo - ts[0].guard, ts[0].lo, &fg);
		int rl = readable(ts[0].lo), rg = readable(ts[0].lo - 1);
		printf("  probes of thread 1's stack: __stackaddr %s, __stackaddr-1 %s\n", rl ? "readable" : "faults",
		       rg ? "readable" : "faults");
		if (ns != 1 || (fs & PROT_MASK) != (PROT_READ | PROT_WRITE) || !(fs & MAP_STACK))
			fail("the stack is one PROT_READ|PROT_WRITE MAP_STACK mapping");
		if (fs & MAP_LAZY)
			fail("the stack's mapping has no MAP_LAZY");
		if (ng != 1 || (fg & PROT_MASK) != PROT_NONE || !rl || rg)
			fail("a PROT_NONE guard lies below the stack, and reading below __stackaddr faults");
	}
	set_phase(1);
	wait_arrived(2 * n);
	sleep(1);
	f2 = freemem();
	{
		size_t g;
		res->ptouched = present(ts, n, &g);
	}
	set_phase(2);
	for (i = 0; i < n; i++) {
		pthread_join(ts[i].t, NULL);
		if (ts[i].map)
			munmap(ts[i].map, size + pg);
	}
	sleep(1);
	f3 = freemem();
	res->started = f0 - f1;
	res->touched = f0 - f2;
	res->joined = f0 - f3;
	res->stacksize = n > 0 ? ts[0].hi - ts[0].lo : 0;
	res->guard = n > 0 ? ts[0].guard : 0;
	res->writes = n > 0 ? ts[0].touched : 0;
	printf("  round %d: %d threads, stack %zu KB, guard %zu; free memory consumed: started %s MB, touched %s MB, joined %s MB; present in the stacks: started %zu KB, touched %zu KB; in the guards: %zu KB\n",
	       round, n, res->stacksize / 1024, res->guard, mbs(res->started, b1), mbs(res->touched, b2),
	       mbs(res->joined, b3), res->pstarted / 1024, res->ptouched / 1024, res->pguard / 1024);
	free(ts);
	return n;
}

static void kind(const char *name, enum how how, size_t size, int n) {
	struct result rs[ROUNDS];
	int got = n;
	printf("\n%s:\n", name);
	for (int k = 0; k < ROUNDS; k++) {
		int m = one(how, size, n, k + 1, k == 0, &rs[k]);
		if (m < got)
			got = m;
	}
	if (got != n) {
		fail("all threads start");
		return;
	}
	long long s = median3(rs[0].started, rs[1].started, rs[2].started);
	long long t = median3(rs[0].touched, rs[1].touched, rs[2].touched);
	long long j = median3(rs[0].joined, rs[1].joined, rs[2].joined);
	size_t st = rs[0].stacksize;
	printf("  per thread: stack %zu KB, written %zu KB; present: started %zu KB, touched %zu KB; free memory consumed (median of %d rounds): started %lld KB, touched %lld KB, after join %lld KB\n",
	       st / 1024, rs[0].writes / 1024, rs[0].pstarted / n / 1024, rs[0].ptouched / n / 1024, ROUNDS,
	       s / n / 1024, t / n / 1024, j / n / 1024);
	if (how != LAZY && size && st != size)
		fail("__stacksize is the size given to pthread_attr_setstacksize");
	for (int k = 0; k < ROUNDS; k++) {
		if (rs[k].pstarted != (size_t)n * st || rs[k].ptouched != (size_t)n * st)
			fail("the whole stack is present from the start");
		if (how != LAZY && rs[k].pguard != 0)
			fail("no page of the C library's guard is present");
		if (how == LAZY && rs[k].pguard != (size_t)n * pg)
			fail("the guard page made with mprotect stays present");
	}
}

int main(int argc, char **argv) {
	int n = argc > 1 ? atoi(argv[1]) : 32;
	pthread_attr_t attr;
	size_t ds = 0, dg = 0;
	stack_t ss;
	struct sigaction sa;

	setvbuf(stdout, NULL, _IOLBF, 0);
	pg = sysconf(_SC_PAGESIZE);
	asfd = open("/proc/self/as", O_RDONLY);
	if (asfd < 0) {
		perror("open /proc/self/as");
		return 2;
	}
	capmaps = 4096;
	maps = malloc(capmaps * sizeof *maps);
	memset(&ss, 0, sizeof ss);
	ss.ss_size = SIGSTKSZ;
	ss.ss_sp = malloc(ss.ss_size);
	sigaltstack(&ss, NULL);
	memset(&sa, 0, sizeof sa);
	sa.sa_handler = onfault;
	sa.sa_flags = SA_ONSTACK;
	sigaction(SIGSEGV, &sa, NULL);
	sigaction(SIGBUS, &sa, NULL);

	pthread_attr_init(&attr);
	pthread_attr_getstacksize(&attr, &ds);
	pthread_attr_getguardsize(&attr, &dg);
	pthread_attr_destroy(&attr);
	printf("default thread attributes: stack size %zu (%zu KB), guard size %zu; page size %zu; %d threads per round\n",
	       ds, ds / 1024, dg, pg, n);
	if (ds != KB(256) || dg != 4096)
		fail("the default attributes give a 256 KB stack and a 4 KB guard");
	printf("free memory at the start: %lld MB\n", freemem() >> 20);

	kind("default attributes (as runtime/cgo creates its threads)", DEFAULT, 0, n);
	kind("pthread_attr_setstacksize(256 KB)", SETSIZE, KB(256), n);
	kind("pthread_attr_setstacksize(1 MB)", SETSIZE, KB(1024), n);
	kind("pthread_attr_setstacksize(8 MB)", SETSIZE, KB(8192), n);
	kind("pthread_attr_setstack, 8 MB mapped with MAP_LAZY (and a PROT_NONE guard page below)", LAZY, KB(8192), n);

	printf("\nresult: %s\n", bad ? "differs" : "as stated");
	return bad;
}
