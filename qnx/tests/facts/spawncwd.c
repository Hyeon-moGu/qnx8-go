/* Facts: a working directory for posix_spawn, and file actions.
 *  - A process that is not root can chdir into a directory of mode 0111
 *    (1.1). It cannot get a descriptor of that directory that fchdir or
 *    posix_spawnattr_setcwd_np accepts.
 *  - open with O_RDONLY|O_DIRECTORY fails with EACCES (1.2).
 *  - O_EXEC|O_DIRECTORY fails with EISDIR on any directory, even one of
 *    mode 0755 (1.3, 1.6).
 *  - O_EXEC alone opens the directory, and fstat reports a directory
 *    (1.4). But fchdir on that descriptor fails with ENOTDIR (1.7).
 *    posix_spawn with it as the working directory also fails with
 *    ENOTDIR (2.1). It fails the same way with a descriptor of a regular
 *    file (2.3).
 *  - posix_spawn takes the working directory from the descriptor before
 *    the file actions run. The child starts in r when a file action
 *    closes the descriptor or puts another file on its number (3.1 to
 *    3.3).
 *  - posix_spawn_file_actions_adddup2(N, N) does not clear FD_CLOEXEC.
 *    posix_spawn succeeds and N is closed in the child, as it is without
 *    the action (4.1, 4.2).
 *
 * The program runs as root. It makes a scratch directory in the current
 * directory with a directory x of mode 0111, a directory r of mode 0755
 * and a regular file f. Root passes every permission check, so a forked
 * process drops to uid and gid 1000 and runs the steps:
 *  1. chdir and open on x: chdir, open with O_RDONLY|O_DIRECTORY, with
 *     O_EXEC|O_DIRECTORY and with O_EXEC alone. O_EXEC is in the SDP's
 *     fcntl.h and O_SEARCH is not. An open of r with O_RDONLY|O_DIRECTORY
 *     is the control.
 *  2. posix_spawn with POSIX_SPAWN_SETCWD and posix_spawnattr_setcwd_np.
 *     The working directory descriptor comes from the O_EXEC|O_DIRECTORY
 *     open of x, from the open of r or from an open of f. A last case has
 *     no SETCWD at all.
 *  3. the order of the working directory and the file actions. The
 *     descriptor of r is passed to posix_spawnattr_setcwd_np. A file
 *     action then closes that descriptor number with addclose, or puts f
 *     or /dev/null on it with adddup2.
 *  4. posix_spawn_file_actions_adddup2(N, N) on a descriptor N that has
 *     FD_CLOEXEC. Two controls run without a file action, with and
 *     without FD_CLOEXEC on N.
 * The started process is this program with the argument "child". It
 * reports its working directory by getcwd and by the inode of ".". It
 * also reports the state of the descriptors named on its command line.
 * Output lines start with the number of the step. The program exits 1
 * when an observation differs from the facts. */
#include <errno.h>
#include <fcntl.h>
#include <grp.h>
#include <limits.h>
#include <spawn.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <sys/wait.h>
#include <unistd.h>

#define UID 1000

extern char **environ;

static char self[PATH_MAX], base[PATH_MAX], xdir[PATH_MAX + 8], rdir[PATH_MAX + 8], file[PATH_MAX + 8];
static ino_t xino, rino, baseino;
static int bad;

static const char *errname(int e) {
	static char b[32];
	switch (e) {
	case 0: return "ok";
	case EACCES: return "EACCES";
	case EBADF: return "EBADF";
	case EINVAL: return "EINVAL";
	case ENOENT: return "ENOENT";
	case ENOTDIR: return "ENOTDIR";
	case EPERM: return "EPERM";
	case EISDIR: return "EISDIR";
	case ENOSYS: return "ENOSYS";
	default:
		snprintf(b, sizeof b, "errno %d", e);
		return b;
	}
}

static void check(const char *step, const char *got, const char *want) {
	if (strcmp(got, want) != 0) {
		printf("%s FACT DIFFERS: %s, expected %s\n", step, got, want);
		bad = 1;
	}
}

/* child is the started process. It prints "cwd PATH ino N" and a line
 * for each descriptor number in args. */
