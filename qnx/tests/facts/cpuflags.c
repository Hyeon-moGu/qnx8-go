/* Facts about what a QNX 8.0 program can learn about the instruction set
 * extensions of the CPU. The auxiliary vector code of the Go runtime and
 * internal/cpu use them. The program shows:
 *  - The auxiliary vector that the loader passes. The program reads it
 *    through _auxv of libc (<sys/auxv.h>), and after the NULL that ends
 *    envp on the initial stack, where rt0 finds it. It shows whether both
 *    are the same, and the entries. In particular, it shows whether
 *    AT_HWCAP or AT_HWCAP2 (26) is present. AT_HWCAP is 16 on Linux and 25
 *    in the FreeBSD numbering of <devs/sys/elf_common.h>. It also shows
 *    whether the padding after each int a_type is zero, so that the vector
 *    reads as pairs of 64-bit words, like the Linux vector.
 *  - The CPU flags of the system page, SYSPAGE_ENTRY(cpuinfo)->flags, for
 *    every CPU. They are decoded with the AARCH64_CPU_FLAG_* or
 *    X86_64_CPU_* names of <aarch64/syspage.h> or <x86_64/syspage.h>. The
 *    program also shows __cpu_flags, the copy that libc keeps.
 *  - On aarch64le, whether reading ID_AA64ISAR0_EL1, ID_AA64ISAR1_EL1,
 *    ID_AA64PFR0_EL1 and MIDR_EL1 with MRS works in a user program or
 *    raises SIGILL. It shows the ISAR0 fields that internal/cpu of Go
 *    decodes, and how they compare with the system page flags.
 *  - On x86_64, the CPUID bits that internal/cpu of Go reads, XCR0 from
 *    XGETBV, and how CPUID compares with the system page flags. */
#include <setjmp.h>
#include <signal.h>
#include <stddef.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>
#include <sys/auxv.h>
#include <sys/cpuinline.h>
#include <sys/syspage.h>

static const char *atname(int t) {
	switch (t) {
	case AT_NULL: return "AT_NULL";
	case AT_IGNORE: return "AT_IGNORE";
	case AT_EXECFD: return "AT_EXECFD";
	case AT_PHDR: return "AT_PHDR";
	case AT_PHENT: return "AT_PHENT";
	case AT_PHNUM: return "AT_PHNUM";
	case AT_PAGESZ: return "AT_PAGESZ";
	case AT_BASE: return "AT_BASE";
	case AT_FLAGS: return "AT_FLAGS";
	case AT_ENTRY: return "AT_ENTRY";
	case AT_NOTELF: return "AT_NOTELF";
	case AT_UID: return "AT_UID";
	case AT_EUID: return "AT_EUID";
	case AT_GID: return "AT_GID";
	case AT_EGID: return "AT_EGID";
	case AT_RANDOM: return "AT_RANDOM";
	case AT_FREE_STACK: return "AT_FREE_STACK";
	case AT_INTP_DEVICE: return "AT_INTP_DEVICE";
	case AT_INTP_INODE: return "AT_INTP_INODE";
	case AT_EXEFILE: return "AT_EXEFILE";
	case AT_LIBPATH: return "AT_LIBPATH";
	case AT_DATA: return "AT_DATA";
	case AT_LDPROF: return "AT_LDPROF";
	}
	return "not in <sys/auxv.h>";
}

/* Entries whose value is an address. They are printed as addresses, not
 * as numbers. */
static int isaddr(int t) {
	return t == AT_PHDR || t == AT_BASE || t == AT_ENTRY || t == AT_RANDOM || t == AT_EXEFILE ||
	       t == AT_LIBPATH || t == AT_DATA || t == AT_FREE_STACK;
}

