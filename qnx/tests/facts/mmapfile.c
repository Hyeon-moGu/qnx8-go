/* Facts about what a MAP_SHARED mapping of a regular file shows after the
 * file is changed with pwrite, and what reaches the file from stores
 * through a writable mapping. Databases such as bbolt, and etcd on top of
 * it, read pages through a read-only MAP_SHARED mapping and write them
 * with pwrite. Others store through a writable mapping and msync.
 *
 * On the qnx6 file system, a MAP_SHARED mapping of a file is a copy of the
 * file in memory. One copy is shared by every mapping of the file in every
 * process. A pwrite changes the file but not the copy. The copy is read
 * from the file again when the file is mapped anew, or for a range given
 * to msync(MS_INVALIDATE). msync(MS_SYNC) writes the copy of the whole
 * range back. So msync(MS_SYNC) of the mapping overwrites a pwrite made
 * after the mapping. In /dev/shmem, mappings and pwrite share the same
 * memory. On both, a mapping that reaches past the end of the file fails
 * with ENXIO.
 *
 * The steps run once on a file in the current directory and once on a
 * file in /dev/shmem. The current directory is qnx6 under /data on the
 * test target. Step 0 names the file system of each. A file has 4 pages,
 * and 8 from step 3 on. "The new bytes" are the bytes that the pwrite or
 * the stores put into a page, recognised page by page.
 *  1. write the file with write(), then mmap(PROT_READ, MAP_SHARED). The
 *     mapping equals the file.
 *  2. with that mapping in place, pwrite of page 1 through a second
 *     descriptor:
 *       - 2a: The mapping does not show the new bytes, neither immediately
 *         nor after fsync, fdatasync or 1 s.
 *       - 2b: pread through either descriptor and read through a new one
 *         show them. A mapping made before the pwrite and first touched
 *         after it does not.
 *       - 2c: A new mmap of the file shows them. From then on, so do the
 *         first mapping and the untouched one.
 *       - 2d: A pwrite of page 2 through the descriptor of the mapping
 *         behaves the same until the next mmap. This also holds for the
 *         mapping made in 2c.
 *  3. the file is extended with ftruncate and pwrite beyond the old end,
 *     and mapped again at 8 pages while the first mapping exists:
 *       - 3a: The new mapping equals the file, and the first one now does
 *         too.
 *       - 3b: Every mapping is removed, and page 3 is changed with pwrite
 *         while nothing is mapped. A new mmap equals the file. This is the
 *         way bbolt remaps a growing file.
 *       - 3c: read() of the file then equals what was written.
 *  4. a writable MAP_SHARED mapping:
 *       - 4a: pread sees stores through it only after msync(MS_SYNC) or
 *         munmap. A read-only mapping made before the stores sees them
 *         immediately.
 *       - 4b: A pwrite of page 2 while a writable mapping exists is not
 *         seen by that mapping. msync(MS_SYNC) of the whole mapping after
 *         stores to page 0 replaces the bytes of the pwrite in page 2 with
 *         the old copy of the mapping.
 *       - 4c: The same happens within a page when the pwrite and the
 *         stores share it.
 *       - 4d: A new mmap made while stores are not yet synced keeps the
 *         stores.
 *  5. step 2 across processes, with helpers made with fork:
 *       - 5a: Another process with a separate open and mapping does not
 *         see a pwrite of this process, neither immediately nor after
 *         fsync or 1 s. Its pread sees it. Its first mapping sees it once
 *         that process has mapped the file again.
 *       - 5b: The same holds when the other process makes the pwrite and
 *         exits.
 *       - 5c: When the other process maps the file anew after its pwrite,
 *         the mapping of this process shows the new bytes too.
 *  6. mmap(PROT_READ, MAP_PRIVATE), then pwrite. The mapping never shows
 *     the pwrite, in /dev/shmem too.
 *  7. msync(MS_INVALIDATE) of a read-only mapping, of one page or of the
 *     whole mapping, makes it show a pwrite made after the mapping.
 *  8. a file of 4 pages mapped with 4 pages works. A mapping 100 bytes
 *     longer, one page longer, of 8 pages or of 1 MB fails with ENXIO. This
 *     holds for MAP_SHARED and MAP_PRIVATE, in /dev/shmem too. bbolt maps
 *     more than the file holds, so
 *     patches/showcase/bbolt/0002 grows the file to the size of the
 *     mapping first. A mapping may still end in the page that holds the
 *     last byte of a file whose size is not a multiple of the page size
 *     (filelock.c, step 5).
 * In /dev/shmem, every check of steps 1 to 5 and 7 answers yes. fsync and
 * fdatasync fail there with EINVAL. Each line starts with the number of
 * the step and the directory. The program also builds on Linux. It exits
 * non-zero only if it cannot run its steps. */
