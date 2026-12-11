/* Facts: which layouts of an executable QNX starts.
 *  - The SDP's compiler driver links a position-independent executable
 *    by default. Its linker writes two load segments, one with text and
 *    read-only data (R E) and one with data (RW). The program starts,
 *    and its text is at another address in each run.
 *  - Without PT_GNU_RELRO the program starts too.
 *  - With -z separate-code the linker writes four load segments (R, R E,
 *    R, RW), and with --rosegment three (R E, R, RW). posix_spawn of
 *    these files fails with ENOEXEC. It fails the same way for an
 *    executable with -z separate-code that is not position-independent.
 *  - The Go linker writes three load segments (R E, R, RW) for an
 *    executable that is not position-independent, and it starts. For a
 *    position-independent executable it writes the two load segments of
 *    the SDP's linker, and the program starts at another address in
 *    each run.
 *
 * Usage: pieseg start|refuse FILE
 *
 * The program prints the ELF type and the load segments of FILE, then
 * starts FILE twice with posix_spawn. FILE is probe.c, which prints the
 * address of its main function. With "start" both runs must succeed.
 * The two addresses must differ if FILE is position-independent, and be
 * equal if it is not. With "refuse" posix_spawn must fail. The program
 * exits 1 when an observation differs. build.sh makes the files and
 * the list of commands. */
#include <sys/elf.h>
#include <errno.h>
#include <fcntl.h>
#include <spawn.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/wait.h>
#include <unistd.h>

extern char **environ;

/* headers prints the type and the load segments of path. It returns 1
 * for ET_DYN, 0 for ET_EXEC and -1 if it cannot read the file. */
static int headers(const char *path)
{
	Elf64_Ehdr eh;
	Elf64_Phdr ph;
	int fd = open(path, O_RDONLY), loads = 0;

	if (fd < 0 || pread(fd, &eh, sizeof eh, 0) != sizeof eh) {
		printf("%s: %s\n", path, strerror(errno));
		return -1;
	}
	printf("%s: %s, load segments:", path, eh.e_type == ET_DYN ? "ET_DYN" : "ET_EXEC");
	for (int i = 0; i < eh.e_phnum; i++) {
		if (pread(fd, &ph, sizeof ph, eh.e_phoff + (off_t)i * eh.e_phentsize) != sizeof ph)
			break;
		if (ph.p_type != PT_LOAD)
			continue;
		loads++;
		printf(" %s%s%s", ph.p_flags & PF_R ? "R" : "", ph.p_flags & PF_W ? "W" : "", ph.p_flags & PF_X ? "E" : "");
	}
	printf(" (%d)\n", loads);
	close(fd);
	return eh.e_type == ET_DYN;
}

/* run starts path and stores the line it prints. It returns the error
 * number of posix_spawn, or -1 if the child did not exit with 0. */
static int run(const char *path, char *line, size_t n)
{
	posix_spawn_file_actions_t fa;
	char *av[] = {(char *)path, 0};
	int p[2], rc, st;
	pid_t pid;
	ssize_t got;

	if (pipe(p) != 0)
		return errno;
	posix_spawn_file_actions_init(&fa);
	posix_spawn_file_actions_adddup2(&fa, p[1], 1);
	posix_spawn_file_actions_addclose(&fa, p[0]);
	rc = posix_spawn(&pid, path, &fa, 0, av, environ);
	posix_spawn_file_actions_destroy(&fa);
	close(p[1]);
	line[0] = 0;
	if (rc == 0) {
		got = read(p[0], line, n - 1);
		if (got < 0)
			got = 0;
		line[got] = 0;
		if (got > 0 && line[got - 1] == '\n')
			line[got - 1] = 0;
		waitpid(pid, &st, 0);
		if (!WIFEXITED(st) || WEXITSTATUS(st) != 0) {
			if (WIFSIGNALED(st))
				printf("the child ended with signal %d\n", WTERMSIG(st));
			else
				printf("the child ended with status %d\n", WEXITSTATUS(st));
			rc = -1;
		}
	}
	close(p[0]);
	return rc;
}

int main(int argc, char **argv)
{
	char a[128], b[128];
	int dyn, rc;

	if (argc != 3 || (strcmp(argv[1], "start") != 0 && strcmp(argv[1], "refuse") != 0)) {
		fprintf(stderr, "usage: pieseg start|refuse FILE\n");
		return 2;
	}
	dyn = headers(argv[2]);
	if (dyn < 0)
		return 1;
	rc = run(argv[2], a, sizeof a);
	if (strcmp(argv[1], "refuse") == 0) {
		if (rc <= 0) {
			printf("FAIL: the program %s, want posix_spawn to fail\n", rc == 0 ? "started" : "started and failed");
			return 1;
		}
		printf("posix_spawn: %s\n", strerror(rc));
		return 0;
	}
	if (rc > 0) {
		printf("FAIL: posix_spawn: %s\n", strerror(rc));
		return 1;
	}
	if (rc < 0 || run(argv[2], b, sizeof b) != 0) {
		printf("FAIL: the program did not run twice\n");
		return 1;
	}
	printf("run 1: %s\nrun 2: %s\n", a, b);
	if (dyn && strcmp(a, b) == 0) {
		printf("FAIL: the same address in both runs of a position-independent executable\n");
		return 1;
	}
	if (!dyn && strcmp(a, b) != 0) {
		printf("FAIL: the addresses differ and the executable is not position-independent\n");
		return 1;
	}
	printf("%s\n", dyn ? "started, at another address in each run" : "started, at the same address in each run");
	return 0;
}
