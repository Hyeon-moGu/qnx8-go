/* Facts about file locks and shared file mappings, as the go command, the
 * compiler and the linker use them when they run on QNX 8.0. The users
 * are:
 *   - cmd/go/internal/lockedfile and cmd/go/internal/mmap
 *   - cmd/internal/bio and the input files of cmd/compile
 *   - the output buffer of cmd/link
 *   - the counter files of golang.org/x/telemetry
 * Steps 2 to 7 run once on a file in the current directory and once on a
 * file in a new directory under /tmp. The current directory is a qnx6
 * file system under /data on the test target. Step 1 shows what serves
 * /tmp.
 *  1. /tmp: whether it is a symbolic link, where it leads, the file
 *     system type that statvfs reports, and whether it is the device of
 *     the current directory
 *  2. flock:
 *       - whether libc has it
 *       - whether a lock taken through one open file description excludes
 *         a second description in the same process and one in another
 *         process
 *       - shared against shared and against exclusive
 *       - the errno of LOCK_NB
 *       - whether closing another descriptor of the file releases the
 *         lock. Under flock semantics it does not.
 *       - release on close of the last descriptor of the description, and
 *         when the holding process dies
 *  3. fcntl F_SETLK and F_GETLK: the same questions. In particular, the
 *     step shows whether closing any descriptor of the file drops the
 *     locks of the process. That is the POSIX rule that filelock_fcntl.go
 *     of cmd/go works around. The step also shows whether flock and fcntl
 *     locks see each other.
 *  4. flock(LOCK_EX) and fcntl(F_SETLKW) blocked behind another process,
 *     while SIGALRM arrives after 100 ms. The handler is installed without
 *     SA_RESTART. QNX has none, and the preemption signals of Go interrupt
 *     calls the same way. The step shows whether the call is interrupted,
 *     the errno, and whether the retry then gets the lock.
 *  5. mmap(PROT_READ, MAP_SHARED) of a file at offset 0, at a page-aligned
 *     offset, and rounded up past the end of the file
 *  6. the linker's output file. The sequence is posix_fallocate,
 *     ftruncate, mmap(PROT_READ|PROT_WRITE, MAP_SHARED), stores, munmap
 *     without msync and pread through another descriptor. Then come a
 *     larger second mapping after a second ftruncate, close and read().
 *     The step repeats this with msync(MS_SYNC) before each munmap.
 *  7. the counter file of x/telemetry. The file is extended with pwrite.
 *     Two processes map it MAP_SHARED independently and increment one
 *     64-bit word with atomic adds. The step then shows the word as pread
 *     through a new descriptor sees it, and as the mappings see it:
 *       - without msync
 *       - after a pwrite made while mapped
 *       - both of these after msync
 *       - after the file is extended with pwrite and mapped a second time
 *         with the first mapping still in place, as x/telemetry grows a
 *         file
 *       - after munmap and close
 *       - after another process stores through its mapping and exits
 *         without munmap or msync, as a Go program with a counter file
 *         does
 *  8. in the current directory only, what an 8 MB file mapping costs in
 *     system memory. The step reads the free memory, which is st_size of
 *     /proc as in memrelease.c, at these points:
 *       - before open, after mmap, after touching every page, after munmap
 *         and after close, in three rounds with PROT_READ and one with
 *         PROT_READ|PROT_WRITE (MAP_SHARED)
 *       - after unlink, and 2 s later
 * Each line starts with the number of the step and the directory. Helper
 * processes come from fork. The program exits non-zero only if it cannot
 * run its steps. */
#include <dlfcn.h>
#include <errno.h>
#include <fcntl.h>
#include <limits.h>
#include <poll.h>
#include <signal.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/stat.h>
#include <sys/statvfs.h>
#include <sys/time.h>
#include <sys/wait.h>
#include <time.h>
#include <unistd.h>

#define E(x) {x, #x}
static const struct {
	int e;
	const char *name;
} errs[] = {E(EAGAIN), E(EWOULDBLOCK), E(EACCES), E(EINTR), E(EBADF), E(EINVAL), E(ENOSYS),
	    E(ENOLCK), E(EDEADLK), E(ENOTSUP), E(EOPNOTSUPP), E(EPERM), E(ENOMEM), E(ENODEV),
	    E(ENXIO), E(EFBIG), E(ENOSPC), E(ENOENT), E(EEXIST), E(ENOTDIR)};

static const char *ename(int e) {
	static char buf[4][32];
	static int k;
	for (size_t i = 0; i < sizeof errs / sizeof errs[0]; i++)
		if (errs[i].e == e)
			return errs[i].name;
	k = (k + 1) % 4;
	snprintf(buf[k], sizeof buf[k], "errno %d", e);
	return buf[k];
}

/* "ok" or "failed, EAGAIN (Resource temporarily unavailable)" for error
 * number e, 0 meaning success. */
