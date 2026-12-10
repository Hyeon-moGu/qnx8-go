/* Facts: on x86_64 the kernel saves and restores the floating point and
 * vector registers of a thread around a signal handler. The Go runtime's
 * signal handler uses vector registers, and its preemption signal arrives
 * at any instruction.
 *  - All 256 bits of ymm0 to ymm15 and mxcsr keep their values while a
 *    handler that changes them runs on the thread (2).
 *  - The same holds when the handler runs on an alternate signal stack
 *    (3).
 * The aarch64 build checks v0 to v31, fpcr and fpsr in the same way.
 *
 * The registers checked:
 *   - x86_64: ymm0 to ymm15 when CPUID and XCR0 report AVX, else xmm0 to
 *     xmm15. mxcsr in both cases.
 *   - aarch64: v0 to v31, fpcr and fpsr.
 * A worker thread runs rounds. A round loads a per-register pattern into
 * every register. It then spins in an assembly loop that keeps the values
 * only in the registers, stores them and compares. The SIGUSR1 handler is
 * installed with SA_SIGINFO. On the worker it loads a different pattern
 * into every one of those registers and returns without restoring them.
 * It counts the signals that interrupted the spin loop. The first time it
 * runs in a step, it also stores the registers to show that it changed
 * them.
 *
 * Steps:
 *  1. Rounds without signals, as a check of the method.
 *  2. Rounds for DURATION seconds while a second thread sends SIGUSR1 to
 *     the worker with pthread_kill as fast as it can.
 *  3. The same with the handler on an alternate signal stack. The worker
 *     calls sigaltstack and the handler is installed with SA_ONSTACK, as
 *     the Go runtime does.
 * The program exits 1 when a register changed in step 2 or 3. It exits 2
 * when it could not run or the handler did not change the registers, and
 * 0 otherwise. */
#include <errno.h>
#include <pthread.h>
#include <signal.h>
#include <stddef.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <ucontext.h>
#include <unistd.h>

#define DURATION 5	/* seconds of signals in steps 2 and 3 */
#define ITERS 100000	/* iterations of the spin loop in a round */
#define CHECKROUNDS 2000	/* rounds of step 1 */
#define ALTSIZE (64 << 10)

#if defined(__x86_64__)
#define NREG 16
#define NWORD 4		/* 64-bit words of a ymm register */
#define NCTL 1
static const char *const ctlname[] = {"mxcsr"};
/* Exceptions stay masked. The worker sets rounding toward zero and the
 * precision flag. The handler sets FZ, rounding down and the invalid
 * flag. */
static const uint64_t ctlwork[] = {0x7fa0}, ctlhand[] = {0xbf81};
#elif defined(__aarch64__)
#define NREG 32
#define NWORD 2		/* 64-bit words of a v register */
#define NCTL 2
static const char *const ctlname[] = {"fpcr", "fpsr"};
/* In fpcr the worker sets RMode toward zero and DN. The handler sets RMode
 * toward plus infinity and FZ. No trap is enabled. In fpsr the worker sets
 * IXC and IOC, and the handler sets UFC, OFC and DZC. */
static const uint64_t ctlwork[] = {0x02c00000, 0x11}, ctlhand[] = {0x01400000, 0x0e};
#else
#error "sigfpu needs x86_64 or aarch64"
#endif

/* regs is what a round loads and stores. The assembly below depends on
 * its offsets. Register i is at i*NWORD*8 and ctl is at 512. */
struct regs {
	uint64_t v[NREG][NWORD];
	uint64_t ctl[2];
};
_Static_assert(offsetof(struct regs, ctl) == 512, "the assembly uses offset 512 for ctl");

/* round(in, out, iters) loads in, spins iters times and stores into out.
 * clobber(p) loads p into the same registers and returns without
 * restoring them. On aarch64 that breaks the rule that d8 to d15 survive
 * a call, on purpose. store(out) stores the registers into out and
 * changes none. spin and spinend bound the spin loop. */
typedef void roundfn(const struct regs *, struct regs *, long);
typedef void clobberfn(const struct regs *);
typedef void storefn(struct regs *);