static int child(int argc, char **argv) {
	char cwd[PATH_MAX];
	struct stat st;
	int i;
	if (getcwd(cwd, sizeof cwd) != NULL)
		printf("cwd %s", cwd);
	else
		printf("cwd error %s", errname(errno));
	if (stat(".", &st) == 0)
		printf(" ino %llu\n", (unsigned long long)st.st_ino);
	else
		printf(" ino error %s\n", errname(errno));
	for (i = 2; i < argc; i++) {
		int n = atoi(argv[i]), fl = fcntl(n, F_GETFD);
		if (fl == -1) {
			printf("fd %d closed\n", n);
			continue;
		}
		if (fstat(n, &st) != 0)
			st.st_mode = 0;
		printf("fd %d open, FD_CLOEXEC %d, %s\n", n, fl & FD_CLOEXEC ? 1 : 0,
		       S_ISDIR(st.st_mode)   ? "a directory"
		       : S_ISREG(st.st_mode) ? "a regular file"
		       : S_ISCHR(st.st_mode) ? "a character device"
					     : "another kind");
	}
	return 0;
}

/* kind names the type of file that fd refers to. */
static const char *kind(int fd) {
	struct stat st;
	if (fstat(fd, &st) != 0)
		return ", fstat failed";
	return S_ISDIR(st.st_mode) ? ", a directory" : S_ISREG(st.st_mode) ? ", a regular file" : ", another kind";
}

/* openres formats the result of an open or chdir: "ok" or the errno. */
static const char *openres(int r) {
	return r >= 0 ? "ok" : errname(errno);
}

/* start starts this program as "child" with the descriptor numbers in fds
 * and with the file actions fa. When cwdfd is not -1, cwdfd is the
 * working directory descriptor. start returns a summary. The summary is
 * "posix_spawn ERRNO", or "cwd NAME" followed by the fd lines of the
 * child. NAME is x, r or base. */
static const char *start(posix_spawn_file_actions_t *fa, int cwdfd, int nfds, const int *fds) {
	static char sum[1024];
	char line[PATH_MAX + 64], nums[4][16], *args[8];
	posix_spawnattr_t at;
	unsigned long long ino;
	int p[2], e, i, status;
	pid_t pid;
	FILE *f;

	args[0] = self;
	args[1] = "child";
	for (i = 0; i < nfds && i < 4; i++) {
		snprintf(nums[i], sizeof nums[i], "%d", fds[i]);
		args[2 + i] = nums[i];
	}
	args[2 + i] = NULL;
	if (pipe2(p, O_CLOEXEC) != 0) {
		snprintf(sum, sizeof sum, "pipe %s", errname(errno));
		return sum;
	}
	/* A last action puts the pipe on the child's standard output. */
	posix_spawn_file_actions_adddup2(fa, p[1], 1);
	posix_spawnattr_init(&at);
	if (cwdfd != -1) {
		posix_spawnattr_setxflags(&at, POSIX_SPAWN_SETCWD);
		posix_spawnattr_setcwd_np(&at, cwdfd);
	}
	e = posix_spawn(&pid, self, fa, &at, args, environ);
	posix_spawnattr_destroy(&at);
	close(p[1]);
	if (e != 0) {
		close(p[0]);
		snprintf(sum, sizeof sum, "posix_spawn %s", errname(e));
		return sum;
	}
	sum[0] = 0;
	f = fdopen(p[0], "r");
	while (fgets(line, sizeof line, f) != NULL) {
		size_t l = strlen(sum);
		line[strcspn(line, "\n")] = 0;
		if (sscanf(line, "cwd %*s ino %llu", &ino) == 1)
			snprintf(sum + l, sizeof sum - l, "%scwd %.200s", l ? ", " : "",
				 ino == xino ? "x" : ino == rino ? "r" : ino == baseino ? "base" : line);
		else
			snprintf(sum + l, sizeof sum - l, "%s%.200s", l ? ", " : "", line);
	}
	fclose(f);
	waitpid(pid, &status, 0);
	return sum;
}