static const char *res(int e) {
	static char buf[8][96];
	static int k;
	if (e == 0)
		return "ok";
	k = (k + 1) % 8;
	snprintf(buf[k], sizeof buf[k], "failed, %s (%s)", ename(e), strerror(e));
	return buf[k];
}

/* The error number of a call that returns -1 on failure. */
static int rc(int r) { return r < 0 ? errno : 0; }

static double now(void) {
	struct timespec t;
	clock_gettime(CLOCK_MONOTONIC, &t);
	return t.tv_sec + t.tv_nsec / 1e9;
}

static void die(const char *what) {
	printf("cannot run: %s: %s\n", what, strerror(errno));
	exit(1);
}

/* Lock kinds and the call that takes or drops one. For flock, F_RDLCK,
 * F_WRLCK and F_UNLCK stand for LOCK_SH, LOCK_EX and LOCK_UN. */
enum { FLOCK, FCNTL };

static int lk(int fd, int how, int type, int wait) {
	if (how == FLOCK) {
		int op = type == F_RDLCK ? LOCK_SH : type == F_WRLCK ? LOCK_EX : LOCK_UN;
		if (!wait && type != F_UNLCK)
			op |= LOCK_NB;
		return rc(flock(fd, op));
	}
	struct flock fl;
	memset(&fl, 0, sizeof fl);
	fl.l_type = type;
	fl.l_whence = SEEK_SET;
	return rc(fcntl(fd, wait ? F_SETLKW : F_SETLK, &fl));
}

static const char *lkname(int how, int type, int wait) {
	if (how == FLOCK) {
		if (type == F_UNLCK)
			return "flock(LOCK_UN)";
		if (type == F_RDLCK)
			return wait ? "flock(LOCK_SH)" : "flock(LOCK_SH|LOCK_NB)";
		return wait ? "flock(LOCK_EX)" : "flock(LOCK_EX|LOCK_NB)";
	}
	if (type == F_UNLCK)
		return "fcntl(F_SETLK, F_UNLCK)";
	if (type == F_RDLCK)
		return wait ? "fcntl(F_SETLKW, F_RDLCK)" : "fcntl(F_SETLK, F_RDLCK)";
	return wait ? "fcntl(F_SETLKW, F_WRLCK)" : "fcntl(F_SETLK, F_WRLCK)";
}

static int xread(int fd, void *p, size_t n) {
	size_t got = 0;
	while (got < n) {
		ssize_t r = read(fd, (char *)p + got, n - got);
		if (r < 0 && errno == EINTR)
			continue;
		if (r <= 0)
			return -1;
		got += r;
	}
	return 0;
}

static void reap(pid_t pid) {
	while (waitpid(pid, NULL, 0) < 0 && errno == EINTR)
		;
}

/* What another process found. */
struct reply {
	int err;
	int type;	/* F_GETLK: l_type found */
	int pid;	/* F_GETLK: l_pid found */
};

/* other starts a new process that opens path and makes one non-blocking
 * lock attempt of the given kind. If getlk is set, it makes an F_GETLK
 * for a write lock instead. The process reports what it found and exits
 * right after, which drops what it took. */
static struct reply other(const char *path, int how, int type, int getlk) {
	struct reply r = {0, 0, 0};
	int p[2];
	if (pipe(p) < 0)
		die("pipe");
	pid_t pid = fork();
	if (pid < 0)
		die("fork");
	if (pid == 0) {
		close(p[0]);
		int fd = open(path, O_RDWR);
		if (fd < 0)
			r.err = errno;
		else if (getlk) {
			struct flock fl;
			memset(&fl, 0, sizeof fl);
			fl.l_type = F_WRLCK;
			fl.l_whence = SEEK_SET;
			r.err = rc(fcntl(fd, F_GETLK, &fl));
			r.type = fl.l_type;
			r.pid = fl.l_pid;
		} else
			r.err = lk(fd, how, type, 0);
		write(p[1], &r, sizeof r);
		_exit(0);
	}
	close(p[1]);
	if (xread(p[0], &r, sizeof r) < 0)
		die("reading a helper's reply");
	close(p[0]);
	reap(pid);
	return r;
}

static const char *otherres(const char *path, int how, int type) {
	return res(other(path, how, type, 0).err);
}

/* A process that holds a lock until it is told to drop it, is killed, or
 * hold_ms have passed. */
struct holder {
	pid_t pid;
	int rel;	/* write a byte here to make it exit */
};