#define HID __attribute__((visibility("hidden")))
#define FUNC(f) ".globl " #f "\n.hidden " #f "\n.type " #f ", %function\n" #f ":\n"
#define LABEL(l) ".globl " #l "\n.hidden " #l "\n" #l ":\n"
#define R16(m) m(0) m(1) m(2) m(3) m(4) m(5) m(6) m(7) m(8) m(9) m(10) m(11) m(12) m(13) m(14) m(15)
#define R32(m) R16(m) m(16) m(17) m(18) m(19) m(20) m(21) m(22) m(23) m(24) m(25) m(26) m(27) m(28) m(29) m(30) m(31)

#if defined(__x86_64__)
HID extern roundfn sigfpu_round_sse, sigfpu_round_avx;
HID extern clobberfn sigfpu_clobber_sse, sigfpu_clobber_avx;
HID extern storefn sigfpu_store_sse, sigfpu_store_avx;
HID extern const char sigfpu_spin_sse[], sigfpu_spinend_sse[], sigfpu_spin_avx[], sigfpu_spinend_avx[];

#define LDX(i) "\tmovdqu " #i "*32(%rdi), %xmm" #i "\n"
#define STX(i) "\tmovdqu %xmm" #i ", " #i "*32(%rsi)\n"
#define SDX(i) "\tmovdqu %xmm" #i ", " #i "*32(%rdi)\n"
#define LDY(i) "\tvmovdqu " #i "*32(%rdi), %ymm" #i "\n"
#define STY(i) "\tvmovdqu %ymm" #i ", " #i "*32(%rsi)\n"
#define SDY(i) "\tvmovdqu %ymm" #i ", " #i "*32(%rdi)\n"

/* The arguments are in rdi, rsi and rdx. The round keeps the caller's
 * mxcsr on the stack, because its control bits survive a call. */
__asm__(".text\n"
	FUNC(sigfpu_round_sse)
	"\tsub $8, %rsp\n"
	"\tstmxcsr (%rsp)\n"
	"\tldmxcsr 512(%rdi)\n"
	R16(LDX)
	LABEL(sigfpu_spin_sse)
	"1:\tdec %rdx\n"
	"\tjnz 1b\n"
	LABEL(sigfpu_spinend_sse)
	R16(STX)
	"\tstmxcsr 512(%rsi)\n"
	"\tldmxcsr (%rsp)\n"
	"\tadd $8, %rsp\n"
	"\tret\n"
	".size sigfpu_round_sse, .-sigfpu_round_sse\n"

	FUNC(sigfpu_round_avx)
	"\tsub $8, %rsp\n"
	"\tstmxcsr (%rsp)\n"
	"\tldmxcsr 512(%rdi)\n"
	R16(LDY)
	LABEL(sigfpu_spin_avx)
	"1:\tdec %rdx\n"
	"\tjnz 1b\n"
	LABEL(sigfpu_spinend_avx)
	R16(STY)
	"\tstmxcsr 512(%rsi)\n"
	"\tldmxcsr (%rsp)\n"
	"\tadd $8, %rsp\n"
	"\tvzeroupper\n"
	"\tret\n"
	".size sigfpu_round_avx, .-sigfpu_round_avx\n"

	FUNC(sigfpu_clobber_sse)
	"\tldmxcsr 512(%rdi)\n"
	R16(LDX)
	"\tret\n"
	".size sigfpu_clobber_sse, .-sigfpu_clobber_sse\n"

	FUNC(sigfpu_clobber_avx)
	"\tldmxcsr 512(%rdi)\n"
	R16(LDY)
	"\tret\n"
	".size sigfpu_clobber_avx, .-sigfpu_clobber_avx\n"

	FUNC(sigfpu_store_sse)
	R16(SDX)
	"\tstmxcsr 512(%rdi)\n"
	"\tret\n"
	".size sigfpu_store_sse, .-sigfpu_store_sse\n"

	FUNC(sigfpu_store_avx)
	R16(SDY)
	"\tstmxcsr 512(%rdi)\n"
	"\tret\n"
	".size sigfpu_store_avx, .-sigfpu_store_avx\n");