#include <errno.h>
#include <fcntl.h>
#include <limits.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/stat.h>
#ifdef __QNX__
#include <sys/statvfs.h>
#define SHMDIR "/dev/shmem"
#else
#include <sys/vfs.h>
#define SHMDIR "/dev/shm"
#endif
#include <sys/wait.h>
#include <unistd.h>

#define NP	4	/* pages in a file, before step 3 extends it */
#define NSALT	10	/* page contents that can be told apart */

static long pg;

static void die(const char *what) {
	printf("cannot run: %s: %s\n", what, strerror(errno));
	exit(1);
}

#define E(x) {x, #x}
static const struct {
	int e;
	const char *name;
} errs[] = {E(EAGAIN), E(EACCES), E(EINTR), E(EBADF), E(EINVAL), E(ENOSYS), E(ENOTSUP),
	    E(EOPNOTSUPP), E(EPERM), E(ENOMEM), E(ENODEV), E(ENXIO), E(EFBIG), E(ENOSPC), E(EROFS)};

/* "ENAME" for error number e. */
static const char *errname(int e) {
	static char buf[8][24];
	static int k;
	for (size_t i = 0; i < sizeof errs / sizeof errs[0]; i++)
		if (errs[i].e == e)
			return errs[i].name;
	k = (k + 1) % 8;
	snprintf(buf[k], sizeof buf[k], "errno %d", e);
	return buf[k];
}

/* "" for success (e == 0), otherwise " (failed, ENAME)". */
static const char *fails(int e) {
	static char buf[8][48];
	static int k;
	if (e == 0)
		return "";
	k = (k + 1) % 8;
	snprintf(buf[k], sizeof buf[k], " (failed, %s)", errname(e));
	return buf[k];
}

static int rc(int r) { return r < 0 ? errno : 0; }

/* Contents number s of the byte at file offset off. */
static unsigned char pat(long off, int s) { return (unsigned char)(off * 7 + 3 + s * 61); }

/* Which contents page `page` holds in p, or -1 if none. p is at file
 * offset 0. */
static int which(const unsigned char *p, long page) {
	for (int s = 0; s < NSALT; s++) {
		long i;
		for (i = 0; i < pg; i++)
			if (p[page * pg + i] != pat(page * pg + i, s))
				break;
		if (i == pg)
			return s;
	}
	return -1;
}

/* "yes" if the page shows contents nw, "no" if it still shows old. */
static const char *verdict(int s, int nw, int old) {
	static char buf[8][48];
	static int k;
	if (s == nw)
		return "yes";
	if (s == old)
		return "no";
	k = (k + 1) % 8;
	if (s == -2)
		return "pread failed";
	if (s < 0)
		snprintf(buf[k], sizeof buf[k], "neither (unrecognised bytes)");
	else
		snprintf(buf[k], sizeof buf[k], "neither (contents %d)", s);
	return buf[k];
}

static const char *shows(const unsigned char *p, long page, int nw, int old) {
	return verdict(which(p, page), nw, old);
}

static void fill(unsigned char *b, long page, int s) {
	for (long i = 0; i < pg; i++)
		b[i] = pat(page * pg + i, s);
}

/* pwrite contents s into page `page`. */
static void pwpage(int fd, long page, int s) {
	unsigned char *b = malloc(pg);
	fill(b, page, s);
	ssize_t r;
	while ((r = pwrite(fd, b, pg, page * pg)) < 0 && errno == EINTR)
		;
	if (r != pg)
		die("pwrite");
	free(b);
}

/* Which contents pread through fd finds in the page, or -2 if pread
 * fails. */
static int preadwhich(int fd, long page) {
	static unsigned char *b;
	if (!b)
		b = malloc(32 * pg);
	ssize_t r;
	while ((r = pread(fd, b + page * pg, pg, page * pg)) < 0 && errno == EINTR)
		;
	if (r != pg)
		return -2;
	return which(b, page);
}