static struct holder hold(const char *path, int how, int type, int hold_ms) {
	int ready[2], rel[2];
	if (pipe(ready) < 0 || pipe(rel) < 0)
		die("pipe");
	pid_t pid = fork();
	if (pid < 0)
		die("fork");
	if (pid == 0) {
		close(ready[0]);
		close(rel[1]);
		int fd = open(path, O_RDWR);
		int e = fd < 0 ? errno : lk(fd, how, type, 1);
		write(ready[1], &e, sizeof e);
		struct pollfd pfd = {rel[0], POLLIN, 0};
		while (poll(&pfd, 1, hold_ms) < 0 && errno == EINTR)
			;
		_exit(0);
	}
	close(ready[1]);
	close(rel[0]);
	int e;
	if (xread(ready[0], &e, sizeof e) < 0)
		die("reading the holder's reply");
	close(ready[0]);
	if (e != 0) {
		errno = e;
		die("holder could not take its lock");
	}
	struct holder h = {pid, rel[1]};
	return h;
}

static void letgo(struct holder h) {
	write(h.rel, "x", 1);
	close(h.rel);
	reap(h.pid);
}

static void killholder(struct holder h) {
	kill(h.pid, SIGKILL);
	reap(h.pid);
	close(h.rel);
}

static int openrw(const char *path) {
	int fd = open(path, O_RDWR | O_CREAT, 0644);
	if (fd < 0)
		die(path);
	return fd;
}

static void step1(const char *cwd) {
	struct stat st, cst, tst;
	char buf[PATH_MAX], real[PATH_MAX];
	if (lstat("/tmp", &st) < 0) {
		printf("1. lstat(\"/tmp\"): %s\n", res(errno));
		return;
	}
	if (S_ISLNK(st.st_mode)) {
		ssize_t n = readlink("/tmp", buf, sizeof buf - 1);
		buf[n < 0 ? 0 : n] = 0;
		printf("1. /tmp is a symbolic link to \"%s\"\n", buf);
	} else
		printf("1. /tmp is not a symbolic link (mode %#o)\n", (unsigned)st.st_mode);
	if (realpath("/tmp", real))
		printf("1. realpath(\"/tmp\") = \"%s\"\n", real);
	struct statvfs v;
	if (statvfs("/tmp/.", &v) == 0)
		printf("1. statvfs(\"/tmp/.\"): f_basetype \"%s\", f_bsize %lu\n", v.f_basetype, (unsigned long)v.f_bsize);
	if (statvfs(".", &v) == 0)
		printf("1. statvfs(\".\") (%s): f_basetype \"%s\", f_bsize %lu\n", cwd, v.f_basetype, (unsigned long)v.f_bsize);
	if (stat(".", &cst) == 0 && stat("/tmp/.", &tst) == 0)
		printf("1. st_dev of \".\" %#llx, of \"/tmp/.\" %#llx: %s\n", (unsigned long long)cst.st_dev,
		       (unsigned long long)tst.st_dev, cst.st_dev == tst.st_dev ? "same device" : "different devices");
	printf("1. EAGAIN %d, EWOULDBLOCK %d, EACCES %d, EINTR %d; F_SETLK %#x, F_SETLKW %#x, F_GETLK %#x\n",
	       EAGAIN, EWOULDBLOCK, EACCES, EINTR, F_SETLK, F_SETLKW, F_GETLK);
}

static void step2(const char *d, const char *f) {
	printf("2. [%s] dlsym(RTLD_DEFAULT, \"flock\"): %s\n", d, dlsym(RTLD_DEFAULT, "flock") ? "found" : "not found");
	int fd1 = openrw(f), fd2 = openrw(f);
	printf("2. [%s] fd1, fd2: two open() calls, so two open file descriptions of one file in this process\n", d);
	printf("2. [%s] flock(fd1, LOCK_EX|LOCK_NB): %s\n", d, res(lk(fd1, FLOCK, F_WRLCK, 0)));
	printf("2. [%s] then flock(fd2, LOCK_EX|LOCK_NB), same process: %s\n", d, res(lk(fd2, FLOCK, F_WRLCK, 0)));
	printf("2. [%s] then flock(fd2, LOCK_SH|LOCK_NB), same process: %s\n", d, res(lk(fd2, FLOCK, F_RDLCK, 0)));
	printf("2. [%s] then another process, LOCK_EX|LOCK_NB: %s; LOCK_SH|LOCK_NB: %s\n", d,
	       otherres(f, FLOCK, F_WRLCK), otherres(f, FLOCK, F_RDLCK));
	printf("2. [%s] flock(fd1, LOCK_UN): %s\n", d, res(lk(fd1, FLOCK, F_UNLCK, 0)));
	printf("2. [%s] then flock(fd2, LOCK_EX|LOCK_NB): %s\n", d, res(lk(fd2, FLOCK, F_WRLCK, 0)));
	lk(fd2, FLOCK, F_UNLCK, 0);

	printf("2. [%s] shared: flock(fd1, LOCK_SH|LOCK_NB): %s; flock(fd2, LOCK_SH|LOCK_NB): %s\n", d,
	       res(lk(fd1, FLOCK, F_RDLCK, 0)), res(lk(fd2, FLOCK, F_RDLCK, 0)));
	printf("2. [%s] with both shared: another process LOCK_SH|LOCK_NB: %s; LOCK_EX|LOCK_NB: %s\n", d,
	       otherres(f, FLOCK, F_RDLCK), otherres(f, FLOCK, F_WRLCK));
	lk(fd1, FLOCK, F_UNLCK, 0);
	lk(fd2, FLOCK, F_UNLCK, 0);

	printf("2. [%s] flock(fd1, LOCK_EX|LOCK_NB): %s\n", d, res(lk(fd1, FLOCK, F_WRLCK, 0)));
	int fd3 = openrw(f);
	close(fd3);
	printf("2. [%s] after open and close of a third descriptor fd3: another process LOCK_EX|LOCK_NB: %s\n", d,
	       otherres(f, FLOCK, F_WRLCK));
	int fd1b = dup(fd1);
	close(fd1);
	printf("2. [%s] after fd1b = dup(fd1) and close(fd1): another process LOCK_EX|LOCK_NB: %s\n", d,
	       otherres(f, FLOCK, F_WRLCK));
	close(fd1b);
	printf("2. [%s] after close(fd1b), the last descriptor of that description: another process LOCK_EX|LOCK_NB: %s\n", d,
	       otherres(f, FLOCK, F_WRLCK));

	struct holder h = hold(f, FLOCK, F_WRLCK, 2000);
	printf("2. [%s] another process holds LOCK_EX: flock(fd2, LOCK_EX|LOCK_NB): %s\n", d, res(lk(fd2, FLOCK, F_WRLCK, 0)));
	killholder(h);
	printf("2. [%s] after that process was killed (SIGKILL) and reaped: flock(fd2, LOCK_EX|LOCK_NB): %s\n", d,
	       res(lk(fd2, FLOCK, F_WRLCK, 0)));
	close(fd2);
}

