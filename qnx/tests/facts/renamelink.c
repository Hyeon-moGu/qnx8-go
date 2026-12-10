/* Facts about what rename and renameat do with a source directory spelled
 * "dir", "dir/" or "link-to-dir/". The program tries each kind of target,
 * symbolic links in particular.
 *
 * Go's os.Rename passes both names to rename unchanged. os.Root.Rename
 * resolves the source itself. It strips the trailing slash and follows a
 * symbolic link there. It then checks source and target with
 * fstatat(AT_SYMLINK_NOFOLLOW) and calls renameat on a descriptor of the
 * parent directory without any trailing slash. TestRootMultiRename in
 * package os expects two things:
 *   - a directory renamed onto an existing target fails
 *   - the two functions agree
 * Every case starts from a fresh set of files in the current directory
 * and removes them again.
 *
 * Calls:
 *   rename        rename(src, dst)
 *   renameat-cwd  renameat(AT_FDCWD, src, AT_FDCWD, dst)
 *   renameat-dfd  renameat(dfd, src, dfd, dst), where dfd is
 *                 open(absolute path of the current directory,
 *                 O_RDONLY|O_CLOEXEC|O_DIRECTORY). The syscall.Open of
 *                 the port adds O_DIRECTORY for a directory. QNX rejects
 *                 a directory descriptor opened without it in the *at()
 *                 calls with ENOTDIR.
 *   os.Rename     the steps of os.Rename in Go:
 *                   1. lstat(dst), EEXIST if it is a directory
 *                   2. otherwise rename(src, dst)
 *   Root.Rename   the steps of os.Root.Rename in Go:
 *                   1. if src ends in "/", strip it
 *                   2. fstatat(dfd, src, AT_SYMLINK_NOFOLLOW). If that is
 *                      a symbolic link, readlinkat and fstatat its
 *                      contents instead.
 *                   3. ENOTDIR unless it is a directory
 *                   4. fstatat(dfd, dst, AT_SYMLINK_NOFOLLOW), EEXIST if
 *                      it is a directory
 *                   5. renameat(dfd, src, dfd, dst)
 *
 * Names:
 *   rl_src  the source directory
 *   rl_sl   a symbolic link to rl_src
 *   rl_dst  the target
 *   rl_ref  what rl_dst points to when it is a symbolic link
 * After each call the line shows rl_src, rl_dst and rl_ref as lstat sees
 * them. "(former rl_src)" means the inode the source directory had. */
#include <dirent.h>
#include <errno.h>
#include <fcntl.h>
#include <limits.h>
#include <stdio.h>
#include <string.h>
#include <sys/stat.h>
#include <unistd.h>

#define E(x) {x, #x}
static const struct {
	int e;
	const char *name;
} errs[] = {E(EPERM), E(ENOENT), E(EBADF), E(EACCES), E(EBUSY), E(EEXIST), E(EXDEV), E(ENOTDIR),
	    E(EISDIR), E(EINVAL), E(ENOSPC), E(EROFS), E(ENOTSUP), E(ENAMETOOLONG), E(ENOSYS),
	    E(ELOOP), E(ENOTEMPTY), E(EOPNOTSUPP)};

static const char *ename(int e) {
	static char buf[32];
	for (size_t i = 0; i < sizeof errs / sizeof errs[0]; i++)
		if (errs[i].e == e)
			return errs[i].name;
	snprintf(buf, sizeof buf, "errno %d", e);
	return buf;
}

static void put(const char *path) {
	int fd = open(path, O_CREAT | O_TRUNC | O_WRONLY, 0644);
	if (fd >= 0)
		close(fd);
}

/* Remove path and everything below it, without following symbolic links. */
static void rmtree(const char *path) {
	struct stat st;
	if (lstat(path, &st) < 0)
		return;
	if (!S_ISDIR(st.st_mode)) {
		unlink(path);
		return;
	}
	DIR *d = opendir(path);
	if (d) {
		struct dirent *de;
		while ((de = readdir(d)) != NULL) {
			if (strcmp(de->d_name, ".") == 0 || strcmp(de->d_name, "..") == 0)
				continue;
			char sub[PATH_MAX];
			snprintf(sub, sizeof sub, "%s/%s", path, de->d_name);
			rmtree(sub);
		}
		closedir(d);
	}
	rmdir(path);
}

enum { ABSENT, FILE_, EMPTYDIR, FULLDIR, LFILE, LEMPTYDIR, LFULLDIR, LDANGLING, NTARGET };
static const char *tname[NTARGET] = {
	"absent", "file", "empty dir", "non-empty dir", "link to file", "link to empty dir",
	"link to non-empty dir", "dangling link"};

static ino_t srcino;

static void setup(int kind, int link) {
	mkdir("rl_src", 0755);
	if (link)
		symlink("rl_src", "rl_sl");
	struct stat st;
	srcino = stat("rl_src", &st) == 0 ? st.st_ino : 0;
	switch (kind) {
	case ABSENT:
		break;
	case FILE_:
		put("rl_dst");
		break;
	case EMPTYDIR:
		mkdir("rl_dst", 0755);
		break;
	case FULLDIR:
		mkdir("rl_dst", 0755);
		put("rl_dst/f");
		break;
	case LFILE:
		put("rl_ref");
		symlink("rl_ref", "rl_dst");
		break;
	case LEMPTYDIR:
		mkdir("rl_ref", 0755);
		symlink("rl_ref", "rl_dst");
		break;
	case LFULLDIR:
		mkdir("rl_ref", 0755);
		put("rl_ref/f");
		symlink("rl_ref", "rl_dst");
		break;
	case LDANGLING:
		symlink("rl_ref", "rl_dst");
		break;
	}
}

