/* Facts about the thread-local variables of an executable that the SDP's
 * GCC driver links from two objects. They hold for a position-dependent
 * executable (-no-pie), which is how the external link of cmd/link builds
 * a Go program. They also hold for the driver's default PIE.
 *  - Every variable sits at the same offset from the thread pointer in
 *    the main thread and in every pthread, in PIE and non-PIE alike.
 *  - On x86_64 (variant II), the offsets are negative. The block lies just
 *    below the thread pointer, with its size rounded up to its PT_TLS
 *    alignment. Here it starts at -192.
 *  - On aarch64le (variant I), the offsets are positive. The block starts
 *    at 16 rounded up to the PT_TLS alignment. Here the alignment is 64,
 *    so the block starts at 64.
 *  - In a new pthread, before any write, initialised variables (.tdata)
 *    hold their initial values. Zero variables (.tbss) read 0, and so
 *    does a 64-byte-aligned array.
 *  - The same holds for a thread created after another thread wrote all
 *    its copies and exited.
 *  - The addresses one object computes for the variables of the other
 *    equal the ones the defining object computes. Requested alignments
 *    are honoured.
 * A C thread that enters Go therefore finds g of Go nil, because g is a
 * .tbss variable. The program exits 1 when an observation differs from
 * these facts. */
#include <pthread.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>
#include <sys/link.h>

#ifndef PT_TLS
#define PT_TLS 7 /* ELF gABI */
#endif

__thread long a_init = 0x1111111111111111;		/* .tdata */
__thread long a_zero;					/* .tbss */
__thread void *a_g;					/* .tbss, like Go's g */
__thread long a_al32 __attribute__((aligned(32))) = 0x4444; /* .tdata */
__thread unsigned char a_big[64] __attribute__((aligned(64))); /* .tbss */

extern __thread long b_init, b_zero;
extern __thread int b_init32;
long *b_init_addr(void);
long *b_zero_addr(void);

enum { NV = 8 };
static const char *const vname[NV] = {
	"a_init (main.c, .tdata, 8 bytes)", "a_zero (main.c, .tbss, 8 bytes)",
	"a_g (main.c, .tbss, 8 bytes)", "a_al32 (main.c, .tdata, aligned 32)",
	"a_big (main.c, .tbss, 64 bytes aligned 64)", "b_init (b.c, .tdata, 8 bytes)",
	"b_zero (b.c, .tbss, 8 bytes)", "b_init32 (b.c, .tdata, 4 bytes)"};
static const size_t vsize[NV] = {8, 8, 8, 8, 64, 8, 8, 4};
static const size_t valign[NV] = {8, 8, 8, 32, 64, 8, 8, 4};
/* Expected first value of the first 8 bytes, or of 4 bytes for b_init32.
 * It is 0 for .tbss. */
static const long vinit[NV] = {0x1111111111111111, 0, 0, 0x4444, 0, 0x2222222222222222, 0, 0x33333333};

static void addrs(unsigned char *p[NV]) {
	p[0] = (unsigned char *)&a_init;
	p[1] = (unsigned char *)&a_zero;
	p[2] = (unsigned char *)&a_g;
	p[3] = (unsigned char *)&a_al32;
	p[4] = a_big;
	p[5] = (unsigned char *)&b_init;
	p[6] = (unsigned char *)&b_zero;
	p[7] = (unsigned char *)&b_init32;
}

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

static int bad;
static long off0[NV];
static int have_off0;

static void fail(const char *what) {
	printf("  FACT DIFFERS: %s\n", what);
	bad = 1;
}