static void step3(const char *d, const char *f) {
	int fd1 = openrw(f), fd2 = openrw(f);
	printf("3. [%s] fcntl(fd1, F_SETLK, F_WRLCK): %s\n", d, res(lk(fd1, FCNTL, F_WRLCK, 0)));
	printf("3. [%s] then fcntl(fd2, F_SETLK, F_WRLCK), second description, same process: %s\n", d,
	       res(lk(fd2, FCNTL, F_WRLCK, 0)));
	struct reply g = other(f, FCNTL, F_WRLCK, 1);
	printf("3. [%s] then another process: F_SETLK F_WRLCK: %s; F_RDLCK: %s; F_GETLK: %s, l_type %s, l_pid %s\n", d,
	       otherres(f, FCNTL, F_WRLCK), otherres(f, FCNTL, F_RDLCK), res(g.err),
	       g.type == F_WRLCK ? "F_WRLCK" : g.type == F_RDLCK ? "F_RDLCK" : g.type == F_UNLCK ? "F_UNLCK" : "other",
	       g.pid == getpid() ? "this process" : "not this process");
	close(fd1);
	close(fd2);

	fd1 = openrw(f);
	printf("3. [%s] shared: fcntl(fd1, F_SETLK, F_RDLCK): %s\n", d, res(lk(fd1, FCNTL, F_RDLCK, 0)));
	printf("3. [%s] then another process F_RDLCK: %s; F_WRLCK: %s\n", d, otherres(f, FCNTL, F_RDLCK),
	       otherres(f, FCNTL, F_WRLCK));
	close(fd1);

	fd1 = openrw(f);
	printf("3. [%s] fcntl(fd1, F_SETLK, F_WRLCK): %s\n", d, res(lk(fd1, FCNTL, F_WRLCK, 0)));
	printf("3. [%s] then another process F_WRLCK: %s\n", d, otherres(f, FCNTL, F_WRLCK));
	int fd3 = openrw(f);
	close(fd3);
	printf("3. [%s] after open and close of another descriptor fd3 (fd1 still open): another process F_WRLCK: %s\n", d,
	       otherres(f, FCNTL, F_WRLCK));
	close(fd1);

	fd2 = openrw(f);
	struct holder h = hold(f, FCNTL, F_WRLCK, 2000);
	printf("3. [%s] another process holds F_WRLCK: fcntl(fd2, F_SETLK, F_WRLCK): %s\n", d, res(lk(fd2, FCNTL, F_WRLCK, 0)));
	killholder(h);
	printf("3. [%s] after that process was killed (SIGKILL) and reaped: fcntl(fd2, F_SETLK, F_WRLCK): %s\n", d,
	       res(lk(fd2, FCNTL, F_WRLCK, 0)));
	close(fd2);

	fd2 = openrw(f);
	h = hold(f, FLOCK, F_WRLCK, 2000);
	printf("3. [%s] another process holds flock LOCK_EX: fcntl(fd2, F_SETLK, F_WRLCK): %s\n", d,
	       res(lk(fd2, FCNTL, F_WRLCK, 0)));
	letgo(h);
	close(fd2);
	fd2 = openrw(f);
	h = hold(f, FCNTL, F_WRLCK, 2000);
	printf("3. [%s] another process holds fcntl F_WRLCK: flock(fd2, LOCK_EX|LOCK_NB): %s\n", d,
	       res(lk(fd2, FLOCK, F_WRLCK, 0)));
	letgo(h);
	close(fd2);
}

