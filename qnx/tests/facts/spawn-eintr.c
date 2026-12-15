/* Facts about whether a posix_spawn that fails with EINTR has started a
 * child.
 *
 * QNX 8.0 has no SA_RESTART. posix_spawn is a request to the process
 * manager that a signal can interrupt. Package syscall calls posix_spawn
 * again when it fails with EINTR (spawn_qnx.go). This is right only if an
 * interrupted call never leaves a child behind. Otherwise the program
 * would be started twice.
 *
 * The program calls posix_spawn on itself as the child, as package
 * syscall does. The call has:
 *   - file actions: dup2 of the write end of a pipe to 3
 *   - attributes: POSIX_SPAWN_SETSIGMASK with an empty mask
 * Meanwhile a second thread sends SIGUSR1 with pthread_kill to the
 * spawning thread. The handler counts and returns. It is installed with
 * sigaction and no flags.
 *
 * Every call gets a new index, passed to the child as an argument. The
 * child writes the index (4 bytes) to descriptor 3 and exits. A third
 * thread reads the indices from the pipe. A call that fails is not
 * retried, and the next call has a new index. After the last call
 * waitpid(-1) reaps every remaining child until ECHILD. The pipe is then
 * read to its end.
 *
 * The program makes the calls at each signal rate in turn. The default
 * rates are:
 *   - no signals
 *   - the sender looping with no gap
 *   - a gap of 20 us, by busy wait
 *   - gaps of 1, 10 and 50 ms, by nanosleep, which ends at a clock tick
 * For the calls of each rate the program prints counts only:
 *   - the number of calls, successes, EINTR returns and other errors
 *   - the indices the children wrote, that is the children that ran
 *   - for each index, whether the child of a successful call wrote it, the
 *     child of an EINTR call or the child of a call with another error
 *   - the indices written twice
 *   - the signals sent and handled
 *   - the waitpid calls interrupted by EINTR
 *
 * "children of EINTR calls" holds the answer. 0 means that no call that
 * returned EINTR had started a child. The program exits 1 in these cases:
 *   - a child of a failed call ran
 *   - an index was written twice
 *   - the child of a successful call did not write its index
 *   - a child was reaped that no successful call had started
 * It exits 3 if no call returned EINTR. The fact was then not exercised.
 *
 * With -mask, the spawning thread blocks all signals around each call
 * with pthread_sigmask. The attributes set the mask of the child. This
 * keeps the call from being interrupted at all. The program then exits 1
 * if a call still returned EINTR.
 *
 * The facts a run shows are below. evidence/<arch>/facts/spawn-eintr.txt
 * holds the printed lines of one run.
 *  - No call that returns EINTR leaves a child. No child of such a call
 *    writes its index ("of EINTR calls 0"), and none is left to reap after
 *    the last call. The child of every successful call writes its index
 *    once.
 *  - With frequent signals directed at the thread, almost no call
 *    succeeds.
 *  - With -mask no call returns EINTR.
 *
 * Usage: spawn-eintr [-mask] [SECONDS [GAP...]]
 *   SECONDS  per rate (default 15)
 *   GAP      sender gaps in microseconds, replacing the default list.
 *            -1 means no signals.
 */
#include <errno.h>
#include <fcntl.h>
#include <pthread.h>
#include <signal.h>
#include <spawn.h>
#include <stdatomic.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/wait.h>
#include <time.h>
#include <unistd.h>

extern char **environ;

#define MAXCALLS (4 << 20)
#define MAXRATES 16

enum { NOTCALLED, OK, INTR, OTHER };

static uint8_t status[MAXCALLS];  /* result of the call with each index */
static atomic_uchar seen[MAXCALLS]; /* times the index was written */

static pthread_t spawner;
static atomic_int flood_on, flood_stop;
static atomic_long gap_ns;
static atomic_long sent, handled;

static void handler(int sig) {
	(void)sig;
	atomic_fetch_add(&handled, 1);
}

static long now_ns(void) {
	struct timespec t;
	clock_gettime(CLOCK_MONOTONIC, &t);
	return t.tv_sec * 1000000000L + t.tv_nsec;
}

static void blockall(void) {
	sigset_t s;
	sigfillset(&s);
	pthread_sigmask(SIG_BLOCK, &s, NULL);
}

static void *flood(void *a) {
	blockall();
	while (!atomic_load(&flood_stop)) {
		if (!atomic_load(&flood_on)) {
			usleep(1000);
			continue;
		}
		pthread_kill(spawner, SIGUSR1);
		atomic_fetch_add(&sent, 1);
		long g = atomic_load(&gap_ns);
		if (g >= 1000000) {
			/* Sleeps end at a clock tick (1 ms). The printed count
			 * is what was sent. */
			struct timespec ts = {g / 1000000000L, g % 1000000000L};
			nanosleep(&ts, NULL);
		} else if (g > 0) {
			long end = now_ns() + g;
			while (now_ns() < end)
				;
		}
	}
	return a;
}