/* Print offsets and values, and check them when fresh. */
static void report(const char *who, int fresh, unsigned char *keep[NV]) {
	unsigned char *p[NV];
	long tp = thread_pointer();
	addrs(p);
	printf("%s:\n", who);
	for (int i = 0; i < NV; i++) {
		long off = (long)p[i] - tp;
		long v = vsize[i] == 4 ? (long)*(int *)p[i] : *(long *)p[i];
		int zero = 1;
		for (size_t k = 0; k < vsize[i]; k++)
			zero &= p[i][k] == 0;
		int ok = vinit[i] == 0 ? zero : v == vinit[i];
		printf("  %-44s offset from the thread pointer %5ld, %s %#lx%s%s\n", vname[i], off,
		       fresh ? "value before any write" : "value", v,
		       fresh ? (ok ? (vinit[i] == 0 ? " (all bytes zero)" : " (initial value)") : " (NOT FRESH)") : "",
		       (uintptr_t)p[i] % valign[i] ? " MISALIGNED" : "");
		if (fresh && !ok)
			fail("a variable does not hold its initial value in a fresh thread");
		if ((uintptr_t)p[i] % valign[i])
			fail("a variable is not aligned as requested");
#if defined(__x86_64__)
		if (off >= 0)
			fail("an offset is not negative");
#else
		if (off < 16)
			fail("an offset is below 16");
#endif
		if (have_off0 && off != off0[i])
			fail("an offset differs from the main thread's");
		if (!have_off0)
			off0[i] = off;
		if (keep)
			keep[i] = p[i];
	}
	have_off0 = 1;
	if (b_init_addr() != (long *)p[5] || b_zero_addr() != (long *)p[6])
		fail("b.c computes other addresses for its variables than main.c");
	printf("  addresses b.c computes for b_init, b_zero: %s\n",
	       b_init_addr() == (long *)p[5] && b_zero_addr() == (long *)p[6] ? "equal to main.c's" : "DIFFERENT");
}

static void scribble(long tag) {
	a_init = tag;
	a_zero = tag;
	a_g = (void *)tag;
	a_al32 = tag;
	memset(a_big, 0x5a, sizeof a_big);
	b_init = tag;
	b_zero = tag;
	b_init32 = (int)tag;
}

static unsigned char *first[NV];

static void *thr1(void *a) {
	report("pthread 1 (new)", 1, first);
	scribble(0x7777);
	return a;
}

static void *thr2(void *a) {
	unsigned char *p[NV];
	report("pthread 2 (created after pthread 1 wrote its copies, exited and was joined)", 1, p);
	printf("  pthread 2's variables are at %s addresses as pthread 1's\n",
	       memcmp(p, first, sizeof p) == 0 ? "the same" : "other");
	scribble(0x8888);
	return a;
}

static int phdr(struct dl_phdr_info *info, size_t size, void *data) {
	(void)size;
	if (*(int *)data)
		return 1; /* the first object is the executable */
	*(int *)data = 1;
	for (int i = 0; i < info->dlpi_phnum; i++)
		if (info->dlpi_phdr[i].p_type == PT_TLS)
			printf("executable's PT_TLS segment: filesz %lu, memsz %lu, align %lu\n",
			       (unsigned long)info->dlpi_phdr[i].p_filesz, (unsigned long)info->dlpi_phdr[i].p_memsz,
			       (unsigned long)info->dlpi_phdr[i].p_align);
	return 1;
}

int main(void) {
	int seen = 0;
	dl_iterate_phdr((Dl_Iterate_Phdr_t)phdr, &seen);
	report("main thread (before any write)", 1, NULL);
	scribble(0x6666);

	pthread_t t;
	pthread_create(&t, NULL, thr1, NULL);
	pthread_join(t, NULL);
	pthread_create(&t, NULL, thr2, NULL);
	pthread_join(t, NULL);
	if (a_init != 0x6666 || a_zero != 0x6666)
		fail("the main thread's copies changed when other threads wrote theirs");
	printf("main thread's copies after the pthreads wrote theirs: %s\n",
	       a_init == 0x6666 && a_zero == 0x6666 ? "unchanged" : "CHANGED");
	printf("%s\n", bad ? "result: an observation differs from the stated facts" : "result: as stated");
	return bad;
}