static void auxv(char **envp) {
	char **p = envp;
	while (*p != NULL)
		p++;
	auxv_t *stack = (auxv_t *)(p + 1);
	printf("auxv after envp's NULL at %s libc's _auxv\n", (void *)stack == (void *)_auxv ? "the same address as" : "a DIFFERENT address from");
	int n = 0, hw16 = 0, hw25 = 0, hw26 = 0, plat = 0, padzero = 1;
	for (auxv_t *a = _auxv; a->a_type != AT_NULL; a++, n++) {
		unsigned char pad[offsetof(auxv_t, a_un) - sizeof a->a_type];
		memcpy(pad, (char *)a + sizeof a->a_type, sizeof pad);
		for (size_t i = 0; i < sizeof pad; i++)
			padzero &= pad[i] == 0;
		if (isaddr(a->a_type))
			printf("  auxv[%d]: type %2d %-20s an address\n", n, a->a_type, atname(a->a_type));
		else
			printf("  auxv[%d]: type %2d %-20s value %ld (0x%lx)\n", n, a->a_type, atname(a->a_type), a->a_un.a_val,
			       (unsigned long)a->a_un.a_val);
		hw16 |= a->a_type == 16;
		hw25 |= a->a_type == 25;
		hw26 |= a->a_type == 26;
		plat |= a->a_type == 15;
	}
	printf("auxv: %d entries before AT_NULL; type 16 (Linux AT_HWCAP) %s, type 25 (FreeBSD AT_HWCAP) %s, type 26 (AT_HWCAP2) %s, type 15 (Linux AT_PLATFORM) %s\n",
	       n, hw16 ? "present" : "absent", hw25 ? "present" : "absent", hw26 ? "present" : "absent", plat ? "present" : "absent");
	printf("auxv_t: %zu bytes, a_type %zu bytes, a_un at offset %zu; the bytes between them are %s in every entry\n", sizeof(auxv_t),
	       sizeof(_auxv->a_type), offsetof(auxv_t, a_un), padzero ? "zero" : "NOT all zero");
}

struct flag {
	uint64_t bit;
	const char *name;
};

#define F(x) {x, #x}
#if defined(__aarch64__)
static const struct flag flags[] = {
	F(AARCH64_CPU_FLAG_SMP), F(AARCH64_CPU_FLAG_SIMD), F(AARCH64_CPU_FLAG_CC_INCR_32),
	F(AARCH64_CPU_FLAG_S32G_TLB_ERRATA), F(AARCH64_CPU_FLAG_IMX8QM_TLB_ERRATA), F(AARCH64_CPU_SPECTRE_V2_FIX),
	F(AARCH64_CPU_SPECTRE_V2_MMU), F(AARCH64_CPU_ACTLR), F(AARCH64_CPU_FLAG_LSE), F(AARCH64_CPU_FLAG_VHE),
	F(AARCH64_CPU_PAUTH), F(AARCH64_CPU_FLAG_KRYO_TLB), F(AARCH64_CPU_SSBS), F(AARCH64_CPU_FLAG_AES),
	F(AARCH64_CPU_FLAG_PMULL), F(AARCH64_CPU_FLAG_SHA1), F(AARCH64_CPU_FLAG_SHA256), F(AARCH64_CPU_FLAG_SHA512),
	F(AARCH64_CPU_FLAG_SHA3), F(AARCH64_CPU_FLAG_RNDR), F(AARCH64_CPU_FLAG_ICACHE_COHERENT), F(AARCH64_CPU_FLAG_SVE),
	F(AARCH64_CPU_FLAG_ERRATA_TLB_TFA), F(AARCH64_CPU_FLAG_ERRATA_SB_TR), F(AARCH64_CPU_FLAG_ERRATA_TC_TR),
	F(AARCH32_CPU_FLAG_V6), F(AARCH32_CPU_FLAG_V7_MP), F(AARCH32_CPU_FLAG_V7), F(AARCH32_CPU_FLAG_IDIV),
	F(AARCH32_CPU_FLAG_VFP_D32), F(CPU_FLAG_MMU), F(CPU_FLAG_FPU),
};
#elif defined(__x86_64__)
static const struct flag flags[] = {
	F(X86_64_CPU_CPUID), F(X86_64_CPU_RDTSC), F(X86_64_CPU_INVLPG), F(X86_64_CPU_WP), F(X86_64_CPU_BSWAP),
	F(X86_64_CPU_MMX), F(X86_64_CPU_CMOV), F(X86_64_CPU_PSE), F(X86_64_CPU_PGE), F(X86_64_CPU_MTRR),
	F(X86_64_CPU_SEP), F(X86_64_CPU_SIMD), F(X86_64_CPU_FXSR), F(X86_64_CPU_PAE), F(X86_64_CPU_NX),
	F(X86_64_CPU_SSE2), F(X86_64_CPU_AVX), F(X86_64_CPU_XSAVE), F(X86_64_CPU_PAT), F(X86_64_CPU_PTESPLIT_TLBFLUSH),
	F(X86_64_CPU_PCID), F(X86_64_CPU_INVARIANT_TSC), F(X86_64_CPU_RDRAND), F(X86_64_CPU_RDSEED),
	F(X86_64_CPU_FSGSBASE), F(X86_64_CPU_TSC_DEADLINE), F(CPU_FLAG_MMU), F(CPU_FLAG_FPU),
};
#endif