/* The same through a new descriptor, with read() after lseek. */
static int newreadwhich(const char *f, long page) {
	static unsigned char *b;
	if (!b)
		b = malloc(32 * pg);
	int fd = open(f, O_RDONLY);
	if (fd < 0)
		return -2;
	ssize_t r = -1;
	if (lseek(fd, page * pg, SEEK_SET) == page * pg)
		while ((r = read(fd, b + page * pg, pg)) < 0 && errno == EINTR)
			;
	close(fd);
	if (r != pg)
		return -2;
	return which(b, page);
}

static unsigned char *mapit(int fd, long npages, int prot, int flags) {
	unsigned char *p = mmap(NULL, npages * pg, prot, flags, fd, 0);
	if (p == MAP_FAILED)
		die("mmap");
	return p;
}

static volatile unsigned sink;
static void touch(const unsigned char *p, long npages) {
	for (long i = 0; i < npages * pg; i += pg)
		sink += p[i];
}

/* A new file of NP pages with contents 0, written with write(). */
static int fresh(const char *f) {
	unlink(f);
	int fd = open(f, O_RDWR | O_CREAT | O_TRUNC, 0644);
	if (fd < 0)
		die(f);
	unsigned char *b = malloc(pg);
	for (long page = 0; page < NP; page++) {
		fill(b, page, 0);
		for (long done = 0; done < pg;) {
			ssize_t r = write(fd, b + done, pg - done);
			if (r < 0 && errno == EINTR)
				continue;
			if (r <= 0)
				die("write");
			done += r;
		}
	}
	free(b);
	return fd;
}

/* "yes" if pages [from, to) of p hold want[page], else the first that
 * does not. */
static const char *eqfile(const unsigned char *p, long from, long to, const int *want) {
	static char buf[4][96];
	static int k;
	for (long page = from; page < to; page++) {
		int s = which(p, page);
		if (s != want[page]) {
			k = (k + 1) % 4;
			if (s < 0)
				snprintf(buf[k], sizeof buf[k], "no, page %ld unrecognised (file: contents %d)", page, want[page]);
			else
				snprintf(buf[k], sizeof buf[k], "no, page %ld shows contents %d (file: %d)", page, s, want[page]);
			return buf[k];
		}
	}
	return "yes";
}

static void reap(pid_t pid) {
	while (waitpid(pid, NULL, 0) < 0 && errno == EINTR)
		;
}

static void xread(int fd, void *p, size_t n) {
	for (size_t got = 0; got < n;) {
		ssize_t r = read(fd, (char *)p + got, n - got);
		if (r < 0 && errno == EINTR)
			continue;
		if (r <= 0)
			die("read from a helper process");
		got += r;
	}
}

/* The helper of step 5a maps f read-only and answers questions about
 * page 1. 'c' asks about its mapping, 'n' about a new mapping and 'p'
 * about pread. 'q' ends it. */
static void helper5a(const char *f, int in, int out) {
	int fd = open(f, O_RDONLY);
	if (fd < 0)
		_exit(2);
	unsigned char *m = mapit(fd, NP, PROT_READ, MAP_SHARED);
	touch(m, NP);
	signed char c = 'r';
	write(out, &c, 1);
	for (;;) {
		xread(in, &c, 1);
		if (c == 'q')
			_exit(0);
		if (c == 'c')
			c = (signed char)which(m, 1);
		else if (c == 'n') {
			unsigned char *m2 = mapit(fd, NP, PROT_READ, MAP_SHARED);
			c = (signed char)which(m2, 1);
			munmap(m2, NP * pg);
		} else
			c = (signed char)preadwhich(fd, 1);
		write(out, &c, 1);
	}
}

static int ask(int to, int from, char q) {
	signed char c = q;
	write(to, &c, 1);
	xread(from, &c, 1);
	return c;
}

