/* Facts about which operation gives committed anonymous memory back to
 * QNX 8.0, and whether giving it back and taking it again has a failure
 * path. QNX does not overcommit. A private writable anonymous mapping is
 * charged when it is mapped (see fork.c). The Go runtime returns idle
 * heap memory to the system and later reuses it, in sysUnused and
 * sysUsed, and in sysFault and sysMap. So the port has to know:
 *   - which call releases the charge
 *   - whether the contents survive
 *   - whether releasing and reusing the memory many times fails
 *   - how a failed recommit shows up
 *
 * Free memory is read with stat("/proc"). Its st_size is the free system
 * memory in bytes, the number that "pidin info" prints as FreeMem. It is
 * cross-checked against posix_typed_mem_get_info() on the typed memory
 * object "/sysram" opened with POSIX_TYPED_MEM_ALLOCATE. That call gives
 * the largest amount that can be allocated. The system page only
 * describes the RAM that exists, not what is free.
 *
 * The commit-until-failure probe never touches the page contents of the
 * failed range. It reads the state of that range with DCMD_PROC_MAPINFO
 * on /proc/self/as, an mmap hint without MAP_FIXED, msync and mprotect.
 * The probe is repeated (12b) while the program holds a touched region
 * given up with POSIX_MADV_DISCARD_NP. This shows whether the system
 * takes those pages back when memory runs out. Step 13 releases a touched
 * range ITERS times in each way and writes every page again each time.
 * It counts the calls that fail. Output lines start with the number of
 * the step. */
#include <devctl.h>
#include <errno.h>
#include <fcntl.h>
#include <setjmp.h>
#include <signal.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/neutrino.h>
#include <sys/procfs.h>
#include <sys/stat.h>
#include <unistd.h>

#define REGION_MB	256	/* region for steps 2 to 11 */
#define SAMPLES		64	/* pages sampled for their contents */
#define SUB_OFF_MB	64	/* sub-range for step 10 */
#define SUB_MB		16
#define RESERVE_MB	(8L << 10)	/* PROT_NONE reservation for step 12 */
#define COMMIT_MB	64	/* commit step for step 12 */
#define ITERS		2000	/* releases of each kind in step 13 */
#define MAXMAPS		1024

#define MB(x)	((size_t)(x) << 20)
#define RW	(PROT_READ | PROT_WRITE)
#define ANON	(MAP_ANON | MAP_PRIVATE)

static size_t pg;
static long long prev;
static int asfd;
static procfs_mapinfo maps[MAXMAPS];

static long long freemem(void) {
	struct stat st;
	if (stat("/proc", &st) != 0)
		return -1;
	return st.st_size;
}

static long long tmfree(void) {
	struct posix_typed_mem_info info;
	int fd = posix_typed_mem_open("/sysram", O_RDONLY, POSIX_TYPED_MEM_ALLOCATE);
	if (fd < 0)
		return -1;
	memset(&info, 0, sizeof info);
	int r = posix_typed_mem_get_info(fd, &info);
	close(fd);
	return r == 0 ? (long long)info.posix_tmi_length : -1;
}

/* Bytes to MB, rounded to the nearest MB. */
static long long rmb(long long b) {
	return b >= 0 ? (b + (1 << 19)) >> 20 : -((-b + (1 << 19)) >> 20);
}

static const char *errname(int e) {
	switch (e) {
	case 0: return "no error";
	case EINVAL: return "EINVAL";
	case ENOMEM: return "ENOMEM";
	case EAGAIN: return "EAGAIN";
	case ENOSYS: return "ENOSYS";
	case EINTR: return "EINTR";
	case EACCES: return "EACCES";
	case EPERM: return "EPERM";
	case EFAULT: return "EFAULT";
	case ENXIO: return "ENXIO";
	case EBADF: return "EBADF";
	case ENOTSUP: return "ENOTSUP";
	case EOVERFLOW: return "EOVERFLOW";
	case EBUSY: return "EBUSY";
	default: return "other";
	}
}

static const char *errdesc(int e) {
	static char buf[128];
	if (e == 0)
		return "0 (no error)";
	snprintf(buf, sizeof buf, "%d (%s: %s)", e, errname(e), strerror(e));
	return buf;
}

/* Print free memory and the change since the previous call. */
static void freeline(const char *step, const char *what) {
	long long f = freemem();
	printf("%s %s: free %lld MB, change %+lld MB\n", step, what, rmb(f), rmb(f - prev));
	prev = f;
}