static void syspage(void) {
	struct cpuinfo_entry *ci = SYSPAGE_ENTRY(cpuinfo);
	int ncpu = _syspage_ptr->num_cpu;
	uint64_t first = ci[0].flags, known = 0;
	int same = 1;
	for (int i = 0; i < ncpu; i++) {
		printf("syspage cpuinfo[%d].flags 0x%llx\n", i, (unsigned long long)ci[i].flags);
		same &= ci[i].flags == first;
	}
	printf("syspage: %d CPUs, flags %s\n", ncpu, same ? "the same on every CPU" : "DIFFER between CPUs");
	printf("syspage cpuinfo[0].flags set:");
	for (size_t i = 0; i < sizeof flags / sizeof flags[0]; i++) {
		known |= flags[i].bit;
		if (first & flags[i].bit)
			printf(" %s", flags[i].name);
	}
	printf("\nsyspage cpuinfo[0].flags clear:");
	for (size_t i = 0; i < sizeof flags / sizeof flags[0]; i++)
		if (!(first & flags[i].bit))
			printf(" %s", flags[i].name);
	printf("\nsyspage cpuinfo[0].flags bits without a name in the header: 0x%llx\n", (unsigned long long)(first & ~known));
	printf("libc __cpu_flags 0x%llx (%s cpuinfo[0].flags)\n", (unsigned long long)__cpu_flags,
	       __cpu_flags == first ? "equal to" : "DIFFERENT from");
}

#if defined(__aarch64__)
static sigjmp_buf jb;

static void onill(int s) {
	(void)s;
	siglongjmp(jb, 1);
}

static uint64_t mrs_isar0(void) {
	uint64_t v;
	__asm__ volatile("mrs %0, ID_AA64ISAR0_EL1" : "=r"(v));
	return v;
}

static uint64_t mrs_isar1(void) {
	uint64_t v;
	__asm__ volatile("mrs %0, ID_AA64ISAR1_EL1" : "=r"(v));
	return v;
}

static uint64_t mrs_pfr0(void) {
	uint64_t v;
	__asm__ volatile("mrs %0, ID_AA64PFR0_EL1" : "=r"(v));
	return v;
}

static uint64_t mrs_midr(void) {
	uint64_t v;
	__asm__ volatile("mrs %0, MIDR_EL1" : "=r"(v));
	return v;
}

/* Read a system register with f. Return 0 if that raised SIGILL. */
static int readreg(const char *name, uint64_t (*f)(void), uint64_t *v) {
	if (sigsetjmp(jb, 1) != 0) {
		printf("MRS %-16s raised SIGILL\n", name);
		return 0;
	}
	*v = f();
	printf("MRS %-16s read 0x%016llx\n", name, (unsigned long long)*v);
	return 1;
}

static unsigned field(uint64_t r, int lo) { return (unsigned)(r >> lo) & 0xf; }

static void compare(const char *what, int fromreg, uint64_t flag, const char *flagname) {
	int fromflag = (__cpu_flags & flag) != 0;
	printf("  %-8s ID register %s, syspage %s %s -> %s\n", what, fromreg ? "yes" : "no", flagname, fromflag ? "set" : "clear",
	       fromreg == fromflag ? "agree" : "DISAGREE");
}

static void idregs(void) {
	struct sigaction sa, old;
	memset(&sa, 0, sizeof sa);
	sa.sa_handler = onill;
	sigemptyset(&sa.sa_mask);
	sigaction(SIGILL, &sa, &old);
	uint64_t isar0 = 0, isar1, pfr0, midr;
	int ok0 = readreg("ID_AA64ISAR0_EL1", mrs_isar0, &isar0);
	readreg("ID_AA64ISAR1_EL1", mrs_isar1, &isar1);
	readreg("ID_AA64PFR0_EL1", mrs_pfr0, &pfr0);
	readreg("MIDR_EL1", mrs_midr, &midr);
	sigaction(SIGILL, &old, NULL);
	if (!ok0)
		return;
	printf("ID_AA64ISAR0_EL1 fields: AES %u, SHA1 %u, SHA2 %u, CRC32 %u, Atomic %u, SHA3 %u\n", field(isar0, 4), field(isar0, 8),
	       field(isar0, 12), field(isar0, 16), field(isar0, 20), field(isar0, 32));
	printf("ID registers (as Go's internal/cpu decodes them) against the system page flags:\n");
	compare("AES", field(isar0, 4) >= 1, AARCH64_CPU_FLAG_AES, "AARCH64_CPU_FLAG_AES");
	compare("PMULL", field(isar0, 4) >= 2, AARCH64_CPU_FLAG_PMULL, "AARCH64_CPU_FLAG_PMULL");
	compare("SHA1", field(isar0, 8) >= 1, AARCH64_CPU_FLAG_SHA1, "AARCH64_CPU_FLAG_SHA1");
	compare("SHA2", field(isar0, 12) >= 1, AARCH64_CPU_FLAG_SHA256, "AARCH64_CPU_FLAG_SHA256");
	compare("SHA512", field(isar0, 12) >= 2, AARCH64_CPU_FLAG_SHA512, "AARCH64_CPU_FLAG_SHA512");
	compare("SHA3", field(isar0, 32) >= 1, AARCH64_CPU_FLAG_SHA3, "AARCH64_CPU_FLAG_SHA3");
	compare("ATOMICS", field(isar0, 20) >= 2, AARCH64_CPU_FLAG_LSE, "AARCH64_CPU_FLAG_LSE");
	printf("  CRC32    ID register %s, no system page flag for it\n", field(isar0, 16) >= 1 ? "yes" : "no");
}
#endif