/* steps runs as uid 1000. */
static void steps(void) {
	posix_spawn_file_actions_t fa;
	int xe, rd, fd, nd, n, fds[2];
	char want[128];
	const char *r;

	r = openres(chdir(xdir));
	chdir(base);
	printf("1.1 chdir(x): %s\n", r);
	check("1.1", r, "ok");
	fd = open(xdir, O_RDONLY | O_DIRECTORY | O_CLOEXEC);
	r = openres(fd);
	printf("1.2 open(x, O_RDONLY|O_DIRECTORY): %s\n", r);
	check("1.2", r, "EACCES");
	if (fd >= 0)
		close(fd);
	fd = open(xdir, O_EXEC | O_DIRECTORY | O_CLOEXEC);
	r = openres(fd);
	printf("1.3 open(x, O_EXEC|O_DIRECTORY): %s\n", r);
	check("1.3", r, "EISDIR");
	if (fd >= 0)
		close(fd);
	xe = open(xdir, O_EXEC | O_CLOEXEC);
	r = openres(xe);
	printf("1.4 open(x, O_EXEC): %s%s\n", r, xe >= 0 ? kind(xe) : "");
	check("1.4", r, "ok");
	rd = open(rdir, O_RDONLY | O_DIRECTORY | O_CLOEXEC);
	r = openres(rd);
	printf("1.5 open(r, O_RDONLY|O_DIRECTORY): %s\n", r);
	check("1.5", r, "ok");
	fd = open(rdir, O_EXEC | O_DIRECTORY | O_CLOEXEC);
	r = openres(fd);
	printf("1.6 open(r, O_EXEC|O_DIRECTORY): %s\n", r);
	check("1.6", r, "EISDIR");
	if (fd >= 0)
		close(fd);
	if (xe >= 0) {
		r = openres(fchdir(xe));
		chdir(base);
		printf("1.7 fchdir(descriptor of x from O_EXEC): %s\n", r);
		check("1.7", r, "ENOTDIR");
	}
	r = openres(fchdir(rd));
	chdir(base);
	printf("1.8 fchdir(descriptor of r from O_RDONLY|O_DIRECTORY): %s\n", r);
	check("1.8", r, "ok");

	if (xe >= 0) {
		posix_spawn_file_actions_init(&fa);
		r = start(&fa, xe, 0, NULL);
		posix_spawn_file_actions_destroy(&fa);
		printf("2.1 setcwd_np(descriptor of x from O_EXEC): %s\n", r);
		check("2.1", r, "posix_spawn ENOTDIR");
	}
	posix_spawn_file_actions_init(&fa);
	r = start(&fa, rd, 0, NULL);
	posix_spawn_file_actions_destroy(&fa);
	printf("2.2 setcwd_np(descriptor of r from O_RDONLY|O_DIRECTORY): %s\n", r);
	check("2.2", r, "cwd r");
	fd = open(file, O_RDONLY | O_CLOEXEC);
	posix_spawn_file_actions_init(&fa);
	r = start(&fa, fd, 0, NULL);
	posix_spawn_file_actions_destroy(&fa);
	printf("2.3 setcwd_np(descriptor of the regular file f): %s\n", r);
	check("2.3", r, "posix_spawn ENOTDIR");
	posix_spawn_file_actions_init(&fa);
	r = start(&fa, -1, 0, NULL);
	posix_spawn_file_actions_destroy(&fa);
	printf("2.4 no POSIX_SPAWN_SETCWD: %s\n", r);
	check("2.4", r, "cwd base");

	fds[0] = rd;
	posix_spawn_file_actions_init(&fa);
	posix_spawn_file_actions_addclose(&fa, rd);
	r = start(&fa, rd, 1, fds);
	posix_spawn_file_actions_destroy(&fa);
	printf("3.1 setcwd_np(descriptor %d of r), addclose(%d): %s\n", rd, rd, r);
	snprintf(want, sizeof want, "cwd r, fd %d closed", rd);
	check("3.1", r, want);
	posix_spawn_file_actions_init(&fa);
	posix_spawn_file_actions_adddup2(&fa, fd, rd);
	r = start(&fa, rd, 1, fds);
	posix_spawn_file_actions_destroy(&fa);
	printf("3.2 setcwd_np(descriptor %d of r), adddup2(%d of f, %d): %s\n", rd, fd, rd, r);
	snprintf(want, sizeof want, "cwd r, fd %d open, FD_CLOEXEC 0, a regular file", rd);
	check("3.2", r, want);
	nd = open("/dev/null", O_RDWR | O_CLOEXEC);
	posix_spawn_file_actions_init(&fa);
	posix_spawn_file_actions_adddup2(&fa, nd, rd);
	r = start(&fa, rd, 1, fds);
	posix_spawn_file_actions_destroy(&fa);
	printf("3.3 setcwd_np(descriptor %d of r), adddup2(%d of /dev/null, %d): %s\n", rd, nd, rd, r);
	snprintf(want, sizeof want, "cwd r, fd %d open, FD_CLOEXEC 0, a character device", rd);
	check("3.3", r, want);

	n = fd;
	fds[0] = n;
	posix_spawn_file_actions_init(&fa);
	posix_spawn_file_actions_adddup2(&fa, n, n);
	r = start(&fa, -1, 1, fds);
	posix_spawn_file_actions_destroy(&fa);
	printf("4.1 descriptor %d with FD_CLOEXEC, adddup2(%d, %d): %s\n", n, n, n, r);
	snprintf(want, sizeof want, "cwd base, fd %d closed", n);
	check("4.1", r, want);
	posix_spawn_file_actions_init(&fa);
	r = start(&fa, -1, 1, fds);
	posix_spawn_file_actions_destroy(&fa);
	printf("4.2 descriptor %d with FD_CLOEXEC, no file action: %s\n", n, r);
	check("4.2", r, want);
	fcntl(n, F_SETFD, 0);
	posix_spawn_file_actions_init(&fa);
	r = start(&fa, -1, 1, fds);
	posix_spawn_file_actions_destroy(&fa);
	printf("4.3 descriptor %d without FD_CLOEXEC, no file action: %s\n", n, r);
	snprintf(want, sizeof want, "cwd base, fd %d open, FD_CLOEXEC 0, a regular file", n);
	check("4.3", r, want);
}

