/* runwait STATUSFILE PROGRAM [ARGS...]
 * Start PROGRAM, write its process ID to STATUSFILE.pid, wait for it and
 * write "exit N" or "signal N" to STATUSFILE. Used by the exec wrappers
 * go_qnx_*_exec, which need to know how a program on the target ended. */
#include <errno.h>
#include <signal.h>
#include <spawn.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/wait.h>
#include <unistd.h>

extern char **environ;

int main(int argc, char **argv) {
	char path[1024];
	pid_t pid;
	int st, err;
	FILE *f;

	if (argc < 3) {
		fprintf(stderr, "usage: runwait STATUSFILE PROGRAM [ARGS...]\n");
		return 2;
	}
	err = posix_spawn(&pid, argv[2], NULL, NULL, argv + 2, environ);
	if (err != 0) {
		fprintf(stderr, "runwait: %s: %s\n", argv[2], strerror(err));
		return 126;
	}
	snprintf(path, sizeof path, "%s.pid", argv[1]);
	f = fopen(path, "w");
	if (f) {
		fprintf(f, "%d\n", (int)pid);
		fclose(f);
	}
	while (waitpid(pid, &st, 0) < 0) {
		if (errno != EINTR) {
			perror("runwait: waitpid");
			return 125;
		}
	}
	f = fopen(argv[1], "w");
	if (!f) {
		perror("runwait: status file");
		return 125;
	}
	if (WIFSIGNALED(st))
		fprintf(f, "signal %d\n", WTERMSIG(st));
	else
		fprintf(f, "exit %d\n", WEXITSTATUS(st));
	fclose(f);
	return 0;
}