static volatile sig_atomic_t alarms;
static void onalarm(int s) {
	(void)s;
	alarms++;
}

static void step4(const char *d, const char *f) {
	struct sigaction sa;
	memset(&sa, 0, sizeof sa);
	sa.sa_handler = onalarm;
	sa.sa_flags = 0;
	sigemptyset(&sa.sa_mask);
	sigaction(SIGALRM, &sa, NULL);
	for (int how = FLOCK; how <= FCNTL; how++) {
		int fd = openrw(f);
		struct holder h = hold(f, how, F_WRLCK, 1000);
		struct itimerval it;
		memset(&it, 0, sizeof it);
		it.it_value.tv_usec = 100000;
		alarms = 0;
		setitimer(ITIMER_REAL, &it, NULL);
		double t0 = now();
		int e = lk(fd, how, F_WRLCK, 1);
		double t1 = now();
		printf("4. [%s] %s blocked behind another process, SIGALRM after 100 ms: %s after %.0f ms, %d SIGALRM handled\n",
		       d, lkname(how, F_WRLCK, 1), res(e), (t1 - t0) * 1e3, (int)alarms);
		if (e == EINTR) {
			letgo(h);
			t0 = now();
			e = lk(fd, how, F_WRLCK, 1);
			printf("4. [%s] retry after EINTR, the other process gone: %s after %.0f ms\n", d, res(e), (now() - t0) * 1e3);
		} else
			reap(h.pid), close(h.rel);
		close(fd);
	}
	signal(SIGALRM, SIG_DFL);
}

static unsigned char pat(long i, int salt) { return (unsigned char)(i * 7 + 3 + salt); }

/* Index of the first byte of p[0:n] that differs from the pattern, or -1. */
static long check(const unsigned char *p, long n, long base, int salt) {
	for (long i = 0; i < n; i++)
		if (p[i] != pat(base + i, salt))
			return i;
	return -1;
}

static const char *cmpres(long bad, long n) {
	static char buf[4][96];
	static int k;
	k = (k + 1) % 4;
	if (bad < 0)
		snprintf(buf[k], sizeof buf[k], "all %ld bytes as written", n);
	else
		snprintf(buf[k], sizeof buf[k], "differs from byte %ld of %ld on", bad, n);
	return buf[k];
}

static void writepat(int fd, long n, int salt) {
	unsigned char *b = malloc(n);
	for (long i = 0; i < n; i++)
		b[i] = pat(i, salt);
	for (long done = 0; done < n;) {
		ssize_t r = write(fd, b + done, n - done);
		if (r < 0 && errno == EINTR)
			continue;
		if (r <= 0)
			die("write");
		done += r;
	}
	free(b);
}

static void step5(const char *d, const char *f) {
	long pg = sysconf(_SC_PAGESIZE);
	int fd = open(f, O_RDWR | O_CREAT | O_TRUNC, 0644);
	if (fd < 0)
		die(f);
	writepat(fd, 4 * pg, 0);
	unsigned char *p = mmap(NULL, 4 * pg, PROT_READ, MAP_SHARED, fd, 0);
	if (p == MAP_FAILED)
		printf("5. [%s] mmap(4 pages, PROT_READ, MAP_SHARED, offset 0): %s\n", d, res(errno));
	else {
		printf("5. [%s] mmap(4 pages, PROT_READ, MAP_SHARED, offset 0): ok, %s\n", d, cmpres(check(p, 4 * pg, 0, 0), 4 * pg));
		munmap(p, 4 * pg);
	}
	p = mmap(NULL, pg + 100, PROT_READ, MAP_SHARED, fd, 2 * pg);
	if (p == MAP_FAILED)
		printf("5. [%s] mmap(1 page + 100 bytes, PROT_READ, MAP_SHARED, offset 2 pages): %s\n", d, res(errno));
	else {
		printf("5. [%s] mmap(1 page + 100 bytes, PROT_READ, MAP_SHARED, offset 2 pages): ok, %s\n", d,
		       cmpres(check(p, pg + 100, 2 * pg, 0), pg + 100));
		munmap(p, pg + 100);
	}
	close(fd);
	/* A file that does not end on a page boundary, mapped rounded up. */
	long n = 2 * pg + 1000;
	fd = open(f, O_RDWR | O_CREAT | O_TRUNC, 0644);
	writepat(fd, n, 0);
	p = mmap(NULL, 3 * pg, PROT_READ, MAP_SHARED, fd, 0);
	if (p == MAP_FAILED)
		printf("5. [%s] file of %ld bytes, mmap(3 pages, PROT_READ, MAP_SHARED): %s\n", d, n, res(errno));
	else {
		long nz = 0;
		for (long i = n; i < 3 * pg; i++)
			nz += p[i] != 0;
		printf("5. [%s] file of %ld bytes, mmap(3 pages, PROT_READ, MAP_SHARED): ok, %s, %ld nonzero bytes after the end\n", d,
		       n, cmpres(check(p, n, 0, 0), n), nz);
		munmap(p, 3 * pg);
	}
	close(fd);
	unlink(f);
}