static void cpuid(uint32_t leaf, uint32_t r[4]) {
	__asm__ volatile("cpuid" : "=a"(r[0]), "=b"(r[1]), "=c"(r[2]), "=d"(r[3]) : "a"(leaf), "c"(0));
}
#elif defined(__aarch64__)
HID extern roundfn sigfpu_round;
HID extern clobberfn sigfpu_clobber;
HID extern storefn sigfpu_store;
HID extern const char sigfpu_spin[], sigfpu_spinend[];

#define LDQ(i) "\tldr q" #i ", [x0, #(" #i "*16)]\n"
#define STQ(i) "\tstr q" #i ", [x1, #(" #i "*16)]\n"
#define SDQ(i) "\tstr q" #i ", [x0, #(" #i "*16)]\n"

/* The arguments are in x0, x1 and x2. The round saves d8 to d15, fpcr
 * and fpsr of the caller and restores them. hint #34 is bti c, which does
 * nothing without BTI. */
__asm__(".text\n"
	FUNC(sigfpu_round)
	"\thint #34\n"
	"\tstp d8, d9, [sp, #-80]!\n"
	"\tstp d10, d11, [sp, #16]\n"
	"\tstp d12, d13, [sp, #32]\n"
	"\tstp d14, d15, [sp, #48]\n"
	"\tmrs x3, fpcr\n"
	"\tmrs x4, fpsr\n"
	"\tstp x3, x4, [sp, #64]\n"
	"\tldr x3, [x0, #512]\n"
	"\tmsr fpcr, x3\n"
	"\tldr x3, [x0, #520]\n"
	"\tmsr fpsr, x3\n"
	R32(LDQ)
	LABEL(sigfpu_spin)
	"1:\tsubs x2, x2, #1\n"
	"\tb.ne 1b\n"
	LABEL(sigfpu_spinend)
	R32(STQ)
	"\tmrs x3, fpcr\n"
	"\tstr x3, [x1, #512]\n"
	"\tmrs x3, fpsr\n"
	"\tstr x3, [x1, #520]\n"
	"\tldp x3, x4, [sp, #64]\n"
	"\tmsr fpcr, x3\n"
	"\tmsr fpsr, x4\n"
	"\tldp d14, d15, [sp, #48]\n"
	"\tldp d12, d13, [sp, #32]\n"
	"\tldp d10, d11, [sp, #16]\n"
	"\tldp d8, d9, [sp], #80\n"
	"\tret\n"
	".size sigfpu_round, .-sigfpu_round\n"

	FUNC(sigfpu_clobber)
	"\thint #34\n"
	"\tldr x3, [x0, #512]\n"
	"\tmsr fpcr, x3\n"
	"\tldr x3, [x0, #520]\n"
	"\tmsr fpsr, x3\n"
	R32(LDQ)
	"\tret\n"
	".size sigfpu_clobber, .-sigfpu_clobber\n"

	FUNC(sigfpu_store)
	"\thint #34\n"
	R32(SDQ)
	"\tmrs x3, fpcr\n"
	"\tstr x3, [x0, #512]\n"
	"\tmrs x3, fpsr\n"
	"\tstr x3, [x0, #520]\n"
	"\tret\n"
	".size sigfpu_store, .-sigfpu_store\n");
#endif

/* The mode in use:
 *   - the round, clobber and store functions
 *   - the bounds of the spin loop
 *   - the register name
 *   - the number of 64-bit words of each register that a round checks */
static roundfn *round_;
static clobberfn *clobber;
static storefn *store;
static const char *spin, *spinend, *regname;
static int nword;

/* hpat is what the handler loads. The first time the handler runs on the
 * worker in a step, it stores the registers into hseen right after it
 * loaded hpat. That shows that the handler did change them. */