int main(int argc, char **argv) {
	char tmpl[] = "spawncwd.XXXXXX";
	struct stat st;
	int status, fd;
	ssize_t n;
	pid_t pid;

	setvbuf(stdout, NULL, _IOLBF, 0);
	if (argc >= 2 && strcmp(argv[1], "child") == 0)
		return child(argc, argv);

	/* /proc/self/exefile holds the path of the executable. */
	fd = open("/proc/self/exefile", O_RDONLY);
	n = fd >= 0 ? read(fd, base, sizeof base - 1) : -1;
	if (n <= 0 || realpath(base, self) == NULL) {
		printf("cannot find the executable: %s\n", errname(errno));
		return 1;
	}
	close(fd);
	if (getuid() != 0) {
		printf("must run as root\n");
		return 1;
	}
	if (mkdtemp(tmpl) == NULL || realpath(tmpl, base) == NULL) {
		printf("mkdtemp: %s\n", errname(errno));
		return 1;
	}
	snprintf(xdir, sizeof xdir, "%s/x", base);
	snprintf(rdir, sizeof rdir, "%s/r", base);
	snprintf(file, sizeof file, "%s/f", base);
	chmod(base, 0755);
	mkdir(xdir, 0700);
	chmod(xdir, 0111);
	mkdir(rdir, 0755);
	chmod(rdir, 0755);
	fd = open(file, O_WRONLY | O_CREAT | O_TRUNC, 0644);
	close(fd);
	stat(xdir, &st);
	xino = st.st_ino;
	stat(rdir, &st);
	rino = st.st_ino;
	stat(base, &st);
	baseino = st.st_ino;
	if (chdir(base) != 0) {
		printf("chdir: %s\n", errname(errno));
		return 1;
	}
	if (stat(xdir, &st) == 0)
		printf("x has mode %o, owner %d; the steps run as uid %d\n", (unsigned)(st.st_mode & 07777),
		       (int)st.st_uid, UID);

	fflush(stdout);
	pid = fork();
	if (pid == 0) {
		if (setgroups(0, NULL) != 0 || setgid(UID) != 0 || setuid(UID) != 0) {
			printf("dropping root: %s\n", errname(errno));
			_exit(1);
		}
		steps();
		fflush(stdout);
		_exit(bad);
	}
	if (pid < 0 || waitpid(pid, &status, 0) != pid || !WIFEXITED(status) || WEXITSTATUS(status) != 0)
		bad = 1;

	unlink(file);
	rmdir(xdir);
	rmdir(rdir);
	chdir("..");
	rmdir(base);
	printf("%s\n", bad ? "observations differ from the stated facts" : "ok");
	return bad;
}