static sigjmp_buf jb;
static volatile sig_atomic_t armed;

static void onfault(int s) {
	if (armed)
		siglongjmp(jb, s);
	signal(s, SIG_DFL);
	raise(s);
}

/* Write v to the first byte of every page. Return how many writes
 * faulted. */
static long fill(char *p, size_t len, int v) {
	volatile long faults = 0;
	volatile size_t off = 0;
	armed = 1;
	if (sigsetjmp(jb, 1) != 0) {
		faults++;
		off += pg;
	}
	for (; off < len; off += pg)
		p[off] = v;
	armed = 0;
	return faults;
}

/* Count, among SAMPLES evenly spaced pages, first bytes that are 0, that
 * are v, and that are something else. */
static void sample(const char *step, const char *what, const char *p, size_t len, int v) {
	int zero = 0, same = 0, other = 0;
	size_t stride = len / SAMPLES / pg * pg;
	for (int i = 0; i < SAMPLES; i++) {
		char c = p[i * stride];
		if (c == 0)
			zero++;
		else if (c == (char)v)
			same++;
		else
			other++;
	}
	printf("%s after %s, first byte of %d sampled pages: %d read 0, %d still hold the written value, %d other\n",
		step, what, SAMPLES, zero, same, other);
}

/* Count pages in [p, p+len) whose first byte is not v. */
static long mismatches(const char *p, size_t len, int v) {
	long n = 0;
	for (size_t off = 0; off < len; off += pg)
		if (p[off] != (char)v)
			n++;
	return n;
}

/* Describe how [a, a+len) is mapped, from the n entries a DCMD_PROC_MAPINFO
 * call left in maps. r is the result of that call. */
static void mapstate(const char *step, const char *what, const void *a, size_t len, int r, int n) {
	if (r != EOK) {
		printf("%s %s: DCMD_PROC_MAPINFO failed: %s\n", step, what, errdesc(r));
		return;
	}
	if (n > MAXMAPS)
		n = MAXMAPS;
	uint64_t lo = (uintptr_t)a, hi = lo + len, covered = 0;
	unsigned prots = 0;
	for (int i = 0; i < n; i++) {
		uint64_t s = maps[i].vaddr, e = s + maps[i].size;
		if (e <= lo || s >= hi)
			continue;
		covered += (e < hi ? e : hi) - (s > lo ? s : lo);
		prots |= 1u << ((maps[i].flags & PROT_MASK) >> 8);
	}
	if (covered == 0) {
		printf("%s %s: not mapped\n", step, what);
		return;
	}
	char pb[64] = "";
	for (unsigned k = 0; k < 8; k++) {
		if (!(prots & (1u << k)))
			continue;
		unsigned pr = k << 8;
		if (pb[0])
			strcat(pb, " and ");
		strcat(pb, pr == PROT_NONE ? "PROT_NONE" : pr == RW ? "PROT_READ|PROT_WRITE" : pr == PROT_READ ? "PROT_READ" : "other");
	}
	printf("%s %s: %s mapped (%llu of %llu MB), %s\n", step, what, covered == len ? "fully" : "partly",
		(unsigned long long)rmb(covered), (unsigned long long)rmb(len), pb);
}

static void touch(char *p, size_t len) {
	for (size_t off = 0; off < len; off += pg)
		p[off] = 1;
}

/* repeat releases a touched range of len bytes ITERS times and writes
 * every page of it again after each release. how selects the release:
 *   0  POSIX_MADV_DISCARD_NP
 *   1  remap PROT_NONE, then remap RW, both with MAP_FIXED
 * It prints how many releases failed. */
static void repeat(char *p, size_t len, int how) {
	long fails = 0;
	int lasterr = 0;
	touch(p, len);
	for (int i = 0; i < ITERS; i++) {
		if (how == 0) {
			int r = posix_madvise(p, len, POSIX_MADV_DISCARD_NP);
			if (r != 0)
				fails++, lasterr = r;
		} else {
			if (mmap(p, len, PROT_NONE, ANON | MAP_FIXED, -1, 0) != p)
				fails++, lasterr = errno;
			if (mmap(p, len, RW, ANON | MAP_FIXED, -1, 0) != p) {
				fails++, lasterr = errno;
				break;
			}
		}
		touch(p, len);
	}
	char sz[32];
	if (len >= MB(1))
		snprintf(sz, sizeof sz, "%zu MB", len >> 20);
	else
		snprintf(sz, sizeof sz, "%zu KB", len >> 10);
	const char *what = how == 0 ? "posix_madvise(POSIX_MADV_DISCARD_NP)" : "decommit+recommit by MAP_FIXED remap (2 mmap calls)";
	if (fails)
		printf("13 %s on a touched %s range, every page written again after each: %ld of %d iterations failed, last error %s\n",
			what, sz, fails, ITERS, errdesc(lasterr));
	else
		printf("13 %s on a touched %s range, every page written again after each: %d iterations, none failed\n",
			what, sz, ITERS);
}

