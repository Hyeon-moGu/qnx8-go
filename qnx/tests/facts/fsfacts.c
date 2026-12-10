/* Facts about memory mappings, descriptors and file systems that make the
 * port adapt some of the tests of Go, in syscall, os, os.Root and
 * path/filepath. Everything is created in the current directory and
 * removed again. The current directory is a qnx6 file system under /data
 * on the test target.
 *  1. mmap with MAP_FIXED at an address that is not page aligned
 *  2. RLIMIT_NOFILE, and how many descriptors can actually be opened
 *  3. the time stamp resolution that the file system stores
 *  4. a directory descriptor follows the path it was opened with, not the
 *     directory. After the parent is renamed, lookups through it fail,
 *     and it then reaches a new directory at the old path. This weakens
 *     os.Root, which assumes that the descriptor pins a directory.
 *  5. rename versus renameat of "dir/" onto a symbolic link to a
 *     directory
 *  6. whether the current directory counts towards PATH_MAX. The step
 *     creates nested directories with relative names until it fails.
 *  7. the errno of unlink and unlinkat on a directory
 * dirfd.c and paths.c cover the other directory and path facts. */
#include <errno.h>
#include <fcntl.h>
#include <limits.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/resource.h>
#include <sys/stat.h>
#include <sys/statvfs.h>
#include <unistd.h>

#define E(x) {x, #x}
static const struct {
	int e;
	const char *name;
} errs[] = {E(EPERM), E(ENOENT), E(EBADF), E(ENOMEM), E(EACCES), E(EBUSY), E(EEXIST), E(EXDEV),
	    E(ENOTDIR), E(EISDIR), E(EINVAL), E(ENFILE), E(EMFILE), E(ENOSPC), E(EROFS), E(ENOTSUP),
	    E(ENAMETOOLONG), E(ENOSYS), E(ELOOP), E(ENOTEMPTY), E(EOPNOTSUPP), E(ERANGE)};

static const char *ename(int e) {
	static char buf[32];
	for (size_t i = 0; i < sizeof errs / sizeof errs[0]; i++)
		if (errs[i].e == e)
			return errs[i].name;
	snprintf(buf, sizeof buf, "errno %d", e);
	return buf;
}

/* "ok" or "failed, ENOTDIR (Not a directory)" for a call returning < 0 */
static const char *res(long r) {
	static char buf[4][96];
	static int k;
	k = (k + 1) % 4;
	if (r >= 0)
		return "ok";
	snprintf(buf[k], sizeof buf[k], "failed, %s (%s)", ename(errno), strerror(errno));
	return buf[k];
}

static void put(const char *path, const char *s) {
	int fd = open(path, O_CREAT | O_TRUNC | O_WRONLY, 0644);
	if (fd >= 0) {
		write(fd, s, strlen(s));
		close(fd);
	}
}

/* Remove a file, a symlink or an empty directory, whichever it is. */
static void rm(const char *path) {
	if (unlink(path) < 0)
		rmdir(path);
}

static void mapfixed(void) {
	long pg = sysconf(_SC_PAGESIZE);
	char *base = mmap(NULL, 2 * pg, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANON, -1, 0);
	if (base == MAP_FAILED) {
		printf("1. mmap of two anonymous pages failed: %s\n", res(-1));
		return;
	}
	memset(base, 0x5a, 2 * pg);
	char *p = mmap(base + 2048, pg, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANON | MAP_FIXED, -1, 0);
	if (p == MAP_FAILED)
		printf("1. mmap(base+2048, %ld, MAP_PRIVATE|MAP_ANON|MAP_FIXED) with base page aligned: %s\n", pg, res(-1));
	else
		printf("1. mmap(base+2048, %ld, MAP_PRIVATE|MAP_ANON|MAP_FIXED) with base page aligned: returned base%+ld; bytes filled with 0x5a before are now %#x at base, %#x at base+2048, %#x at base+%ld\n",
		       pg, (long)(p - base), (unsigned char)base[0], (unsigned char)base[2048],
		       (unsigned char)base[pg + 2048], pg + 2048);
	munmap(base, 2 * pg);
}

static void nofile(void) {
	struct rlimit rl;
	if (getrlimit(RLIMIT_NOFILE, &rl) < 0) {
		printf("2. getrlimit(RLIMIT_NOFILE): %s\n", res(-1));
		return;
	}
	printf("2. getrlimit(RLIMIT_NOFILE): soft %lld, hard %lld\n", (long long)rl.rlim_cur, (long long)rl.rlim_max);
	enum { CAP = 100000 };
	int *fds = malloc(CAP * sizeof(int));
	int n = 0, e = 0, maxfd = -1;
	for (; n < CAP; n++) {
		fds[n] = open("/dev/null", O_RDONLY);
		if (fds[n] < 0) {
			e = errno;
			break;
		}
		if (fds[n] > maxfd)
			maxfd = fds[n];
	}
	if (n == CAP)
		printf("2. open(\"/dev/null\") repeatedly: stopped after %d descriptors without a failure\n", n);
	else
		printf("2. open(\"/dev/null\") repeatedly: %d more descriptors opened (highest fd %d), then failed with %s (%s)\n",
		       n, maxfd, ename(e), strerror(e));
	for (int i = 0; i < n; i++)
		close(fds[i]);
	free(fds);
}