static struct regs hpat, hseen;
static volatile int seen;
static pthread_t worker;
static volatile int wready, stopwork, stopflood;
static volatile long handled, inloop, onalt, elsewhere;
static long sent;
static char *altmem;	/* the alternate signal stack */
static char *altbase;	/* altmem while step 3 runs, else NULL */

/* run holds the counts of one step. */
struct run {
	int alt, err;
	long max;	/* rounds to run, 0 for until stopped */
	long rounds, changed, chlow, chhigh, chctl;
	char first[512];
};

static void onusr1(int sig, siginfo_t *si, void *ctx) {
	ucontext_t *uc = ctx;
	uintptr_t pc = GET_REGIP(&uc->uc_mcontext.cpu);
	char here;
	(void)sig;
	(void)si;
	if (!pthread_equal(pthread_self(), worker)) {
		elsewhere++;
		return;
	}
	handled++;
	if (pc >= (uintptr_t)spin && pc <= (uintptr_t)spinend)
		inloop++;
	if (altbase != NULL && &here >= altbase && &here < altbase + ALTSIZE)
		onalt++;
	clobber(&hpat);
	if (!seen) {
		seen = 1;
		store(&hseen);
	}
}

static uint64_t workword(int i, int w, long n) {
	return 0xa5a5000000000000ULL ^ ((uint64_t)i << 40) ^ ((uint64_t)w << 32) ^ (uint32_t)n;
}

static void fill(struct regs *r, long n) {
	int i, w;
	memset(r, 0, sizeof *r);
	for (i = 0; i < NREG; i++)
		for (w = 0; w < NWORD; w++)
			r->v[i][w] = workword(i, w, n);
	for (i = 0; i < NCTL; i++)
		r->ctl[i] = ctlwork[i];
}

static void hex(char *buf, size_t len, const uint64_t *v) {
	size_t o = 0;
	int w;
	for (w = nword - 1; w >= 0 && o < len; w--)
		o += snprintf(buf + o, len - o, "%s%016llx", w == nword - 1 ? "0x" : "_", (unsigned long long)v[w]);
}

/* check compares one round and counts it in r. */
static void check(struct run *r, const struct regs *in, const struct regs *out, long n) {
	char a[96], b[96];
	int i, w, lo = 0, hi = 0, ctl = 0, firstreg = -1, firstctl = -1;
	for (i = 0; i < NREG; i++)
		for (w = 0; w < nword; w++)
			if (in->v[i][w] != out->v[i][w]) {
				if (w < 2)
					lo = 1;
				else
					hi = 1;
				if (firstreg < 0)
					firstreg = i;
			}
	for (i = 0; i < NCTL; i++)
		if (in->ctl[i] != out->ctl[i]) {
			ctl = 1;
			if (firstctl < 0)
				firstctl = i;
		}
	r->rounds++;
	if (!lo && !hi && !ctl)
		return;
	r->chlow += lo;
	r->chhigh += hi;
	r->chctl += ctl;
	if (r->changed++ != 0)
		return;
	if (firstreg >= 0) {
		hex(a, sizeof a, in->v[firstreg]);
		hex(b, sizeof b, out->v[firstreg]);
		snprintf(r->first, sizeof r->first, "round %ld, %s%d: loaded %s, stored %s%s", n, regname, firstreg, a, b,
			 memcmp(out->v[firstreg], hpat.v[firstreg], nword * 8) == 0 ? ", the value the handler loaded" : "");
	} else {
		snprintf(r->first, sizeof r->first, "round %ld, %s: loaded 0x%llx, stored 0x%llx%s", n, ctlname[firstctl],
			 (unsigned long long)in->ctl[firstctl], (unsigned long long)out->ctl[firstctl],
			 out->ctl[firstctl] == hpat.ctl[firstctl] ? ", the value the handler loaded" : "");
	}
}

