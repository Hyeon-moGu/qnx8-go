/* Facts about which directory descriptors QNX lets a program fsync and
 * fdatasync. Go code commonly syncs a directory after creating or
 * renaming a file in it, with os.Open(dir) and then Sync. The port opens
 * directories with O_DIRECTORY so that the *at() calls accept them
 * (dirfd.c). For each directory below, the program prints one line per
 * kind of descriptor. The line shows the open flags that fcntl(F_GETFL)
 * reports, with or without O_DIRECTORY. It also shows the result of fsync
 * and of fdatasync, with errno for a failure. The directories:
 *  1. a scratch directory created in the current directory (/data, qnx6),
 *     after a file was created in it
 *  2. /dev/shmem, which holds shared memory objects and is served by
 *     procnto
 *  3. a scratch directory created in the real path of /tmp
 *  4. /, the image file system, which is read-only
 * Kinds of descriptor:
 *  a. open(dir, O_RDONLY)
 *  b. open(dir, O_RDONLY|O_DIRECTORY)
 *  c. O_SEARCH, if <fcntl.h> defines it
 *  d. openat(a, ".", O_RDONLY)
 *  e. openat(b, ".", O_RDONLY)
 *  f. dirfd(opendir(dir))
 * User space cannot observe whether a successful fsync of a directory has
 * made the entries created in it durable. The program claims nothing
 * about that. */
#include <dirent.h>
#include <errno.h>
#include <fcntl.h>
#include <limits.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/statvfs.h>
#include <unistd.h>

#define E(x) {x, #x}
static const struct {
	int e;
	const char *name;
} errs[] = {E(EPERM), E(ENOENT), E(EIO), E(EBADF), E(EAGAIN), E(EACCES), E(EBUSY), E(ENOTDIR),
	    E(EISDIR), E(EINVAL), E(EROFS), E(ENOSYS), E(EOPNOTSUPP), E(ENOTSUP), E(EINTR)};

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

/* show prints one line for descriptor fd, or for the failure to get it. */
static void show(const char *step, const char *dir, const char *kind, int fd, int openerr) {
	if (fd < 0) {
		printf("%s %s, %s: no descriptor, %s\n", step, dir, kind, ename(openerr));
		return;
	}
	int fl = fcntl(fd, F_GETFL);
	int a = fsync(fd), ea = a ? errno : 0;
	int b = fdatasync(fd), eb = b ? errno : 0;
	printf("%s %s, %s: F_GETFL 0x%x (%s); fsync %s; fdatasync %s\n", step, dir, kind, fl,
	       (fl & O_DIRECTORY) ? "O_DIRECTORY" : "no O_DIRECTORY", a ? ename(ea) : "ok", b ? ename(eb) : "ok");
}

static void check(const char *n, const char *dir) {
	char step[8];
	struct statvfs sv;
	const char *fs = statvfs(dir, &sv) == 0 ? sv.f_basetype : "?";
	char where[PATH_MAX + 32];
	snprintf(where, sizeof where, "%s (%s)", dir, fs);

	snprintf(step, sizeof step, "%sa.", n);
	int a = open(dir, O_RDONLY | O_CLOEXEC), ea = errno;
	show(step, where, "open(O_RDONLY)", a, ea);

	snprintf(step, sizeof step, "%sb.", n);
	int b = open(dir, O_RDONLY | O_DIRECTORY | O_CLOEXEC), eb = errno;
	show(step, where, "open(O_RDONLY|O_DIRECTORY)", b, eb);

	snprintf(step, sizeof step, "%sc.", n);
#ifdef O_SEARCH
	int c = open(dir, O_SEARCH | O_CLOEXEC), ec = errno;
	show(step, where, "open(O_SEARCH)", c, ec);
	if (c >= 0)
		close(c);
#else
	printf("%s %s, O_SEARCH: not defined in <fcntl.h>\n", step, where);
#endif

	snprintf(step, sizeof step, "%sd.", n);
	int d = a < 0 ? -1 : openat(a, ".", O_RDONLY | O_CLOEXEC), ed = a < 0 ? EBADF : errno;
	show(step, where, "openat(descriptor a, \".\", O_RDONLY)", d, ed);

	snprintf(step, sizeof step, "%se.", n);
	int e = b < 0 ? -1 : openat(b, ".", O_RDONLY | O_CLOEXEC), ee = b < 0 ? EBADF : errno;
	show(step, where, "openat(descriptor b, \".\", O_RDONLY)", e, ee);

	snprintf(step, sizeof step, "%sf.", n);
	DIR *dp = opendir(dir);
	int ef = errno;
	show(step, where, "dirfd(opendir())", dp ? dirfd(dp) : -1, ef);
	if (dp)
		closedir(dp);

	if (a >= 0)
		close(a);
	if (b >= 0)
		close(b);
	if (d >= 0)
		close(d);
	if (e >= 0)
		close(e);
}

int main(void) {
	char cwd[PATH_MAX], d1[PATH_MAX + 16], f1[PATH_MAX + 32];
	if (!getcwd(cwd, sizeof cwd))
		return 1;
	snprintf(d1, sizeof d1, "%s/dirsync.d", cwd);
	if (mkdir(d1, 0755) < 0)
		return 1;
	snprintf(f1, sizeof f1, "%s/f", d1);
	int fd = open(f1, O_RDWR | O_CREAT | O_TRUNC, 0644);
	if (fd >= 0)
		close(fd);
	check("1", d1);
	unlink(f1);
	rmdir(d1);

	check("2", "/dev/shmem");

	char tmp[PATH_MAX], d3[PATH_MAX + 32];
	if (realpath("/tmp", tmp)) {
		snprintf(d3, sizeof d3, "%s/dirsyncXXXXXX", tmp);
		if (mkdtemp(d3)) {
			check("3", d3);
			rmdir(d3);
		} else
			printf("3. mkdtemp in %s: %s\n", tmp, ename(errno));
	} else
		printf("3. realpath(\"/tmp\"): %s\n", ename(errno));

	check("4", "/");
	return 0;
}
