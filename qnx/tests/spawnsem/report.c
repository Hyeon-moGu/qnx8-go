/* Helper for spawnsem. "report FILE" writes the blocked-signal state of
 * SIGUSR1 and whether descriptors 0-2 are open to FILE. "block PROG ARGS"
 * blocks SIGUSR1 and execs PROG, so that PROG starts with it blocked. */
#include <fcntl.h>
#include <signal.h>
#include <stdio.h>
#include <string.h>
#include <unistd.h>

int main(int argc, char **argv) {
	if (argc >= 3 && strcmp(argv[1], "block") == 0) {
		sigset_t s;
		sigemptyset(&s);
		sigaddset(&s, SIGUSR1);
		sigprocmask(SIG_BLOCK, &s, NULL);
		execv(argv[2], argv + 2);
		perror("execv");
		return 127;
	}
	if (argc == 3 && strcmp(argv[1], "report") == 0) {
		/* Check 0-2 before fopen, which takes the lowest free descriptor. */
		int open_[3];
		for (int fd = 0; fd < 3; fd++)
			open_[fd] = fcntl(fd, F_GETFD) != -1;
		FILE *f = fopen(argv[2], "w");
		sigset_t s;
		char cwd[1024];
		if (f == NULL)
			return 1;
		sigprocmask(SIG_BLOCK, NULL, &s);
		fprintf(f, "SIGUSR1 blocked=%d", sigismember(&s, SIGUSR1));
		for (int fd = 0; fd < 3; fd++)
			fprintf(f, " fd%d=%s", fd, open_[fd] ? "open" : "closed");
		fprintf(f, " cwd=%s\n", getcwd(cwd, sizeof cwd) ? cwd : "?");
		fclose(f);
		return 0;
	}
	fprintf(stderr, "usage: report block PROG ARGS | report FILE\n");
	return 2;
}