/* The linker's sequence. sync says whether msync(MS_SYNC) runs before each
 * munmap. */
static void linkout(const char *d, const char *f, int sync) {
	const long n1 = 1 << 20, n2 = 2 << 20;
	const char *tag = sync ? "with msync" : "without msync";
	int fd = open(f, O_RDWR | O_CREAT | O_TRUNC, 0755);
	if (fd < 0)
		die(f);
	int e = posix_fallocate(fd, 0, n1);
	printf("6. [%s] %s: posix_fallocate(fd, 0, 1 MB): %s; ftruncate(1 MB): %s\n", d, tag, res(e), res(rc(ftruncate(fd, n1))));
	unsigned char *p = mmap(NULL, n1, PROT_READ | PROT_WRITE, MAP_SHARED, fd, 0);
	if (p == MAP_FAILED) {
		printf("6. [%s] %s: mmap(1 MB, PROT_READ|PROT_WRITE, MAP_SHARED): %s\n", d, tag, res(errno));
		close(fd);
		unlink(f);
		return;
	}
	for (long i = 0; i < n1; i++)
		p[i] = pat(i, sync);
	const char *ms = sync ? res(rc(msync(p, n1, MS_SYNC))) : "not called";
	const char *mu = res(rc(munmap(p, n1)));
	printf("6. [%s] %s: mmap(1 MB, PROT_READ|PROT_WRITE, MAP_SHARED): ok; stores; msync: %s; munmap: %s\n", d, tag, ms, mu);
	{
		unsigned char *b = malloc(n1);
		int rfd = open(f, O_RDONLY);
		ssize_t r = rfd < 0 ? -1 : pread(rfd, b, n1, 0);
		printf("6. [%s] %s: pread of 1 MB through a new descriptor after that munmap, before close: %zd bytes, %s\n", d, tag, r,
		       cmpres(check(b, r < 0 ? 0 : r, 0, sync), r < 0 ? 0 : r));
		if (rfd >= 0)
			close(rfd);
		free(b);
	}
	printf("6. [%s] %s: ftruncate(2 MB): %s\n", d, tag, res(rc(ftruncate(fd, n2))));
	p = mmap(NULL, n2, PROT_READ | PROT_WRITE, MAP_SHARED, fd, 0);
	if (p == MAP_FAILED) {
		printf("6. [%s] %s: second mmap(2 MB): %s\n", d, tag, res(errno));
		close(fd);
		unlink(f);
		return;
	}
	printf("6. [%s] %s: second mmap(2 MB): ok; its first 1 MB: %s\n", d, tag, cmpres(check(p, n1, 0, sync), n1));
	for (long i = n1; i < n2; i++)
		p[i] = pat(i, sync);
	ms = sync ? res(rc(msync(p, n2, MS_SYNC))) : "not called";
	mu = res(rc(munmap(p, n2)));
	const char *cl = res(rc(close(fd)));
	printf("6. [%s] %s: stores to the second 1 MB; msync: %s; munmap: %s; close: %s\n", d, tag, ms, mu, cl);
	fd = open(f, O_RDONLY);
	struct stat st;
	fstat(fd, &st);
	unsigned char *b = malloc(n2);
	long got = 0;
	for (ssize_t r; got < n2 && (r = read(fd, b + got, n2 - got)) > 0;)
		got += r;
	printf("6. [%s] %s: reopened, st_size %lld, read() returned %ld bytes: %s\n", d, tag, (long long)st.st_size, got,
	       cmpres(check(b, got, 0, sync), got));
	free(b);
	close(fd);
	unlink(f);
}

/* What read() sees at off of f, through a new descriptor. It is the
 * 64-bit word, or 8 bytes as text. */
static const char *preadword(const char *f, long off) {
	static char buf[4][64];
	static int k;
	k = (k + 1) % 4;
	uint64_t v = 0;
	int fd = open(f, O_RDONLY);
	ssize_t r = fd < 0 ? -1 : pread(fd, &v, sizeof v, off);
	if (r != (ssize_t)sizeof v)
		snprintf(buf[k], sizeof buf[k], "pread returned %zd", r);
	else
		snprintf(buf[k], sizeof buf[k], "%llu", (unsigned long long)v);
	if (fd >= 0)
		close(fd);
	return buf[k];
}