static void stamps(void) {
	struct statvfs vfs;
	if (statvfs(".", &vfs) < 0)
		printf("3. statvfs(\".\"): %s\n", res(-1));
	else
		printf("3. statvfs(\".\"): f_basetype \"%s\"\n", vfs.f_basetype);
	const char *f = "fsfacts.t";
	put(f, "x");
	struct timespec ts[2] = {{1700000000, 123456789}, {1700000000, 123456789}};
	struct stat st;
	int r = utimensat(AT_FDCWD, f, ts, 0);
	stat(f, &st);
	printf("3. utimensat(atime = mtime = 1700000000.123456789 s): %s; stat gives mtime %lld.%09ld s, atime %lld.%09ld s\n",
	       res(r), (long long)st.st_mtim.tv_sec, (long)st.st_mtim.tv_nsec, (long long)st.st_atim.tv_sec,
	       (long)st.st_atim.tv_nsec);
	int fd = open(f, O_RDWR);
	struct timespec t2[2] = {{1700000001, 987654321}, {1700000001, 987654321}};
	r = futimens(fd, t2);
	fstat(fd, &st);
	printf("3. futimens(atime = mtime = 1700000001.987654321 s): %s; fstat gives mtime %lld.%09ld s, atime %lld.%09ld s\n",
	       res(r), (long long)st.st_mtim.tv_sec, (long)st.st_mtim.tv_nsec, (long long)st.st_atim.tv_sec,
	       (long)st.st_atim.tv_nsec);
	close(fd);
	unlink(f);
}

/* Open, read and stat "f" through dfd and print the results. */
static void through(int dfd, const char *when) {
	char buf[16] = "";
	int fd = openat(dfd, "f", O_RDONLY);
	int oe = errno;
	if (fd >= 0) {
		int n = read(fd, buf, sizeof buf - 1);
		buf[n > 0 ? n : 0] = 0;
		close(fd);
	}
	struct stat st;
	int r = fstatat(dfd, "f", &st, 0);
	char ores[160];
	if (fd >= 0)
		snprintf(ores, sizeof ores, "ok, read \"%s\"", buf);
	else
		snprintf(ores, sizeof ores, "failed, %s (%s)", ename(oe), strerror(oe));
	printf("4. %s: openat(dfd, \"f\") %s; fstatat(dfd, \"f\") %s\n", when, ores, res(r));
}

static void dirpath(void) {
	mkdir("d1", 0755);
	mkdir("d1/sub", 0755);
	put("d1/sub/f", "old");
	int dfd = open("d1/sub", O_RDONLY | O_DIRECTORY);
	if (dfd < 0) {
		printf("4. open(\"d1/sub\", O_RDONLY|O_DIRECTORY): %s\n", res(-1));
	} else {
		through(dfd, "dfd = open(\"d1/sub\", O_RDONLY|O_DIRECTORY), nothing renamed");
		int r = rename("d1", "d2");
		printf("4. rename(\"d1\", \"d2\") with dfd open on d1/sub: %s\n", res(r));
		through(dfd, "after d1 was renamed to d2");
		r = rename("d2", "d1");
		printf("4. rename(\"d2\", \"d1\") back: %s\n", res(r));
		through(dfd, "after d2 was renamed back to d1");
		r = rename("d1", "d2");
		mkdir("d1", 0755);
		mkdir("d1/sub", 0755);
		put("d1/sub/f", "new");
		printf("4. rename(\"d1\", \"d2\") again (%s), then a new d1/sub/f containing \"new\" (d2/sub/f still holds \"old\")\n",
		       res(r));
		through(dfd, "after that");
		close(dfd);
	}
	const char *paths[] = {"d1/sub/f", "d1/sub", "d1", "d2/sub/f", "d2/sub", "d2"};
	for (int i = 0; i < 6; i++)
		rm(paths[i]);
}

