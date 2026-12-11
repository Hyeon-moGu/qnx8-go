/* Facts: the credentials of a child started with posix_spawn and
 * posix_spawnattr_setcred (POSIX_SPAWN_SETCRED, a QNX extension).
 *  - The child has the given user and group ID as its real and effective
 *    IDs, and it cannot get the IDs of the parent back with seteuid or
 *    setegid (1.1).
 *  - The child keeps the supplementary groups of the parent (1.1). A
 *    child of fork keeps them too unless it calls setgroups (2.1, 2.2).
 *    No spawn attribute sets or clears them.
 *  - A process that is not root may ask for its own IDs (3.1). Another
 *    group ID makes posix_spawn fail with EPERM (3.2).
 *
 * So posix_spawn with setcred gives what fork, setgid and setuid give
 * without setgroups. It cannot give a child the list of groups that
 * syscall.Credential names, or an empty list.
 *
 * The program runs as root. It sets its supplementary groups to 5 and 6
 * and starts itself with the argument "child" in each way. The child
 * prints its IDs and groups and tries seteuid(0) and setegid(0). The
 * steps of 3 run in a forked process that has dropped to uid and gid
 * 1000. Output lines start with the number of the step. The program
 * exits 1 when an observation differs from the facts. */
#include <errno.h>
#include <grp.h>
#include <spawn.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/wait.h>
#include <unistd.h>

#define UID 1000
#define GID 1001

extern char **environ;

static int failed;
static const char *self;

static void child(void)
{
	gid_t g[32];
	int n = getgroups(32, g);
	printf("uid %d euid %d gid %d egid %d groups", (int)getuid(), (int)geteuid(), (int)getgid(), (int)getegid());
	for (int i = 0; i < n; i++)
		printf(" %d", (int)g[i]);
	if (n == 0)
		printf(" none");
	/* A saved set-user-ID of 0 would let the child become root again. */
	printf(", seteuid(0) %s", seteuid(0) == 0 ? "ok" : strerror(errno));
	printf(", setegid(0) %s\n", setegid(0) == 0 ? "ok" : strerror(errno));
}

/* report prints the line that the child wrote to the pipe and compares
 * it with want. */
static void report(const char *step, int rfd, pid_t pid, const char *want)
{
	char buf[256];
	ssize_t n = read(rfd, buf, sizeof buf - 1);
	close(rfd);
	waitpid(pid, 0, 0);
	if (n < 0)
		n = 0;
	buf[n] = 0;
	if (n > 0 && buf[n - 1] == '\n')
		buf[n - 1] = 0;
	printf("%s: %s\n", step, buf);
	if (strcmp(buf, want) != 0) {
		printf("%s: FAIL, want: %s\n", step, want);
		failed = 1;
	}
}

/* start starts the child with setcred(uid, gid) and its standard output
 * on wfd. It returns the error number of posix_spawn. */
static int start(uid_t uid, gid_t gid, int wfd, pid_t *pid)
{
	posix_spawnattr_t a;
	posix_spawn_file_actions_t fa;
	char *av[] = {(char *)self, "child", 0};
	int rc;

	posix_spawnattr_init(&a);
	posix_spawn_file_actions_init(&fa);
	if ((rc = posix_spawnattr_setcred(&a, uid, gid)) != 0 ||
	    (rc = posix_spawnattr_setxflags(&a, POSIX_SPAWN_SETCRED)) != 0 ||
	    (rc = posix_spawn_file_actions_adddup2(&fa, wfd, 1)) != 0) {
		printf("spawn attributes: %s\n", strerror(rc));
		exit(1);
	}
	rc = posix_spawn(pid, self, &fa, &a, av, environ);
	posix_spawn_file_actions_destroy(&fa);
	posix_spawnattr_destroy(&a);
	return rc;
}

/* forked starts the child with fork, setgid and setuid, after
 * setgroups(0, 0) if clear is set. */
static pid_t forked(int clear, int wfd)
{
	pid_t pid = fork();
	if (pid != 0)
		return pid;
	if ((clear && setgroups(0, 0) != 0) || setgid(GID) != 0 || setuid(UID) != 0) {
		printf("fork child: %s\n", strerror(errno));
		_exit(1);
	}
	dup2(wfd, 1);
	execl(self, self, "child", (char *)0);
	_exit(127);
}

/* unprivileged runs the steps of 3 as uid and gid 1000. */
static void unprivileged(void)
{
	int p[2], rc;
	pid_t pid;

	if (setgroups(0, 0) != 0 || setgid(UID) != 0 || setuid(UID) != 0) {
		printf("3: cannot drop to uid %d: %s\n", UID, strerror(errno));
		exit(1);
	}
	pipe(p);
	rc = start(UID, UID, p[1], &pid);
	close(p[1]);
	if (rc != 0) {
		printf("3.1: FAIL, posix_spawn with its own IDs: %s\n", strerror(rc));
		failed = 1;
	} else {
		report("3.1 as uid 1000, setcred(1000, 1000)", p[0], pid,
		       "uid 1000 euid 1000 gid 1000 egid 1000 groups none, seteuid(0) Operation not permitted, setegid(0) Operation not permitted");
	}
	pipe(p);
	rc = start(UID, GID, p[1], &pid);
	printf("3.2 as uid 1000, setcred(1000, 1001): posix_spawn: %s\n", rc == 0 ? "ok" : strerror(rc));
	if (rc != EPERM) {
		printf("3.2: FAIL, want EPERM\n");
		failed = 1;
	}
	exit(failed);
}

int main(int argc, char **argv)
{
	gid_t mine[2] = {5, 6};
	int p[2], rc, st;
	pid_t pid;

	self = argv[0];
	if (argc > 1) {
		child();
		return 0;
	}
	if (getuid() != 0) {
		printf("this program must run as root\n");
		return 1;
	}
	if (setgroups(2, mine) != 0) {
		printf("setgroups: %s\n", strerror(errno));
		return 1;
	}

	pipe(p);
	rc = start(UID, GID, p[1], &pid);
	close(p[1]);
	if (rc != 0) {
		printf("1.1: FAIL, posix_spawn: %s\n", strerror(rc));
		return 1;
	}
	report("1.1 posix_spawn with setcred(1000, 1001)", p[0], pid,
	       "uid 1000 euid 1000 gid 1001 egid 1001 groups 5 6, seteuid(0) Operation not permitted, setegid(0) Operation not permitted");

	pipe(p);
	pid = forked(0, p[1]);
	close(p[1]);
	report("2.1 fork, setgid, setuid", p[0], pid,
	       "uid 1000 euid 1000 gid 1001 egid 1001 groups 5 6, seteuid(0) Operation not permitted, setegid(0) Operation not permitted");

	pipe(p);
	pid = forked(1, p[1]);
	close(p[1]);
	report("2.2 fork, setgroups(0), setgid, setuid", p[0], pid,
	       "uid 1000 euid 1000 gid 1001 egid 1001 groups none, seteuid(0) Operation not permitted, setegid(0) Operation not permitted");

	fflush(stdout);
	pid = fork();
	if (pid == 0)
		unprivileged();
	waitpid(pid, &st, 0);
	if (!WIFEXITED(st) || WEXITSTATUS(st) != 0)
		failed = 1;

	printf("facts that do not hold: %d\n", failed);
	return failed;
}