#if defined(__x86_64__)
static void cpuid(uint32_t leaf, uint32_t sub, uint32_t r[4]) {
	__asm__ volatile("cpuid" : "=a"(r[0]), "=b"(r[1]), "=c"(r[2]), "=d"(r[3]) : "a"(leaf), "c"(sub));
}

static void compare(const char *what, int fromcpuid, uint64_t flag, const char *flagname) {
	int fromflag = (__cpu_flags & flag) != 0;
	printf("  %-8s CPUID %s, syspage %s %s -> %s\n", what, fromcpuid ? "yes" : "no", flagname, fromflag ? "set" : "clear",
	       fromcpuid == fromflag ? "agree" : "DISAGREE");
}

static void x86(void) {
	uint32_t r0[4], r1[4], r7[4];
	cpuid(0, 0, r0);
	cpuid(1, 0, r1);
	printf("CPUID leaf 1: ECX 0x%08x EDX 0x%08x\n", r1[2], r1[3]);
	if (r0[0] >= 7) {
		cpuid(7, 0, r7);
		printf("CPUID leaf 7: EBX 0x%08x ECX 0x%08x\n", r7[1], r7[2]);
	} else
		memset(r7, 0, sizeof r7);
	int osxsave = (r1[2] >> 27) & 1;
	printf("CPUID: SSE3 %u, PCLMULQDQ %u, SSSE3 %u, FMA %u, SSE4.1 %u, SSE4.2 %u, POPCNT %u, AES %u, OSXSAVE %u, AVX %u, RDRAND %u; "
	       "BMI1 %u, AVX2 %u, BMI2 %u, ERMS %u, AVX512F %u, SHA %u\n",
	       r1[2] & 1, (r1[2] >> 1) & 1, (r1[2] >> 9) & 1, (r1[2] >> 12) & 1, (r1[2] >> 19) & 1, (r1[2] >> 20) & 1,
	       (r1[2] >> 23) & 1, (r1[2] >> 25) & 1, osxsave, (r1[2] >> 28) & 1, (r1[2] >> 30) & 1, (r7[1] >> 3) & 1,
	       (r7[1] >> 5) & 1, (r7[1] >> 8) & 1, (r7[1] >> 9) & 1, (r7[1] >> 16) & 1, (r7[1] >> 29) & 1);
	if (osxsave) {
		uint32_t lo, hi;
		__asm__ volatile("xgetbv" : "=a"(lo), "=d"(hi) : "c"(0));
		printf("XGETBV(0) XCR0 0x%llx: SSE state %s, AVX state %s, AVX-512 state %s\n",
		       (unsigned long long)(((uint64_t)hi << 32) | lo), lo & 2 ? "enabled" : "disabled",
		       lo & 4 ? "enabled" : "disabled", (lo & 0xe0) == 0xe0 ? "enabled" : "disabled");
	}
	printf("CPUID against the system page flags:\n");
	compare("SSE2", (r1[3] >> 26) & 1, X86_64_CPU_SSE2, "X86_64_CPU_SSE2");
	compare("AVX", (r1[2] >> 28) & 1, X86_64_CPU_AVX, "X86_64_CPU_AVX");
	compare("XSAVE", (r1[2] >> 26) & 1, X86_64_CPU_XSAVE, "X86_64_CPU_XSAVE");
	compare("RDRAND", (r1[2] >> 30) & 1, X86_64_CPU_RDRAND, "X86_64_CPU_RDRAND");
	compare("RDSEED", (r7[1] >> 18) & 1, X86_64_CPU_RDSEED, "X86_64_CPU_RDSEED");
}
#endif

int main(int argc, char **argv, char **envp) {
	(void)argc;
	(void)argv;
	auxv(envp);
	syspage();
#if defined(__aarch64__)
	idregs();
#elif defined(__x86_64__)
	x86();
#endif
	return 0;
}