static void cleanup(void) {
	rmtree("rl_sl");
	rmtree("rl_src");
	rmtree("rl_dst");
	rmtree("rl_ref");
}

/* describe writes to buf what lstat sees at path. Examples are "missing",
 * "file", "dir", "dir (former rl_src)" and "link -> X". */
static void describe(const char *path, char *buf, size_t n) {
	struct stat st;
	if (lstat(path, &st) < 0) {
		snprintf(buf, n, "missing");
		return;
	}
	if (S_ISLNK(st.st_mode)) {
		char l[PATH_MAX];
		ssize_t k = readlink(path, l, sizeof l - 1);
		l[k > 0 ? k : 0] = 0;
		snprintf(buf, n, "link -> %s", l);
		return;
	}
	const char *kind = S_ISDIR(st.st_mode) ? "dir" : S_ISREG(st.st_mode) ? "file" : "other";
	const char *former = st.st_ino == srcino ? " (former rl_src)" : "";
	char extra[64] = "";
	if (S_ISDIR(st.st_mode)) {
		char sub[PATH_MAX];
		snprintf(sub, sizeof sub, "%s/f", path);
		if (lstat(sub, &st) == 0)
			snprintf(extra, sizeof extra, " containing f");
		snprintf(sub, sizeof sub, "%s/rl_src", path);
		if (lstat(sub, &st) == 0)
			snprintf(extra, sizeof extra, " containing rl_src");
	}
	snprintf(buf, n, "%s%s%s", kind, former, extra);
}

enum { RENAME, RENAMEAT_CWD, RENAMEAT_DFD, OS_RENAME, ROOT_RENAME, NCALL };
static const char *cname[NCALL] = {"rename", "renameat-cwd", "renameat-dfd", "os.Rename", "Root.Rename"};

static int call(int c, int dfd, const char *src, const char *dst) {
	struct stat st;
	char s[64];
	size_t len;
	switch (c) {
	case RENAME:
		return rename(src, dst);
	case RENAMEAT_CWD:
		return renameat(AT_FDCWD, src, AT_FDCWD, dst);
	case RENAMEAT_DFD:
		return renameat(dfd, src, dfd, dst);
	case OS_RENAME:
		if (lstat(dst, &st) == 0 && S_ISDIR(st.st_mode)) {
			errno = EEXIST;
			return -1;
		}
		return rename(src, dst);
	case ROOT_RENAME:
		snprintf(s, sizeof s, "%s", src);
		len = strlen(s);
		if (len > 0 && s[len - 1] == '/') {
			s[len - 1] = 0;
			if (fstatat(dfd, s, &st, AT_SYMLINK_NOFOLLOW) < 0)
				return -1;
			if (S_ISLNK(st.st_mode)) {
				char l[64];
				ssize_t k = readlinkat(dfd, s, l, sizeof l - 1);
				if (k < 0)
					return -1;
				l[k] = 0;
				snprintf(s, sizeof s, "%s", l);
				if (fstatat(dfd, s, &st, AT_SYMLINK_NOFOLLOW) < 0)
					return -1;
			}
			if (!S_ISDIR(st.st_mode)) {
				errno = ENOTDIR;
				return -1;
			}
		}
		if (fstatat(dfd, dst, &st, AT_SYMLINK_NOFOLLOW) == 0 && S_ISDIR(st.st_mode)) {
			errno = EEXIST;
			return -1;
		}
		return renameat(dfd, s, dfd, dst);
	}
	return -1;
}

int main(void) {
	char cwd[PATH_MAX];
	if (!getcwd(cwd, sizeof cwd)) {
		printf("getcwd failed, %s (%s)\n", ename(errno), strerror(errno));
		return 1;
	}
	int dfd = open(cwd, O_RDONLY | O_CLOEXEC | O_DIRECTORY);
	if (dfd < 0) {
		printf("open(current directory, O_RDONLY|O_CLOEXEC|O_DIRECTORY) failed, %s (%s)\n", ename(errno),
		       strerror(errno));
		return 1;
	}
	const char *srcs[] = {"rl_src", "rl_src/", "rl_sl/"};
	for (int si = 0; si < 3; si++) {
		int link = si == 2;
		for (int k = 0; k < NTARGET; k++) {
			for (int c = 0; c < NCALL; c++) {
				setup(k, link);
				int r = call(c, dfd, srcs[si], "rl_dst");
				int e = errno;
				char res[64], ls[160] = "", ds[160], ss[160], rs[160];
				if (r == 0)
					snprintf(res, sizeof res, "ok");
				else
					snprintf(res, sizeof res, "%s", ename(e));
				if (link) {
					char b[150];
					describe("rl_sl", b, sizeof b);
					snprintf(ls, sizeof ls, "rl_sl %s, ", b);
				}
				describe("rl_src", ss, sizeof ss);
				describe("rl_dst", ds, sizeof ds);
				describe("rl_ref", rs, sizeof rs);
				printf("src \"%s\", dst %s, %s: %s; after: %srl_src %s, rl_dst %s, rl_ref %s\n", srcs[si],
				       tname[k], cname[c], res, ls, ss, ds, rs);
				cleanup();
			}
		}
	}
	close(dfd);
	return 0;
}