static const char *preadstr(const char *f, long off) {
	static char buf[4][64];
	static int k;
	k = (k + 1) % 4;
	char s[9] = {0};
	int fd = open(f, O_RDONLY);
	ssize_t r = fd < 0 ? -1 : pread(fd, s, 8, off);
	if (r != 8)
		snprintf(buf[k], sizeof buf[k], "pread returned %zd", r);
	else
		snprintf(buf[k], sizeof buf[k], "\"%s\"", s);
	if (fd >= 0)
		close(fd);
	return buf[k];
}

static void step7(const char *d, const char *f) {
	const long n1 = 64 << 10, n2 = 128 << 10, off = 1024, iters = 50000;
	int fd = open(f, O_RDWR | O_CREAT | O_TRUNC, 0666);
	if (fd < 0)
		die(f);
	char hdr[512];
	memset(hdr, 0, sizeof hdr);
	strcpy(hdr, "counter file header\n");
	char zero[8] = {0};
	if (pwrite(fd, hdr, sizeof hdr, 0) != (ssize_t)sizeof hdr || pwrite(fd, zero, sizeof zero, n1 - sizeof zero) != (ssize_t)sizeof zero)
		die("pwrite");
	int go[2], done[2];
	if (pipe(go) < 0 || pipe(done) < 0)
		die("pipe");
	pid_t pid = fork();
	if (pid < 0)
		die("fork");
	if (pid == 0) {
		close(go[1]);
		close(done[0]);
		int cfd = open(f, O_RDWR);
		char *cp = cfd < 0 ? MAP_FAILED : mmap(NULL, n1, PROT_READ | PROT_WRITE, MAP_SHARED, cfd, 0);
		int e = cp == MAP_FAILED ? errno : 0;
		char c;
		xread(go[0], &c, 1);
		if (e == 0)
			for (long i = 0; i < iters; i++)
				__atomic_fetch_add((uint64_t *)(cp + off), 1, __ATOMIC_SEQ_CST);
		write(done[1], &e, sizeof e);
		_exit(0);
	}
	close(go[0]);
	close(done[1]);
	char *p = mmap(NULL, n1, PROT_READ | PROT_WRITE, MAP_SHARED, fd, 0);
	if (p == MAP_FAILED) {
		printf("7. [%s] mmap(64 KB, PROT_READ|PROT_WRITE, MAP_SHARED): %s\n", d, res(errno));
		write(go[1], "x", 1);
		reap(pid);
		close(fd);
		unlink(f);
		return;
	}
	write(go[1], "x", 1);
	for (long i = 0; i < iters; i++)
		__atomic_fetch_add((uint64_t *)(p + off), 1, __ATOMIC_SEQ_CST);
	int ce;
	if (xread(done[0], &ce, sizeof ce) < 0)
		die("reading the helper's reply");
	reap(pid);
	uint64_t *w = (uint64_t *)(p + off);
	printf("7. [%s] file extended with pwrite to 64 KB; this process and another one (its own open and mmap: %s) each made %ld atomic adds to one word of their MAP_SHARED mapping: the word is %llu (expected %ld)\n",
	       d, res(ce), iters, (unsigned long long)__atomic_load_n(w, __ATOMIC_SEQ_CST), 2 * iters);
	printf("7. [%s] the word as pread through a new descriptor sees it, no msync: %s\n", d, preadword(f, off));
	ssize_t r = pwrite(fd, "QNXFACTS", 8, 2048);
	printf("7. [%s] pwrite of 8 bytes \"QNXFACTS\" at offset 2048 while mapped (%zd): the mapping shows \"%.8s\", pread shows %s\n", d,
	       r, p + 2048, preadstr(f, 2048));
	const char *ms = res(rc(msync(p, n1, MS_SYNC)));
	printf("7. [%s] msync(MS_SYNC) of the mapping: %s; then pread of the word: %s; pread at 2048: %s\n", d, ms,
	       preadword(f, off), preadstr(f, 2048));
	if (pwrite(fd, zero, sizeof zero, n2 - sizeof zero) != (ssize_t)sizeof zero)
		die("pwrite");
	char *q = mmap(NULL, n2, PROT_READ | PROT_WRITE, MAP_SHARED, fd, 0);
	if (q == MAP_FAILED)
		printf("7. [%s] extended to 128 KB with pwrite, second mmap(128 KB) with the first still mapped: %s\n", d, res(errno));
	else {
		printf("7. [%s] extended to 128 KB with pwrite, second mmap(128 KB) with the first still mapped: ok, the word is %llu there, offset 2048 shows \"%.8s\"\n",
		       d, (unsigned long long)*(uint64_t *)(q + off), q + 2048);
		__atomic_fetch_add(w, 1, __ATOMIC_SEQ_CST);
		printf("7. [%s] one more atomic add through the first mapping: the second mapping shows %llu\n", d,
		       (unsigned long long)__atomic_load_n((uint64_t *)(q + off), __ATOMIC_SEQ_CST));
		munmap(q, n2);
	}
	munmap(p, n1);
	close(fd);
	printf("7. [%s] after munmap of both and close: pread of the word: %s; pread at 2048: %s\n", d, preadword(f, off),
	       preadstr(f, 2048));
	/* A process that stores through its mapping and exits without munmap
	 * or msync, as a Go program with a telemetry counter file does. */
	pid = fork();
	if (pid < 0)
		die("fork");
	if (pid == 0) {
		int cfd = open(f, O_RDWR);
		char *cp = cfd < 0 ? MAP_FAILED : mmap(NULL, n2, PROT_READ | PROT_WRITE, MAP_SHARED, cfd, 0);
		if (cp != MAP_FAILED)
			__atomic_fetch_add((uint64_t *)(cp + off), 1000, __ATOMIC_SEQ_CST);
		_exit(cp == MAP_FAILED);
	}
	int st;
	while (waitpid(pid, &st, 0) < 0 && errno == EINTR)
		;
	printf("7. [%s] another process mapped the file, added 1000 to the word and exited (status %d) without munmap or msync: pread of the word: %s\n",
	       d, WIFEXITED(st) ? WEXITSTATUS(st) : -1, preadword(f, off));
	unlink(f);
}

