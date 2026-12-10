/* Facts about what a directory descriptor reaches after the directory it
 * was opened on is replaced. This case decides whether someone who can
 * change entries inside the root can escape an os.Root. Everything is
 * created in the current directory and removed again.
 *
 * Layout:
 *   - R/sub/f holds "inside"
 *   - out/f holds "outside" (out is not below R)
 *
 *  1. dfd = open("R/sub", O_RDONLY|O_DIRECTORY). R/sub is renamed away and
 *     replaced by a symbolic link to ../out. The step shows which file
 *     openat(dfd, "f", O_RDONLY|O_NOFOLLOW) opens.
 *  2. a new real directory R/sub with a separate f replaces the link. The
 *     step repeats the same openat.
 *  3. fstat(dfd) at each stage. The step compares device and inode with
 *     the original directory, out and the new directory.
 * fsfacts.c step 4 shows the same path-based resolution with renames of
 * the parent. */
#include <errno.h>
#include <fcntl.h>
#include <stdio.h>
#include <string.h>
#include <sys/stat.h>
#include <unistd.h>

#define E(x) {x, #x}
static const struct {
	int e;
	const char *name;
} errs[] = {E(EPERM), E(ENOENT), E(EBADF), E(EACCES), E(EEXIST), E(ENOTDIR), E(EISDIR),
	    E(EINVAL), E(ELOOP), E(ENOSYS), E(ENOTEMPTY)};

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

static struct stat orig, outd, newd;

/* Name the directory st is, among the three known ones. */
static const char *which(const struct stat *st) {
	if (st->st_dev == orig.st_dev && st->st_ino == orig.st_ino)
		return "the original R/sub";
	if (st->st_dev == outd.st_dev && st->st_ino == outd.st_ino)
		return "out (outside R)";
	if (newd.st_ino != 0 && st->st_dev == newd.st_dev && st->st_ino == newd.st_ino)
		return "the new R/sub";
	return "none of them";
}

static void fst(int step, int dfd, const char *when) {
	struct stat st;
	if (fstat(dfd, &st) < 0) {
		printf("%d. fstat(dfd) %s: %s\n", step, when, res(-1));
		return;
	}
	printf("%d. fstat(dfd) %s: dev %lu ino %lu, which is %s\n", step, when,
	       (unsigned long)st.st_dev, (unsigned long)st.st_ino, which(&st));
}

static void through(int step, int dfd, const char *when) {
	char buf[16] = "";
	int fd = openat(dfd, "f", O_RDONLY | O_NOFOLLOW);
	if (fd < 0) {
		printf("%d. %s: openat(dfd, \"f\", O_RDONLY|O_NOFOLLOW) %s\n", step, when, res(-1));
		return;
	}
	int n = read(fd, buf, sizeof buf - 1);
	buf[n > 0 ? n : 0] = 0;
	close(fd);
	printf("%d. %s: openat(dfd, \"f\", O_RDONLY|O_NOFOLLOW) ok, read \"%s\"\n", step, when, buf);
}

int main(void) {
	mkdir("R", 0755);
	mkdir("R/sub", 0755);
	put("R/sub/f", "inside");
	mkdir("out", 0755);
	put("out/f", "outside");
	stat("R/sub", &orig);
	stat("out", &outd);
	printf("0. R/sub: dev %lu ino %lu; out: dev %lu ino %lu\n", (unsigned long)orig.st_dev,
	       (unsigned long)orig.st_ino, (unsigned long)outd.st_dev, (unsigned long)outd.st_ino);

	int dfd = open("R/sub", O_RDONLY | O_DIRECTORY);
	if (dfd < 0) {
		printf("1. open(\"R/sub\", O_RDONLY|O_DIRECTORY): %s\n", res(-1));
		goto clean;
	}
	through(1, dfd, "dfd = open(\"R/sub\", O_RDONLY|O_DIRECTORY), nothing replaced");
	fst(3, dfd, "before any replacement");

	int r1 = rename("R/sub", "R/sub.old");
	int r2 = symlink("../out", "R/sub");
	printf("1. rename(\"R/sub\", \"R/sub.old\") %s; symlink(\"../out\", \"R/sub\") %s\n", res(r1),
	       res(r2));
	through(1, dfd, "R/sub is a symbolic link to ../out");
	fst(3, dfd, "while R/sub is a symbolic link to ../out");

	int r3 = unlink("R/sub");
	int r4 = mkdir("R/sub", 0755);
	put("R/sub/f", "new");
	stat("R/sub", &newd);
	printf("2. unlink(\"R/sub\") %s; mkdir(\"R/sub\") %s (dev %lu ino %lu) with f containing \"new\"\n",
	       res(r3), res(r4), (unsigned long)newd.st_dev, (unsigned long)newd.st_ino);
	through(2, dfd, "R/sub is a new directory");
	fst(3, dfd, "while R/sub is a new directory");
	close(dfd);

clean:;
	const char *paths[] = {"R/sub/f", "R/sub", "R/sub.old/f", "R/sub.old", "R", "out/f", "out"};
	for (size_t i = 0; i < sizeof paths / sizeof paths[0]; i++)
		rm(paths[i]);
	return 0;
}
