/* Facts: fork works in a multi-threaded process, but QNX does not
 * overcommit. A large private writable mapping is charged in full even
 * if it is untouched. With such a mapping, fork fails with ENOMEM, while
 * posix_spawn still works. */
#include <errno.h>
#include <pthread.h>
#include <spawn.h>
#include <stdio.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/wait.h>
#include <unistd.h>

extern char **environ;

static void *idle(void *a) {
	for (;;)
		pause();
	return a;
}

static void tryfork(const char *what) {
	pid_t p = fork();
	if (p == 0)
		_exit(7);
	if (p < 0) {
		printf("%s: fork failed: %s\n", what, strerror(errno));
		return;
	}
	int st;
	waitpid(p, &st, 0);
	printf("%s: fork ok, child exit %d\n", what, WEXITSTATUS(st));
}

static void tryspawn(const char *what) {
	char *argv[] = {"sh", "-c", "exit 7", NULL};
	pid_t p;
	int st, r = posix_spawn(&p, "/bin/sh", NULL, NULL, argv, environ);
	if (r != 0) {
		printf("%s: posix_spawn failed: %s\n", what, strerror(r));
		return;
	}
	waitpid(p, &st, 0);
	printf("%s: posix_spawn ok, child exit %d\n", what, WEXITSTATUS(st));
}

int main(void) {
	pthread_t t;
	pthread_create(&t, NULL, idle, NULL);
	tryfork("2 threads");
	/* Find the largest private writable mapping the system will commit,
	 * in 64 MB steps. Then keep one of 60% of that size. A fork has to
	 * commit a copy of it, which no longer fits. A spawn does not. */
	long max = 0, step = 64L << 20;
	for (long sz = step;; sz += step) {
		void *m = mmap(NULL, sz, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANON, -1, 0);
		if (m == MAP_FAILED)
			break;
		munmap(m, sz);
		max = sz;
	}
	long sz = max / 10 * 6;
	void *m = mmap(NULL, sz, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANON, -1, 0);
	if (m == MAP_FAILED) {
		printf("mmap %ld MB failed: %s\n", sz >> 20, strerror(errno));
		return 1;
	}
	printf("largest committable private mapping: %ld MB\n", max >> 20);
	char what[64];
	snprintf(what, sizeof what, "2 threads + untouched %ld MB mapping", sz >> 20);
	tryfork(what);
	tryspawn(what);
	return 0;
}