static void renamelink(int at) {
	mkdir("rdir", 0755);
	mkdir("rother", 0755);
	symlink("rother", "rlink");
	struct stat st, sd, so;
	stat("rdir", &sd);
	stat("rother", &so);
	int r = at ? renameat(AT_FDCWD, "rdir/", AT_FDCWD, "rlink") : rename("rdir/", "rlink");
	const char *what = lstat("rlink", &st) < 0 ? "missing" : S_ISLNK(st.st_mode) ? "a symbolic link" :
	                   S_ISDIR(st.st_mode) ? "a directory" : "other";
	const char *oth = stat("rother", &st) < 0 ? "is gone" : st.st_ino == sd.st_ino ? "is the former rdir (same inode)" :
	                  st.st_ino == so.st_ino ? "is unchanged (same inode)" : "is a different inode";
	printf("5. %s with rlink -> rother (an empty directory): %s; afterwards rlink is %s, rdir %s, rother %s, rother/rdir %s\n",
	       at ? "renameat(AT_FDCWD, \"rdir/\", AT_FDCWD, \"rlink\")" : "rename(\"rdir/\", \"rlink\")", res(r), what,
	       access("rdir", F_OK) == 0 ? "exists" : "is gone", oth,
	       access("rother/rdir", F_OK) == 0 ? "exists" : "does not exist");
	rm("rother/rdir");
	rm("rlink");
	rm("rdir");
	rm("rother");
}

static void deep(void) {
	errno = 0;
	long pm = pathconf(".", _PC_PATH_MAX);
	int e1 = errno;
	errno = 0;
	long nm = pathconf(".", _PC_NAME_MAX);
	int e2 = errno;
	printf("6. pathconf(\".\", _PC_PATH_MAX) %ld%s%s, pathconf(\".\", _PC_NAME_MAX) %ld%s%s; PATH_MAX in <limits.h> %d\n",
	       pm, pm < 0 && e1 ? " " : "", pm < 0 && e1 ? ename(e1) : "", nm, nm < 0 && e2 ? " " : "",
	       nm < 0 && e2 ? ename(e2) : "", PATH_MAX);

	char start[PATH_MAX + 1], cwd[4 * PATH_MAX];
	if (!getcwd(start, sizeof start)) {
		printf("6. getcwd at the start: %s\n", res(-1));
		return;
	}
	char name[201];
	memset(name, 'n', 200);
	name[200] = 0;
	int depth = 0, e = 0;
	const char *failed = NULL;
	for (;;) {
		if (mkdir(name, 0755) < 0) {
			e = errno;
			failed = "mkdir";
			break;
		}
		if (chdir(name) < 0) {
			e = errno;
			failed = "chdir";
			rmdir(name);
			break;
		}
		depth++;
		if (depth > 50) {
			failed = NULL;
			break;
		}
	}
	const char *c = getcwd(cwd, sizeof cwd);
	int ce = errno;
	char cbuf[96];
	if (c)
		snprintf(cbuf, sizeof cbuf, "%zu characters", strlen(cwd));
	else
		snprintf(cbuf, sizeof cbuf, "failed, %s (%s)", ename(ce), strerror(ce));
	if (failed)
		printf("6. nested relative mkdir+chdir of 200-character names: depth %d reached (start directory %zu characters), then %s failed with %s (%s); getcwd there %s\n",
		       depth, strlen(start), failed, ename(e), strerror(e), cbuf);
	else
		printf("6. nested relative mkdir+chdir of 200-character names: stopped at depth %d without a failure; getcwd there %s\n",
		       depth, cbuf);
	if (failed && strcmp(failed, "mkdir") == 0) {
		/* Longest name mkdir accepts at this depth. */
		int lo = 0, hi = 200;
		while (lo < hi) {
			int mid = (lo + hi + 1) / 2;
			char n2[201];
			memset(n2, 'm', mid);
			n2[mid] = 0;
			if (mkdir(n2, 0755) == 0) {
				rmdir(n2);
				lo = mid;
			} else {
				hi = mid - 1;
			}
		}
		int le = 0;
		{
			char n2[202];
			memset(n2, 'm', lo + 1);
			n2[lo + 1] = 0;
			if (mkdir(n2, 0755) < 0)
				le = errno;
			else
				rmdir(n2);
		}
		printf("6. at that depth the longest name mkdir accepts is %d characters (getcwd length + 1 + name = %zu); one more fails with %s\n",
		       lo, c ? strlen(cwd) + 1 + lo : 0, le ? ename(le) : "no error");
	}
	for (; depth > 0; depth--) {
		if (chdir("..") < 0 || rmdir(name) < 0) {
			printf("6. cleanup failed at depth %d: %s\n", depth, res(-1));
			break;
		}
	}
	if (!getcwd(cwd, sizeof cwd) || strcmp(cwd, start) != 0)
		printf("6. cleanup did not return to the start directory\n");
}

static void unlinkdir(void) {
	mkdir("udir", 0755);
	int r = unlink("udir");
	printf("7. unlink(\"udir\") on an empty directory: %s\n", res(r));
	mkdir("udir", 0755);
	r = unlinkat(AT_FDCWD, "udir", 0);
	printf("7. unlinkat(AT_FDCWD, \"udir\", 0) on an empty directory: %s\n", res(r));
	rmdir("udir");
}

int main(void) {
	mapfixed();
	nofile();
	stamps();
	dirpath();
	renamelink(0);
	renamelink(1);
	deep();
	unlinkdir();
	return 0;
}