static long long freemem(void) {
	struct stat st;
	if (stat("/proc", &st) != 0)
		return -1;
	return st.st_size;
}

static void step8(const char *d, const char *f) {
	const long n = 8 << 20;
	long pg = sysconf(_SC_PAGESIZE);
	int fd = open(f, O_RDWR | O_CREAT | O_TRUNC, 0644);
	if (fd < 0)
		die(f);
	writepat(fd, n, 0);
	fsync(fd);
	close(fd);
	long long start = freemem();
	for (int round = 0; round < 4; round++) {
		int rw = round == 3;
		int prot = rw ? PROT_READ | PROT_WRITE : PROT_READ;
		const char *pn = rw ? "PROT_READ|PROT_WRITE" : "PROT_READ";
		long long f0 = freemem();
		fd = open(f, rw ? O_RDWR : O_RDONLY);
		unsigned char *p = fd < 0 ? MAP_FAILED : mmap(NULL, n, prot, MAP_SHARED, fd, 0);
		if (p == MAP_FAILED) {
			printf("8. [%s] open and mmap(16 MB, %s, MAP_SHARED): %s\n", d, pn, res(errno));
			continue;
		}
		long long f1 = freemem();
		unsigned sum = 0;
		for (long i = 0; i < n; i += pg) {
			sum += p[i];
			if (rw)
				p[i] = pat(i, 0);
		}
		long long f2 = freemem();
		munmap(p, n);
		long long f3 = freemem();
		close(fd);
		long long f4 = freemem();
		printf("8. [%s] round %d, 8 MB file, open and mmap(%s, MAP_SHARED): free memory %+lld KB after mmap, %+lld KB after touching every page, %+lld KB after munmap, %+lld KB after close; %+lld KB since before round 1 (checksum %u)\n",
		       d, round + 1, pn, (f1 - f0) / 1024, (f2 - f0) / 1024, (f3 - f0) / 1024, (f4 - f0) / 1024, (f4 - start) / 1024, sum);
	}
	unlink(f);
	printf("8. [%s] after unlink of the file: free memory %+lld KB since before round 1\n", d, (freemem() - start) / 1024);
	sleep(2);
	printf("8. [%s] 2 s later: free memory %+lld KB since before round 1\n", d, (freemem() - start) / 1024);
}

int main(void) {
	setvbuf(stdout, NULL, _IOLBF, 0);
	char cwd[PATH_MAX];
	if (!getcwd(cwd, sizeof cwd))
		die("getcwd");
	char tdir[] = "/tmp/filelock.XXXXXX";
	if (!mkdtemp(tdir))
		die("mkdtemp under /tmp");
	printf("1. current directory \"%s\", test directory under /tmp \"%s\"\n", cwd, tdir);
	step1(cwd);
	const char *dirs[2] = {cwd, tdir}, *labels[2] = {"cwd", "/tmp"};
	for (int i = 0; i < 2; i++) {
		const char *d = labels[i];
		char f[PATH_MAX];
		snprintf(f, sizeof f, "%s/filelock.f", dirs[i]);
		step2(d, f);
		step3(d, f);
		step4(d, f);
		unlink(f);
		snprintf(f, sizeof f, "%s/filelock.map", dirs[i]);
		step5(d, f);
		linkout(d, f, 0);
		linkout(d, f, 1);
		step7(d, f);
		if (i == 0)
			step8(d, f);
	}
	rmdir(tdir);
	return 0;
}