static void *work(void *a) {
	struct run *r = a;
	struct regs in, out;
	stack_t ss;
	long n;

	if (r->alt) {
		memset(&ss, 0, sizeof ss);
		ss.ss_sp = altmem;
		ss.ss_size = ALTSIZE;
		if (sigaltstack(&ss, NULL) != 0) {
			r->err = errno;
			wready = 1;
			return NULL;
		}
	}
	worker = pthread_self();
	wready = 1;
	for (n = 0; !stopwork && (r->max == 0 || n < r->max); n++) {
		fill(&in, n);
		memset(&out, 0, sizeof out);
		round_(&in, &out, ITERS);
		check(r, &in, &out, n);
	}
	if (r->alt) {
		ss.ss_flags = SS_DISABLE;
		sigaltstack(&ss, NULL);
	}
	return NULL;
}

static void *flood(void *a) {
	while (!stopflood) {
		pthread_kill(worker, SIGUSR1);
		sent++;
	}
	return a;
}

/* step runs one step. With sig set, a flooder sends SIGUSR1 for
 * DURATION seconds. With alt set, the handler runs on an alternate
 * signal stack. It returns 0 when the step ran. */
static int step(struct run *r, int sig, int alt) {
	struct sigaction sa;
	struct timespec d = {DURATION, 0}, y = {0, 1000000};
	pthread_t wt, ft;

	memset(r, 0, sizeof *r);
	r->alt = alt;
	r->max = sig ? 0 : CHECKROUNDS;
	altbase = alt ? altmem : NULL;
	handled = inloop = onalt = elsewhere = sent = 0;
	wready = stopwork = stopflood = seen = 0;
	memset(&hseen, 0, sizeof hseen);

	memset(&sa, 0, sizeof sa);
	sa.sa_sigaction = onusr1;
	sigemptyset(&sa.sa_mask);
	sa.sa_flags = SA_SIGINFO | (alt ? SA_ONSTACK : 0);
	if (sigaction(SIGUSR1, &sa, NULL) != 0) {
		printf("sigaction failed: %s\n", strerror(errno));
		return -1;
	}
	if (pthread_create(&wt, NULL, work, r) != 0) {
		printf("pthread_create failed\n");
		return -1;
	}
	while (!wready)
		nanosleep(&y, NULL);
	if (r->err) {
		pthread_join(wt, NULL);
		printf("sigaltstack failed: %s\n", strerror(r->err));
		return -1;
	}
	if (sig) {
		if (pthread_create(&ft, NULL, flood, NULL) != 0) {
			printf("pthread_create failed\n");
			return -1;
		}
		while (nanosleep(&d, &d) != 0 && errno == EINTR)
			;
		stopflood = 1;
		pthread_join(ft, NULL);
		stopwork = 1;
	}
	pthread_join(wt, NULL);
	return 0;
}

static void report(const char *what, const struct run *r) {
	char parts[160];
	if (regname[0] == 'y')
		snprintf(parts, sizeof parts, "low 128 bits %ld, high 128 bits %ld, %s %ld", r->chlow, r->chhigh, ctlname[0],
			 r->chctl);
	else if (NCTL == 2)
		snprintf(parts, sizeof parts, "vector registers %ld, %s or %s %ld", r->chlow, ctlname[0],
			 ctlname[NCTL - 1], r->chctl);
	else
		snprintf(parts, sizeof parts, "vector registers %ld, %s %ld", r->chlow, ctlname[0], r->chctl);
	printf("%s: %ld rounds, %ld signals sent, %ld handled on the worker (%ld interrupted the spin loop", what,
	       r->rounds, sent, handled, inloop);
	if (r->alt)
		printf(", %ld ran on the alternate stack", onalt);
	printf("), %ld handled elsewhere, %ld rounds with a changed register (%s)\n", elsewhere, r->changed, parts);
	if (r->changed)
		printf("  first change: %s\n", r->first);
}

/* handlerseen reports what the handler stored after it loaded hpat. It
 * returns 0 when every register checked held hpat. */
