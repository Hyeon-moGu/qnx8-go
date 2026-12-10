/* Facts: how a process finds the path of its executable on QNX 8.0.
 *
 * The program prints what /proc/self/exefile and _cmdname() give. It does
 * so as the user that started it and then, in a child, as user 1000.
 * With an argument other than "child" it also starts itself again in
 * three ways and each child prints the same two lines:
 *   - by a relative path with a "." element
 *   - through a symbolic link
 *   - through PATH, by its bare name
 *
 * Usage: exefile
 * Run it as root, from the directory that holds it.
 */
#include <errno.h>
#include <fcntl.h>
#include <limits.h>
#include <spawn.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/process.h>
#include <sys/stat.h>
#include <sys/wait.h>
#include <unistd.h>

extern char **environ;

static void show(const char *who) {
	char buf[PATH_MAX + 1];
	int fd = open("/proc/self/exefile", O_RDONLY);
	if (fd < 0) {
		printf("%s: open(/proc/self/exefile): %s\n", who, strerror(errno));
	} else {
		ssize_t n = read(fd, buf, PATH_MAX);
		if (n < 0)
			n = 0;
		buf[n] = 0;
		printf("%s: /proc/self/exefile holds \"%s\" (%d bytes)\n", who, buf, (int)n);
		close(fd);
	}
	char *p = _cmdname(buf);
	if (p == NULL)
		printf("%s: _cmdname: NULL (%s)\n", who, strerror(errno));
	else
		printf("%s: _cmdname gives \"%s\"\n", who, p);
	fflush(stdout);
}

static void run(const char *label, const char *path, int usepath) {
	char *argv[] = {(char *)path, "child", (char *)label, NULL};
	pid_t pid;
	int r, st;
	if (usepath)
		r = posix_spawnp(&pid, path, NULL, NULL, argv, environ);
	else
		r = posix_spawn(&pid, path, NULL, NULL, argv, environ);
	if (r != 0) {
		printf("%s: posix_spawn(%s): %s\n", label, path, strerror(r));
		return;
	}
	waitpid(pid, &st, 0);
}

int main(int argc, char **argv) {
	struct stat sb;
	char cwd[PATH_MAX], env[PATH_MAX + 16];
	pid_t pid;
	int st;

	if (argc > 2 && strcmp(argv[1], "child") == 0) {
		show(argv[2]);
		return 0;
	}
	if (stat("./exefile", &sb) != 0 || getcwd(cwd, sizeof cwd) == NULL) {
		fprintf(stderr, "run this program from its directory, as ./exefile\n");
		return 2;
	}
	printf("the program is %s/exefile, started as uid %d\n", cwd, (int)getuid());
	fflush(stdout);
	show("1. started as ./exefile");
	run("2. started as ././exefile", "././exefile", 0);
	unlink("exefile-link");
	if (symlink("exefile", "exefile-link") == 0) {
		run("3. started through the symbolic link exefile-link", "./exefile-link", 0);
		unlink("exefile-link");
	}
	snprintf(env, sizeof env, "PATH=%s", cwd);
	putenv(env);
	run("4. started through PATH as exefile", "exefile", 1);

	pid = fork();
	if (pid == 0) {
		if (setgid(1000) != 0 || setuid(1000) != 0) {
			printf("5. setuid(1000): %s\n", strerror(errno));
			_exit(1);
		}
		show("5. after setuid(1000) in a forked child");
		run("6. started by uid 1000 as ./exefile", "./exefile", 0);
		_exit(0);
	}
	waitpid(pid, &st, 0);
	return 0;
}