static void run(const char *d, const char *dir) {
	char f[PATH_MAX], fs[64] = "unknown";
	snprintf(f, sizeof f, "%s/mmapfile.%d", dir, (int)getpid());
#ifdef __QNX__
	struct statvfs v;
	if (statvfs(dir, &v) == 0)
		snprintf(fs, sizeof fs, "\"%s\" (statvfs f_basetype)", v.f_basetype);
#else
	struct statfs v;
	if (statfs(dir, &v) == 0)
		snprintf(fs, sizeof fs, "%#lx (statfs f_type)", (unsigned long)v.f_type);
#endif
	printf("0. [%s] file %s, file system %s, page size %ld\n", d, f, fs, pg);

	/* 1 */
	int fd1 = fresh(f);
	unsigned char *m1 = mapit(fd1, NP, PROT_READ, MAP_SHARED);
	unsigned char *mu = mapit(fd1, NP, PROT_READ, MAP_SHARED); /* not touched before 2b */
	int want[NP * 5] = {0};
	printf("1. [%s] %d pages written with write(), then mmap(PROT_READ, MAP_SHARED): the mapping equals the file: %s\n", d, NP,
	       eqfile(m1, 0, NP, want));

	/* 2 */
	int fd2 = open(f, O_RDWR);
	if (fd2 < 0)
		die(f);
	pwpage(fd2, 1, 1);
	want[1] = 1;
	const char *now = shows(m1, 1, 1, 0);
	int efs = rc(fsync(fd2));
	const char *afs = shows(m1, 1, 1, 0);
	int efd = rc(fdatasync(fd2));
	const char *afd = shows(m1, 1, 1, 0);
	sleep(1);
	printf("2a. [%s] pwrite of page 1 through a second descriptor while mapped: the mapping shows the new bytes at once: %s; after fsync%s: %s; after fdatasync%s: %s; after 1 s: %s\n",
	       d, now, fails(efs), afs, fails(efd), afd, shows(m1, 1, 1, 0));
	const char *p1 = verdict(preadwhich(fd1, 1), 1, 0), *p2 = verdict(preadwhich(fd2, 1), 1, 0);
	const char *rn = verdict(newreadwhich(f, 1), 1, 0);
	const char *um = shows(mu, 1, 1, 0);
	printf("2b. [%s] after that pwrite, in this order: pread through the mapping's descriptor: %s; through the second descriptor: %s; read through a new descriptor: %s; a mapping made before the pwrite and first touched now: %s; the first mapping after these reads: %s\n",
	       d, p1, p2, rn, um, shows(m1, 1, 1, 0));
	unsigned char *m2 = mapit(fd1, NP, PROT_READ, MAP_SHARED);
	const char *nm = shows(m2, 1, 1, 0);
	printf("2c. [%s] then a new mmap(PROT_READ, MAP_SHARED) of the file: the new mapping shows the new bytes: %s; the first mapping, once the new one exists: %s; the untouched one of 2b: %s\n",
	       d, nm, shows(m1, 1, 1, 0), shows(mu, 1, 1, 0));
	pwpage(fd1, 2, 2);
	want[2] = 2;
	now = shows(m1, 2, 2, 0);
	efs = rc(fsync(fd1));
	afs = shows(m1, 2, 2, 0);
	sleep(1);
	const char *a1s = shows(m1, 2, 2, 0);
	p2 = verdict(preadwhich(fd2, 2), 2, 0);
	const char *o2 = shows(m2, 2, 2, 0);
	unsigned char *m3 = mapit(fd1, NP, PROT_READ, MAP_SHARED);
	nm = shows(m3, 2, 2, 0);
	printf("2d. [%s] pwrite of page 2 through the mapping's own descriptor: the first mapping shows the new bytes at once: %s; after fsync%s: %s; after 1 s: %s; pread through the other descriptor: %s; the mapping made in 2c: %s; then a new mapping: %s; the first mapping after that: %s\n",
	       d, now, fails(efs), afs, a1s, p2, o2, nm, shows(m1, 2, 2, 0));

	/* 3 */
	int e1 = rc(ftruncate(fd1, 2 * NP * pg));
	for (long page = NP; page < 2 * NP; page++) {
		pwpage(fd1, page, 4);
		want[page] = 4;
	}
	unsigned char *m4 = mapit(fd1, 2 * NP, PROT_READ, MAP_SHARED);
	printf("3a. [%s] ftruncate to %d pages%s and pwrite of pages %d-%d beyond the old end, then mmap of %d pages with the first mapping still in place: the new mapping equals the file in pages 0-%d: %s, in pages %d-%d: %s; the first mapping equals the file in pages 0-%d: %s\n",
	       d, 2 * NP, fails(e1), NP, 2 * NP - 1, 2 * NP, NP - 1, eqfile(m4, 0, NP, want), NP, 2 * NP - 1,
	       eqfile(m4, NP, 2 * NP, want), NP - 1, eqfile(m1, 0, NP, want));
	munmap(m1, NP * pg);
	munmap(mu, NP * pg);
	munmap(m2, NP * pg);
	munmap(m3, NP * pg);
	munmap(m4, 2 * NP * pg);
	pwpage(fd2, 3, 3);
	want[3] = 3;
	unsigned char *m5 = mapit(fd1, 2 * NP, PROT_READ, MAP_SHARED);
	printf("3b. [%s] every mapping removed, pwrite of page 3 while nothing is mapped, then mmap of %d pages: the mapping equals the file: %s\n",
	       d, 2 * NP, eqfile(m5, 0, 2 * NP, want));
	munmap(m5, 2 * NP * pg);
	close(fd1);
	close(fd2);
	{
		unsigned char *b = malloc(2 * NP * pg);
		int fd = open(f, O_RDONLY);
		long got = 0;
		for (ssize_t r; fd >= 0 && got < 2 * NP * pg && (r = read(fd, b + got, 2 * NP * pg - got)) > 0;)
			got += r;
		if (fd >= 0)
			close(fd);
		printf("3c. [%s] after munmap and close, read() of the whole file: %ld bytes, equal to what was written: %s\n", d, got,
		       got == 2 * NP * pg ? eqfile(b, 0, 2 * NP, want) : "no, short");
		free(b);
	}

	/* 4 */
	int fd = fresh(f);
	int rfd = open(f, O_RDONLY);
	if (rfd < 0)
		die(f);
	unsigned char *w = mapit(fd, NP, PROT_READ | PROT_WRITE, MAP_SHARED);
	unsigned char *r = mapit(fd, NP, PROT_READ, MAP_SHARED);
	touch(r, NP);
	fill(w, 0, 6);
	const char *pr0 = verdict(preadwhich(rfd, 0), 6, 0), *rm0 = shows(r, 0, 6, 0);
	int ems = rc(msync(w, NP * pg, MS_SYNC));
	const char *pr1 = verdict(preadwhich(rfd, 0), 6, 0), *rm1 = shows(r, 0, 6, 0);
	int emu = rc(munmap(w, NP * pg));
	printf("4a. [%s] stores to page 0 through mmap(PROT_READ|PROT_WRITE, MAP_SHARED): pread through another descriptor shows them at once: %s; after msync(MS_SYNC)%s: %s; after munmap%s: %s; a read-only mapping made before the stores shows them at once: %s; after msync: %s; after munmap: %s\n",
	       d, pr0, fails(ems), pr1, fails(emu), verdict(preadwhich(rfd, 0), 6, 0), rm0, rm1, shows(r, 0, 6, 0));
	munmap(r, NP * pg);
	close(fd);
	close(rfd);

	fd = fresh(f);
	w = mapit(fd, NP, PROT_READ | PROT_WRITE, MAP_SHARED);
	touch(w, NP);
	pwpage(fd, 2, 7);
	const char *wm = shows(w, 2, 7, 0);
	fill(w, 0, 8);
	ems = rc(msync(w, NP * pg, MS_SYNC));
	const char *pg2 = verdict(preadwhich(fd, 2), 7, 0), *pg0 = verdict(preadwhich(fd, 0), 8, 0);
	munmap(w, NP * pg);
	printf("4b. [%s] writable mapping, pwrite of page 2 (the mapping shows it: %s), stores to page 0 through the mapping, msync(MS_SYNC) of the whole mapping%s: pread finds the pwrite in page 2: %s; the stores in page 0: %s; after munmap, page 2: %s\n",
	       d, wm, fails(ems), pg2, pg0, verdict(preadwhich(fd, 2), 7, 0));
	close(fd);

	fd = fresh(f);
	w = mapit(fd, NP, PROT_READ | PROT_WRITE, MAP_SHARED);
	touch(w, NP);
	{
		/* pwrite of the second half of page 1, stores to its first half */
		unsigned char *b = malloc(pg), *c = malloc(pg), *old = malloc(pg), *got = malloc(pg);
		fill(b, 1, 7);
		fill(c, 1, 8);
		fill(old, 1, 0);
		ssize_t n = pwrite(fd, b + pg / 2, pg / 2, pg + pg / 2);
		memcpy(w + pg, c, pg / 2);
		ems = rc(msync(w, NP * pg, MS_SYNC));
		ssize_t g = pread(fd, got, pg, pg);
		int first = g == pg && memcmp(got, c, pg / 2) == 0;
		int second = g == pg && memcmp(got + pg / 2, b + pg / 2, pg / 2) == 0;
		int secondold = g == pg && memcmp(got + pg / 2, old + pg / 2, pg / 2) == 0;
		printf("4c. [%s] the same within one page: pwrite of the second half of page 1 (%zd bytes), stores to its first half through the mapping, msync(MS_SYNC)%s: pread finds the stores: %s; the pwrite: %s\n",
		       d, n, fails(ems), first ? "yes" : "no", second ? "yes" : secondold ? "no" : "neither");
		free(b);
		free(c);
		free(old);
		free(got);
	}
	munmap(w, NP * pg);
	close(fd);

	fd = fresh(f);
	{
		w = mapit(fd, NP, PROT_READ | PROT_WRITE, MAP_SHARED);
		fill(w, 0, 6);
		unsigned char *n4 = mapit(fd, NP, PROT_READ, MAP_SHARED);
		const char *ns = shows(n4, 0, 6, 0), *ws = shows(w, 0, 6, 0);
		const char *ps = verdict(preadwhich(fd, 0), 6, 0);
		munmap(n4, NP * pg);
		munmap(w, NP * pg);
		printf("4d. [%s] stores to page 0 through a writable mapping, no msync, then a new mmap(PROT_READ, MAP_SHARED): the new mapping shows the stores: %s; the writable mapping still does: %s; pread: %s; after munmap of both, pread: %s\n",
		       d, ns, ws, ps, verdict(preadwhich(fd, 0), 6, 0));
	}
	close(fd);

	/* 5 */
	fd = fresh(f);
	{
		int p2c[2], c2p[2];
		if (pipe(p2c) < 0 || pipe(c2p) < 0)
			die("pipe");
		pid_t pid = fork();
		if (pid < 0)
			die("fork");
		if (pid == 0) {
			close(p2c[1]);
			close(c2p[0]);
			helper5a(f, p2c[0], c2p[1]);
		}
		close(p2c[0]);
		close(c2p[1]);
		signed char c;
		xread(c2p[0], &c, 1);
		pwpage(fd, 1, 1);
		int at = ask(p2c[1], c2p[0], 'c');
		efs = rc(fsync(fd));
		int af = ask(p2c[1], c2p[0], 'c');
		sleep(1);
		int a1 = ask(p2c[1], c2p[0], 'c');
		int ap = ask(p2c[1], c2p[0], 'p');
		int an = ask(p2c[1], c2p[0], 'n');
		int aa = ask(p2c[1], c2p[0], 'c');
		c = 'q';
		write(p2c[1], &c, 1);
		reap(pid);
		close(p2c[1]);
		close(c2p[0]);
		printf("5a. [%s] another process maps the file (its own open, mmap(PROT_READ, MAP_SHARED)), this one pwrites page 1: the other's mapping shows the new bytes at once: %s; after fsync%s: %s; after 1 s: %s; its pread: %s; then a new mapping in the other process: %s; its first mapping after that: %s\n",
		       d, verdict(at, 1, 0), fails(efs), verdict(af, 1, 0), verdict(a1, 1, 0), verdict(ap, 1, 0), verdict(an, 1, 0),
		       verdict(aa, 1, 0));
	}
	{
		unsigned char *m = mapit(fd, NP, PROT_READ, MAP_SHARED);
		touch(m, NP);
		pid_t pid = fork();
		if (pid < 0)
			die("fork");
		if (pid == 0) {
			int cfd = open(f, O_RDWR);
			if (cfd < 0)
				_exit(2);
			pwpage(cfd, 2, 2);
			_exit(0);
		}
		reap(pid);
		now = shows(m, 2, 2, 0);
		sleep(1);
		a1s = shows(m, 2, 2, 0);
		p2 = verdict(preadwhich(fd, 2), 2, 0);
		unsigned char *mn = mapit(fd, NP, PROT_READ, MAP_SHARED);
		nm = shows(mn, 2, 2, 0);
		printf("5b. [%s] this process maps the file, another one opens it, pwrites page 2 and exits: this mapping shows the new bytes then: %s; after 1 s: %s; pread: %s; then a new mapping: %s; the first mapping after that: %s\n",
		       d, now, a1s, p2, nm, shows(m, 2, 2, 0));
		munmap(mn, NP * pg);
		/* The other process pwrites page 3 and maps the file anew. */
		pid = fork();
		if (pid < 0)
			die("fork");
		if (pid == 0) {
			int cfd = open(f, O_RDWR);
			if (cfd < 0)
				_exit(2);
			pwpage(cfd, 3, 3);
			unsigned char *cm = mapit(cfd, NP, PROT_READ, MAP_SHARED);
			_exit(which(cm, 3) == 3 ? 0 : 3);
		}
		int st;
		while (waitpid(pid, &st, 0) < 0 && errno == EINTR)
			;
		printf("5c. [%s] this process keeps its mapping, another one pwrites page 3, maps the file anew (its new mapping shows the new bytes: %s) and exits: this process's mapping shows them: %s\n",
		       d, WIFEXITED(st) && WEXITSTATUS(st) == 0 ? "yes" : WIFEXITED(st) && WEXITSTATUS(st) == 3 ? "no" : "helper failed",
		       shows(m, 3, 3, 0));
		munmap(m, NP * pg);
	}
	close(fd);

	/* 6 */
	fd = fresh(f);
	{
		unsigned char *p = mapit(fd, NP, PROT_READ, MAP_PRIVATE);
		unsigned char *pu = mapit(fd, NP, PROT_READ, MAP_PRIVATE);
		touch(p, NP);
		pwpage(fd, 1, 1);
		now = shows(p, 1, 1, 0);
		efs = rc(fsync(fd));
		afs = shows(p, 1, 1, 0);
		sleep(1);
		printf("6. [%s] mmap(PROT_READ, MAP_PRIVATE), then pwrite of page 1: the mapping shows the new bytes at once: %s; after fsync%s: %s; after 1 s: %s; a private mapping made before the pwrite and first touched after it: %s\n",
		       d, now, fails(efs), afs, shows(p, 1, 1, 0), shows(pu, 1, 1, 0));
		munmap(p, NP * pg);
		munmap(pu, NP * pg);
	}
	close(fd);

	/* 7 */
	fd = fresh(f);
	{
		unsigned char *m = mapit(fd, NP, PROT_READ, MAP_SHARED);
		touch(m, NP);
		pwpage(fd, 1, 1);
		now = shows(m, 1, 1, 0);
		int ei = rc(msync(m + pg, pg, MS_INVALIDATE));
		const char *ai = shows(m, 1, 1, 0);
		pwpage(fd, 2, 2);
		const char *now2 = shows(m, 2, 2, 0);
		int ei2 = rc(msync(m, NP * pg, MS_INVALIDATE));
		printf("7. [%s] read-only MAP_SHARED mapping, pwrite of page 1 (shown at once: %s), msync(MS_INVALIDATE) of that page%s: the mapping shows the new bytes: %s; pwrite of page 2 (shown at once: %s), msync(MS_INVALIDATE) of the whole mapping%s: %s\n",
		       d, now, fails(ei), ai, now2, fails(ei2), shows(m, 2, 2, 0));
		munmap(m, NP * pg);
	}
	close(fd);

	/* 8 */
	fd = fresh(f);
	{
		const long len[] = {NP * pg, NP * pg + 100, (NP + 1) * pg, 2 * NP * pg, 256 * pg};
		char line[512];
		int o = snprintf(line, sizeof line, "8. [%s] file of %ld bytes, mmap(PROT_READ, MAP_SHARED / MAP_PRIVATE) of", d, NP * pg);
		for (size_t i = 0; i < sizeof len / sizeof len[0]; i++) {
			unsigned char *ps = mmap(NULL, len[i], PROT_READ, MAP_SHARED, fd, 0);
			int es = ps == MAP_FAILED ? errno : 0;
			unsigned char *pp = mmap(NULL, len[i], PROT_READ, MAP_PRIVATE, fd, 0);
			int ep = pp == MAP_FAILED ? errno : 0;
			o += snprintf(line + o, sizeof line - o, "%s %ld bytes: %s / %s", i ? ";" : "", len[i], es ? errname(es) : "ok",
				      ep ? errname(ep) : "ok");
			if (!es)
				munmap(ps, len[i]);
			if (!ep)
				munmap(pp, len[i]);
		}
		printf("%s\n", line);
	}
	close(fd);
	unlink(f);
}

int main(void) {
	setvbuf(stdout, NULL, _IOLBF, 0);
	pg = sysconf(_SC_PAGESIZE);
	char cwd[PATH_MAX];
	if (!getcwd(cwd, sizeof cwd))
		die("getcwd");
	run("cwd", cwd);
	run("shmem", SHMDIR);
	return 0;
}
