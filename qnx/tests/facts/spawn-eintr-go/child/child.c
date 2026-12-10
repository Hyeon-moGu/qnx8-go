/* Helper of qnx/tests/facts/spawn-eintr-go. spawn-eintr-go starts it as
 * the child.
 *
 *   child                       exit 0 immediately. spawn-eintr-go times
 *                               the start of this child.
 *   child mask                  print the signal mask of the calling
 *                               thread as 0x%016llx. That is the mask the
 *                               process started with.
 *   child exec-blocked PROG...  block SIGUSR1 and exec PROG with its
 *                               arguments, so that PROG starts with SIGUSR1
 *                               in its mask
 *   child exec-blocked-term PROG...
 *                               the same with SIGTERM
 *   child flood PID GAP [TID]   send SIGUSR1 to process PID with kill, or
 *                               to its thread TID with SignalKill. Print
 *                               the number sent at the end.
 *
 * flood waits GAP microseconds between signals until SIGTERM or a failed
 * send. The wait is:
 *   - none for a GAP of 0
 *   - a busy wait below 1000
 *   - otherwise nanosleep, which ends at a clock tick
 */
#include <signal.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/neutrino.h>
#include <sys/siginfo.h>
#include <time.h>
#include <unistd.h>

static volatile sig_atomic_t stop;

static void onterm(int s) {
	(void)s;
	stop = 1;
}

static long now_ns(void) {
	struct timespec t;
	clock_gettime(CLOCK_MONOTONIC, &t);
	return t.tv_sec * 1000000000L + t.tv_nsec;
}

int main(int argc, char **argv) {
	if (argc == 1)
		return 0;
	if (strcmp(argv[1], "flood") == 0 && (argc == 4 || argc == 5)) {
		pid_t pid = atoi(argv[2]);
		long gap = atol(argv[3]) * 1000, n = 0;
		int tid = argc == 5 ? atoi(argv[4]) : 0;
		signal(SIGTERM, onterm);
		while (!stop && (tid ? SignalKill(0, pid, tid, SIGUSR1, SI_USER, 0) != -1
		                     : kill(pid, SIGUSR1) == 0)) {
			n++;
			if (gap >= 1000000) {
				struct timespec ts = {gap / 1000000000L, gap % 1000000000L};
				nanosleep(&ts, NULL);
			} else if (gap > 0) {
				long end = now_ns() + gap;
				while (now_ns() < end)
					;
			}
		}
		printf("%ld\n", n);
		return 0;
	}
	if (strcmp(argv[1], "mask") == 0) {
		sigset_t s;
		uint64_t m = 0;
		sigprocmask(SIG_BLOCK, NULL, &s);
		memcpy(&m, &s, sizeof m < sizeof s ? sizeof m : sizeof s);
		printf("0x%016llx\n", (unsigned long long)m);
		return 0;
	}
	if ((strcmp(argv[1], "exec-blocked") == 0 || strcmp(argv[1], "exec-blocked-term") == 0) && argc > 2) {
		sigset_t s;
		sigemptyset(&s);
		sigaddset(&s, argv[1][12] == '-' ? SIGTERM : SIGUSR1);
		sigprocmask(SIG_BLOCK, &s, NULL);
		execv(argv[2], argv + 2);
		perror("execv");
		return 2;
	}
	fprintf(stderr, "usage: child [mask | exec-blocked PROG ARGS... | exec-blocked-term PROG ARGS... | flood PID GAP [TID]]\n");
	return 2;
}