int main(void) {
	pg = sysconf(_SC_PAGESIZE);
	asfd = open("/proc/self/as", O_RDONLY);
	if (asfd < 0) {
		perror("open /proc/self/as");
		return 1;
	}
	struct sigaction sa;
	memset(&sa, 0, sizeof sa);
	sa.sa_handler = onfault;
	sigaction(SIGSEGV, &sa, NULL);
	sigaction(SIGBUS, &sa, NULL);

	size_t n = MB(REGION_MB);
	long pages = n / pg;
	printf("page size %zu bytes, region %d MB (%ld pages)\n", pg, REGION_MB, pages);

	/* Step 0: the two ways of reading free memory. */
	long long f0 = freemem(), t0 = tmfree();
	if (f0 < 0) {
		perror("stat /proc");
		return 1;
	}
	if (t0 < 0)
		printf("0 posix_typed_mem_get_info(\"/sysram\", POSIX_TYPED_MEM_ALLOCATE) failed: %s\n", strerror(errno));
	else
		printf("0 free memory: stat(\"/proc\") st_size %lld MB, typed memory \"/sysram\" allocatable %lld MB, difference %+lld MB\n",
			rmb(f0), rmb(t0), rmb(t0 - f0));

	prev = f0;
	freeline("1", "baseline");
	long long base = prev;

	char *p = mmap(NULL, n, RW, ANON, -1, 0);
	if (p == MAP_FAILED) {
		perror("mmap region");
		return 1;
	}
	freeline("2", "mmap RW anonymous, untouched");
	long long tm = tmfree();
	printf("2 cross-check after mmap: typed memory \"/sysram\" allocatable %lld MB, stat(\"/proc\") %lld MB\n",
		rmb(tm), rmb(prev));

	long fl = fill(p, n, 0x5a);
	freeline("3", "wrote one byte to every page");
	printf("3 page writes that faulted: %ld of %ld\n", fl, pages);

	int r = posix_madvise(p, n, POSIX_MADV_DISCARD_NP);
	printf("4 posix_madvise(POSIX_MADV_DISCARD_NP) on the whole region returned %s\n", errdesc(r));
	freeline("4", "after POSIX_MADV_DISCARD_NP");
	sample("4", "POSIX_MADV_DISCARD_NP", p, n, 0x5a);

	fl = fill(p, n, 0x5b);
	freeline("5", "wrote every page again");
	printf("5 page writes that faulted: %ld of %ld\n", fl, pages);

	r = posix_madvise(p, n, POSIX_MADV_DONTNEED);
	printf("6 posix_madvise(POSIX_MADV_DONTNEED) on the whole region returned %s\n", errdesc(r));
	freeline("6", "after POSIX_MADV_DONTNEED");
	sample("6", "POSIX_MADV_DONTNEED", p, n, 0x5b);

	fl = fill(p, n, 0x5c);
	freeline("7", "wrote every page with a new marker before mprotect");
	if (fl)
		printf("7 page writes that faulted: %ld of %ld\n", fl, pages);
	r = mprotect(p, n, PROT_NONE) == 0 ? 0 : errno;
	printf("7 mprotect(PROT_NONE) returned %s\n", errdesc(r));
	freeline("7", "after mprotect(PROT_NONE)");
	r = mprotect(p, n, RW) == 0 ? 0 : errno;
	printf("7 mprotect(PROT_READ|PROT_WRITE) returned %s\n", errdesc(r));
	freeline("7", "after mprotect back to PROT_READ|PROT_WRITE");
	printf("7 pages whose marker did not survive the mprotect round trip: %ld of %ld\n",
		mismatches(p, n, 0x5c), pages);

	void *q = mmap(p, n, PROT_NONE, ANON | MAP_FIXED, -1, 0);
	printf("8 mmap(PROT_NONE, MAP_FIXED) over the region returned %s\n",
		q == p ? "the same address" : q == MAP_FAILED ? errdesc(errno) : "a different address");
	freeline("8", "after decommit by remapping PROT_NONE");
	q = mmap(p, n, RW, ANON | MAP_FIXED, -1, 0);
	printf("9 mmap(PROT_READ|PROT_WRITE, MAP_FIXED) over the region returned %s\n",
		q == p ? "the same address" : q == MAP_FAILED ? errdesc(errno) : "a different address");
	freeline("9", "after recommit by remapping RW");
	if (q == p)
		printf("9 pages whose first byte is not 0 after the recommit: %ld of %ld\n", mismatches(p, n, 0), pages);

	/* Step 10: the same on a sub-range. Every page holds its index. */
	if (q == p) {
		for (long i = 0; i < pages; i++)
			*(uint32_t *)(p + i * pg) = i + 1;
		freeline("10", "wrote a distinct marker to every page");
		char *s = p + MB(SUB_OFF_MB);
		size_t sn = MB(SUB_MB);
		q = mmap(s, sn, PROT_NONE, ANON | MAP_FIXED, -1, 0);
		printf("10 mmap(PROT_NONE, MAP_FIXED) over %d MB at offset %d MB returned %s\n", SUB_MB, SUB_OFF_MB,
			q == s ? "the same address" : q == MAP_FAILED ? errdesc(errno) : "a different address");
		freeline("10", "after decommitting the sub-range");
		q = mmap(s, sn, RW, ANON | MAP_FIXED, -1, 0);
		printf("10 mmap(PROT_READ|PROT_WRITE, MAP_FIXED) over the sub-range returned %s\n",
			q == s ? "the same address" : q == MAP_FAILED ? errdesc(errno) : "a different address");
		freeline("10", "after recommitting the sub-range");
		if (q == s) {
			long lo = MB(SUB_OFF_MB) / pg, hi = lo + sn / pg, inz = 0, outbad = 0;
			for (long i = 0; i < pages; i++) {
				uint32_t v = *(uint32_t *)(p + i * pg);
				if (i >= lo && i < hi)
					inz += v != 0;
				else
					outbad += v != (uint32_t)(i + 1);
			}
			printf("10 sub-range pages not zero after the recommit: %ld of %ld\n", inz, hi - lo);
			printf("10 pages outside the sub-range whose marker changed: %ld of %ld\n", outbad, pages - (hi - lo));
		}
	}

	r = munmap(p, n) == 0 ? 0 : errno;
	printf("11 munmap returned %s\n", errdesc(r));
	freeline("11", "after munmap");
	printf("11 free memory compared with the baseline: %+lld MB\n", rmb(prev - base));

	/* Step 12: commit a large PROT_NONE reservation until the first failure. */
	size_t rn = MB(RESERVE_MB), cs = MB(COMMIT_MB), first = 0;
	char *res = mmap(NULL, rn, PROT_NONE, ANON, -1, 0);
	if (res == MAP_FAILED) {
		printf("12 mmap(PROT_NONE) reservation of %ld MB failed: %s\n", RESERVE_MB, errdesc(errno));
	} else {
		char what[64];
		snprintf(what, sizeof what, "after reserving %ld MB PROT_NONE", RESERVE_MB);
		freeline("12", what);
		long long before = prev;
		size_t done = 0;
		int err = 0;
		void *ret = NULL;
		for (; done < rn; done += cs) {
			ret = mmap(res + done, cs, RW, ANON | MAP_FIXED, -1, 0);
			if (ret == MAP_FAILED) {
				err = errno;
				break;
			}
		}
		long long atfail = freemem();
		char *fr = res + done;
		/* Probe the failed range while everything is still held, without
		 * touching its pages. The probe reads the mapping list first,
		 * then calls msync and mprotect. Last comes an mmap hint, which
		 * may map a page there. */
		int nm = 0;
		int mr = devctl(asfd, DCMD_PROC_MAPINFO, maps, sizeof maps, &nm);
		int ms = done < rn ? (msync(fr, pg, MS_ASYNC) == 0 ? 0 : errno) : 0;
		int mp = done < rn ? (mprotect(fr, pg, PROT_NONE) == 0 ? 0 : errno) : 0;
		void *hint = done < rn ? mmap(fr, pg, PROT_NONE, ANON, -1, 0) : MAP_FAILED;
		int herr = errno;
		if (hint != MAP_FAILED)
			munmap(hint, pg);
		if (done == rn) {
			printf("12 committed the whole %ld MB reservation without a failure\n", RESERVE_MB);
		} else {
			printf("12 MAP_FIXED RW commits of %d MB succeeded for %zu MB, then failed: %s\n",
				COMMIT_MB, done >> 20, errdesc(err));
			printf("12 process still running after the failed commit: yes\n");
			printf("12 free memory at the failure, compared with before the commits: %+lld MB\n",
				rmb(atfail - before));
			mapstate("12", "failed range per DCMD_PROC_MAPINFO", fr, cs, mr, nm);
			mapstate("12", "committed part per DCMD_PROC_MAPINFO", res, done, mr, nm);
			mapstate("12", "rest of the reservation per DCMD_PROC_MAPINFO", fr + cs, rn - done - cs, mr, nm);
			printf("12 mmap(PROT_NONE) of one page hinted at the failed range, without MAP_FIXED: %s\n",
				hint == MAP_FAILED ? errdesc(herr) :
				hint == (void *)fr ? "placed at the hint, so the address was free" :
				"placed elsewhere, so the address was in use");
			printf("12 msync(MS_ASYNC) on the first page of the failed range returned %s\n", errdesc(ms));
			printf("12 mprotect(PROT_NONE) on the first page of the failed range returned %s\n", errdesc(mp));
		}
		r = munmap(res, rn) == 0 ? 0 : errno;
		printf("12 munmap of the whole reservation returned %s\n", errdesc(r));
		freeline("12", "after releasing everything");
		long long d = rmb(prev - base);
		printf("12 free memory compared with the baseline: %+lld MB (%s)\n", d,
			d >= -4 && d <= 4 ? "within 4 MB" : "NOT within 4 MB");
		if (done < rn)
			first = done;
	}

	/* Step 12b: whether pages given up with POSIX_MADV_DISCARD_NP are
	 * reclaimed when memory runs out. The step repeats the probe while
	 * it holds a touched and discarded region of REGION_MB. */
	if (first > 0) {
		/* Reserve at the addresses step 12 used, so that the memory the
		 * process keeps for that address range is not needed twice. */
		char *hint = res;
		res = mmap(hint, rn, PROT_NONE, ANON, -1, 0);
		if (res != MAP_FAILED && res != hint)
			printf("12b the reservation was placed at a different address than in step 12\n");
		p = mmap(NULL, n, RW, ANON, -1, 0);
		if (p == MAP_FAILED) {
			perror("mmap region");
			return 1;
		}
		fill(p, n, 0x5d);
		r = posix_madvise(p, n, POSIX_MADV_DISCARD_NP);
		printf("12b mapped and wrote %d MB again, posix_madvise(POSIX_MADV_DISCARD_NP) returned %s\n",
			REGION_MB, errdesc(r));
		freeline("12b", "holding the discarded region and a new PROT_NONE reservation");
		if (res == MAP_FAILED) {
			printf("12b mmap(PROT_NONE) reservation of %ld MB failed: %s\n", RESERVE_MB, errdesc(errno));
		} else {
			size_t done = 0;
			int err = 0;
			for (; done < rn; done += cs)
				if (mmap(res + done, cs, RW, ANON | MAP_FIXED, -1, 0) == MAP_FAILED) {
					err = errno;
					break;
				}
			munmap(res, rn);
			printf("12b with the discarded region held, MAP_FIXED RW commits of %d MB succeeded for %zu MB, then failed: %s\n",
				COMMIT_MB, done >> 20, done < rn ? errdesc(err) : "did not fail");
			printf("12b committable memory compared with step 12: %+lld MB (the discarded region is %d MB)\n",
				rmb((long long)done - (long long)first), REGION_MB);
			sample("12b", "the second probe", p, n, 0x5d);
		}
		munmap(p, n);
		freeline("12b", "after releasing everything");
		long long d = rmb(prev - base);
		printf("12b free memory compared with the baseline: %+lld MB (%s)\n", d,
			d >= -4 && d <= 4 ? "within 4 MB" : "NOT within 4 MB");
	}

	/* Step 13: the releases repeated. */
	size_t big = MB(4);
	char *c = mmap(NULL, big, RW, ANON, -1, 0);
	if (c == MAP_FAILED) {
		perror("mmap region for step 13");
		return 1;
	}
	repeat(c, 64 << 10, 0);
	repeat(c, 64 << 10, 1);
	repeat(c, big, 0);
	repeat(c, big, 1);
	munmap(c, big);
	freeline("13", "after the repeated releases");
	printf("13 free memory compared with the baseline: %+lld MB\n", rmb(prev - base));
	return 0;
}