static int rfd;
static long records, badrecords;

static void *reader(void *a) {
	blockall();
	uint32_t buf[1024];
	size_t have = 0; /* bytes in buf */
	for (;;) {
		ssize_t n = read(rfd, (char *)buf + have, sizeof buf - have);
		if (n < 0 && errno == EINTR)
			continue;
		if (n <= 0)
			break;
		have += n;
		size_t k = have / 4;
		for (size_t i = 0; i < k; i++) {
			if (buf[i] < MAXCALLS)
				atomic_fetch_add(&seen[buf[i]], 1);
			else
				badrecords++;
			records++;
		}
		memmove(buf, buf + k, have % 4);
		have %= 4;
	}
	if (have)
		badrecords++;
	return a;
}

int main(int argc, char **argv) {
	if (argc == 3 && strcmp(argv[1], "child") == 0) {
		uint32_t i = strtoul(argv[2], NULL, 10);
		ssize_t n;
		do
			n = write(3, &i, 4);
		while (n < 0 && errno == EINTR);
		_exit(n == 4 ? 0 : 3);
	}
	char *prog = argv[0];
	int mask = argc > 1 && strcmp(argv[1], "-mask") == 0;
	if (mask) {
		argv++;
		argc--;
	}
	int secs = argc > 1 ? atoi(argv[1]) : 15;
	long gaps[MAXRATES] = {-1000, 0, 20000, 1000000, 10000000, 50000000};
	int nrates = 6;
	if (argc > 2) {
		nrates = 0;
		for (int i = 2; i < argc && nrates < MAXRATES; i++)
			gaps[nrates++] = atol(argv[i]) * 1000;
	}
	char self[1024];
	if (!realpath(prog, self)) {
		perror("realpath");
		return 2;
	}

	struct sigaction sa;
	memset(&sa, 0, sizeof sa);
	sa.sa_handler = handler; /* QNX has no SA_RESTART */
	sigemptyset(&sa.sa_mask);
	sigaction(SIGUSR1, &sa, NULL);

	int p[2];
	if (pipe(p) != 0) {
		perror("pipe");
		return 2;
	}
	fcntl(p[0], F_SETFD, FD_CLOEXEC);
	fcntl(p[1], F_SETFD, FD_CLOEXEC);
	rfd = p[0];

	posix_spawn_file_actions_t fa;
	posix_spawn_file_actions_init(&fa);
	posix_spawn_file_actions_adddup2(&fa, p[1], 3);
	posix_spawnattr_t at;
	posix_spawnattr_init(&at);
	sigset_t empty;
	sigemptyset(&empty);
	posix_spawnattr_setsigmask(&at, &empty);
	posix_spawnattr_setflags(&at, POSIX_SPAWN_SETSIGMASK);

	spawner = pthread_self();
	pthread_t ft, rt;
	pthread_create(&rt, NULL, reader, NULL);
	pthread_create(&ft, NULL, flood, NULL);

	enum { NRATES = MAXRATES };
	long first[NRATES + 1], nsent[NRATES], nhandled[NRATES], waitintr[NRATES];
	long errs[NRATES][8]; /* other errors: first distinct values */
	int errv[NRATES][8], nerrv[NRATES];
	long waitbad = 0, childbad = 0;
	long idx = 0;
	memset(errs, 0, sizeof errs);
	memset(nerrv, 0, sizeof nerrv);

	printf("child: %s child INDEX; signal SIGUSR1 by pthread_kill to the spawning thread%s\n", self,
	       mask ? "; all signals blocked in the spawning thread during each posix_spawn (-mask)" : "");
	fflush(stdout);
	for (int r = 0; r < nrates; r++) {
		first[r] = idx;
		atomic_store(&gap_ns, gaps[r]);
		atomic_store(&sent, 0);
		atomic_store(&handled, 0);
		waitintr[r] = 0;
		atomic_store(&flood_on, gaps[r] >= 0);
		long end = now_ns() + secs * 1000000000L;
		while (now_ns() < end && idx < MAXCALLS) {
			char num[24];
			snprintf(num, sizeof num, "%ld", idx);
			char *cargv[] = {self, "child", num, NULL};
			pid_t pid;
			sigset_t all, old;
			if (mask) {
				sigfillset(&all);
				pthread_sigmask(SIG_BLOCK, &all, &old);
			}
			int e = posix_spawn(&pid, self, &fa, &at, cargv, environ);
			if (mask)
				pthread_sigmask(SIG_SETMASK, &old, NULL);
			if (e == 0) {
				status[idx] = OK;
				int st;
				pid_t w;
				while ((w = waitpid(pid, &st, 0)) < 0 && errno == EINTR)
					waitintr[r]++;
				if (w != pid) {
					if (waitbad++ < 5)
						printf("  waitpid(%d) returned %d, errno %d (%s)\n", pid, w, errno, strerror(errno));
				} else if (!WIFEXITED(st) || WEXITSTATUS(st) != 0) {
					if (childbad++ < 5)
						printf("  child %ld: status 0x%x\n", idx, st);
				}
			} else if (e == EINTR) {
				status[idx] = INTR;
			} else {
				status[idx] = OTHER;
				int k;
				for (k = 0; k < nerrv[r] && errv[r][k] != e; k++)
					;
				if (k == nerrv[r] && k < 8)
					errv[r][nerrv[r]++] = e;
				if (k < 8)
					errs[r][k]++;
			}
			idx++;
		}
		atomic_store(&flood_on, 0);
		usleep(10000);
		nsent[r] = atomic_load(&sent);
		nhandled[r] = atomic_load(&handled);
	}
	first[nrates] = idx;
	atomic_store(&flood_stop, 1);
	pthread_join(ft, NULL);

	/* Reap what is left: children of calls that did not succeed. */
	long extra = 0;
	for (;;) {
		int st;
		pid_t w = waitpid(-1, &st, 0);
		if (w > 0) {
			extra++;
			continue;
		}
		if (errno == EINTR)
			continue;
		if (errno != ECHILD)
			printf("final waitpid(-1): errno %d (%s)\n", errno, strerror(errno));
		break;
	}
	close(p[1]);
	pthread_join(rt, NULL);

	int bad = 0;
	long tot[4] = {0}, totseen[4] = {0}, dups = 0;
	for (int r = 0; r < nrates; r++) {
		long n[4] = {0}, ran[4] = {0}, d = 0;
		for (long i = first[r]; i < first[r + 1]; i++) {
			int s = status[i], c = atomic_load(&seen[i]);
			n[s]++;
			if (c > 0)
				ran[s]++;
			if (c > 1)
				d++;
		}
		if (gaps[r] < 0)
			printf("\nrate %d: no signals\n", r + 1);
		else
			printf("\nrate %d: sender gap %ld us; signals sent %ld, handled %ld\n",
			       r + 1, gaps[r] / 1000, nsent[r], nhandled[r]);
		printf("  posix_spawn calls %ld: success %ld, EINTR %ld, other errors %ld",
		       first[r + 1] - first[r], n[OK], n[INTR], n[OTHER]);
		for (int k = 0; k < nerrv[r]; k++)
			printf("%s%s %ld", k ? ", " : " (", strerror(errv[r][k]), errs[r][k]);
		printf("%s\n", nerrv[r] ? ")" : "");
		printf("  children that ran: %ld; of successful calls %ld, of EINTR calls %ld, of calls with other errors %ld; indices written twice %ld\n",
		       ran[OK] + ran[INTR] + ran[OTHER], ran[OK], ran[INTR], ran[OTHER], d);
		printf("  waitpid interrupted (EINTR, retried): %ld\n", waitintr[r]);
		for (int s = 0; s < 4; s++) {
			tot[s] += n[s];
			totseen[s] += ran[s];
		}
		dups += d;
	}
	printf("\ntotal: calls %ld, success %ld, EINTR %ld, other errors %ld\n",
	       idx, tot[OK], tot[INTR], tot[OTHER]);
	printf("total: children that ran %ld (records read %ld, malformed %ld): of successful calls %ld, of EINTR calls %ld, of calls with other errors %ld; indices written twice %ld\n",
	       records, records, badrecords, totseen[OK], totseen[INTR], totseen[OTHER], dups);
	printf("total: children reaped after the last call (started by no successful call): %ld\n", extra);
	printf("total: unexpected waitpid results %ld, children with a non-zero status %ld\n", waitbad, childbad);
	if (totseen[INTR] || totseen[OTHER]) {
		printf("result: a call that failed left a child that ran\n");
		bad = 1;
	}
	if (dups || badrecords) {
		printf("result: an index was written twice, or a record was malformed\n");
		bad = 1;
	}
	if (totseen[OK] != tot[OK]) {
		printf("result: %ld successful calls without a record from their child\n", tot[OK] - totseen[OK]);
		bad = 1;
	}
	if (extra) {
		printf("result: %ld children reaped that no successful call started\n", extra);
		bad = 1;
	}
	if (!bad && mask && tot[INTR]) {
		printf("result: with -mask, %ld calls still returned EINTR\n", tot[INTR]);
		bad = 1;
	} else if (!bad && mask) {
		printf("result: with -mask no call returned EINTR; every successful call's child ran once\n");
	} else if (!bad && tot[INTR] == 0) {
		printf("result: no call returned EINTR at these rates: the fact was not exercised\n");
		bad = 3;
	} else if (!bad) {
		printf("result: no call that failed left a child (%ld returned EINTR); every successful call's child ran once\n", tot[INTR]);
	}
	return bad;
}