static int handlerseen(void) {
	char a[96], b[96];
	int i;
	if (!seen) {
		printf("  the handler did not run on the worker\n");
		return -1;
	}
	for (i = 0; i < NREG; i++)
		if (memcmp(hseen.v[i], hpat.v[i], nword * 8) != 0) {
			hex(a, sizeof a, hpat.v[i]);
			hex(b, sizeof b, hseen.v[i]);
			printf("  in the handler, after it loaded %s into %s%d, the register held %s\n", a, regname, i, b);
			return -1;
		}
	for (i = 0; i < NCTL; i++)
		if (hseen.ctl[i] != hpat.ctl[i]) {
			printf("  in the handler, after it loaded 0x%llx into %s, the register held 0x%llx\n",
			       (unsigned long long)hpat.ctl[i], ctlname[i], (unsigned long long)hseen.ctl[i]);
			return -1;
		}
	printf("  in the handler, every register checked held the handler's pattern after it loaded it\n");
	return 0;
}

int main(void) {
	struct run r1, r2, r3;
	int i, w, bad;

	setvbuf(stdout, NULL, _IOLBF, 0);
#if defined(__x86_64__)
	{
		uint32_t c1[4], lo = 0, hi = 0;
		int osxsave, avx, ymm = 0;
		cpuid(1, c1);
		osxsave = (c1[2] >> 27) & 1;
		avx = (c1[2] >> 28) & 1;
		if (osxsave) {
			__asm__ volatile("xgetbv" : "=a"(lo), "=d"(hi) : "c"(0));
			ymm = avx && (lo & 6) == 6;
		}
		printf("CPUID OSXSAVE %d, AVX %d, XCR0 0x%llx\n", osxsave, avx,
		       osxsave ? ((unsigned long long)hi << 32 | lo) : 0ULL);
		if (ymm) {
			round_ = sigfpu_round_avx;
			clobber = sigfpu_clobber_avx;
			store = sigfpu_store_avx;
			spin = sigfpu_spin_avx;
			spinend = sigfpu_spinend_avx;
			regname = "ymm";
			nword = 4;
			printf("checking ymm0 to ymm15 (their low halves are xmm0 to xmm15) and mxcsr\n");
		} else {
			round_ = sigfpu_round_sse;
			clobber = sigfpu_clobber_sse;
			store = sigfpu_store_sse;
			spin = sigfpu_spin_sse;
			spinend = sigfpu_spinend_sse;
			regname = "xmm";
			nword = 2;
			printf("AVX is not supported by the CPU or not enabled by the OS, so the high halves of ymm0 to ymm15 are not checked\n");
			printf("checking xmm0 to xmm15 and mxcsr\n");
		}
	}
#elif defined(__aarch64__)
	round_ = sigfpu_round;
	clobber = sigfpu_clobber;
	store = sigfpu_store;
	spin = sigfpu_spin;
	spinend = sigfpu_spinend;
	regname = "v";
	nword = 2;
	printf("checking v0 to v31, fpcr and fpsr\n");
#endif
	for (i = 0; i < NREG; i++)
		for (w = 0; w < NWORD; w++)
			hpat.v[i][w] = 0x5a5a000000000000ULL ^ ((uint64_t)i << 40) ^ ((uint64_t)w << 32) ^ 0xffffffffULL;
	for (i = 0; i < NCTL; i++)
		hpat.ctl[i] = ctlhand[i];
	altmem = malloc(ALTSIZE);
	if (altmem == NULL) {
		printf("malloc failed\n");
		return 2;
	}

	if (step(&r1, 0, 0) != 0)
		return 2;
	report("1 no signals", &r1);
	if (r1.changed) {
		printf("a register changed without signals, so the method does not work here\n");
		return 2;
	}
	if (step(&r2, 1, 0) != 0)
		return 2;
	report("2 SIGUSR1 by pthread_kill, handler on the thread stack", &r2);
	bad = handlerseen();
	if (step(&r3, 1, 1) != 0)
		return 2;
	report("3 SIGUSR1 by pthread_kill, handler on an alternate signal stack", &r3);
	bad |= handlerseen();
	if (r2.changed || r3.changed) {
		printf("registers changed across a signal handler\n");
		return 1;
	}
	if (bad) {
		printf("the handler did not change the registers, so steps 2 and 3 show nothing\n");
		return 2;
	}
	printf("no register changed across a signal handler\n");
	return 0;
}
