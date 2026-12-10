/* Question: does QNX 8.0 discard a pending SIGCHLD when wait reaps the
 * child? POSIX allows a system to do so for a queued SIGCHLD. A handler
 * installed with sigaction and flags 0 counts the SIGCHLD it gets. Steps:
 *  1. A child exits immediately and is not waited for. The count is read
 *     200 ms later, then again after waitpid and 50 ms more.
 *  2. SIGCHLD is blocked with sigprocmask. A child exits immediately. 200 ms
 *     later sigpending shows whether SIGCHLD is pending. waitpid reaps
 *     the child, sigpending is read again, SIGCHLD is unblocked, and the
 *     count is read 50 ms later.
 *  3. As 2 with two children, of which waitpid reaps one before the
 *     unblock. The other is reaped after it.
 *  4. Two threads have SIGCHLD unblocked. One forks 2000 children in a
 *     row, each exiting 50 ms after the fork, and waits for each in
 *     waitpid, which it repeats on EINTR. The other waits in
 *     pthread_join. The step counts the handler runs on each thread.
 * The program prints what it observes, one line per step, and judges
 * nothing. It exits 1 only when a call fails. The facts it shows:
 *  - waitpid discards a pending SIGCHLD when it reaps the child (2).
 *  - The exits of two children leave one SIGCHLD pending. It stays
 *    pending while one of them is not reaped, and it runs the handler
 *    once (3).
 *  - In step 4 the handler runs for most children but not for all. It
 *    runs on the thread in pthread_join, never on the thread in waitpid,
 *    and waitpid never fails with EINTR. */
#include <errno.h>
#include <pthread.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/wait.h>
#include <time.h>
#include <unistd.h>

#define NCHILD4 2000

static volatile sig_atomic_t count, onwaiter;
static pthread_t waiter;
static int waiterset, eintrs;

static void onchld(int s) {
	(void)s;
	count++;
	if (waiterset && pthread_equal(pthread_self(), waiter))
		onwaiter++;
}

static void fail(const char *step, const char *call) {
	printf("%s %s failed: %s\n", step, call, strerror(errno));
	exit(1);
}

static void sleep_ms(int ms) {
	struct timespec t = {ms / 1000, (ms % 1000) * 1000000L};
	while (nanosleep(&t, &t) != 0 && errno == EINTR)
		;
}

/* child forks a child that exits ms milliseconds after the fork. */
static pid_t child(const char *step, int ms) {
	pid_t pid = fork();
	if (pid == 0) {
		struct timespec t = {ms / 1000, (ms % 1000) * 1000000L};
		if (ms > 0)
			while (nanosleep(&t, &t) != 0)
				;
		_exit(0);
	}
	if (pid < 0)
		fail(step, "fork");
	return pid;
}

/* reap waits for pid, repeating waitpid on EINTR. */
static void reap(const char *step, pid_t pid) {
	int st;
	while (waitpid(pid, &st, 0) == -1) {
		if (errno != EINTR)
			fail(step, "waitpid");
		eintrs++;
	}
}

static const char *pending(const char *step) {
	sigset_t s;
	if (sigpending(&s) != 0)
		fail(step, "sigpending");
	return sigismember(&s, SIGCHLD) ? "pending" : "not pending";
}

static void block(const char *step, int how) {
	sigset_t s;
	sigemptyset(&s);
	sigaddset(&s, SIGCHLD);
	if (sigprocmask(how, &s, NULL) != 0)
		fail(step, "sigprocmask");
}

static void *forker(void *v) {
	int i;
	(void)v;
	for (i = 0; i < NCHILD4; i++)
		reap("4.", child("4.", 50));
	return NULL;
}

int main(void) {
	struct sigaction sa;
	struct timespec t0, t1;
	const char *p1, *p2;
	int c1, c2;
	pid_t a, b;
	pthread_t th;

	setvbuf(stdout, NULL, _IOLBF, 0);
	memset(&sa, 0, sizeof sa);
	sa.sa_handler = onchld;
	if (sigaction(SIGCHLD, &sa, NULL) != 0)
		fail("0.", "sigaction");

	count = 0;
	a = child("1.", 0);
	sleep_ms(200);
	c1 = count;
	reap("1.", a);
	sleep_ms(50);
	c2 = count;
	printf("1. handler runs 200 ms after a child exited, not yet waited for: %d; after waitpid and 50 ms more: %d\n",
	       c1, c2);

	block("2.", SIG_BLOCK);
	count = 0;
	a = child("2.", 0);
	sleep_ms(200);
	p1 = pending("2.");
	reap("2.", a);
	p2 = pending("2.");
	block("2.", SIG_UNBLOCK);
	sleep_ms(50);
	printf("2. SIGCHLD blocked, a child exited: SIGCHLD %s; after waitpid reaped it: SIGCHLD %s; handler runs within 50 ms of the unblock: %d\n",
	       p1, p2, (int)count);

	block("3.", SIG_BLOCK);
	count = 0;
	a = child("3.", 0);
	b = child("3.", 0);
	sleep_ms(200);
	p1 = pending("3.");
	reap("3.", a);
	p2 = pending("3.");
	block("3.", SIG_UNBLOCK);
	sleep_ms(50);
	c1 = count;
	reap("3.", b);
	sleep_ms(50);
	printf("3. SIGCHLD blocked, two children exited: SIGCHLD %s; after waitpid reaped one: SIGCHLD %s; handler runs within 50 ms of the unblock: %d; after waitpid reaped the other and 50 ms more: %d\n",
	       p1, p2, c1, (int)count);

	count = 0;
	eintrs = 0;
	clock_gettime(CLOCK_MONOTONIC, &t0);
	if ((errno = pthread_create(&th, NULL, forker, NULL)) != 0)
		fail("4.", "pthread_create");
	waiter = th;
	waiterset = 1;
	pthread_join(th, NULL);
	waiterset = 0;
	sleep_ms(50);
	clock_gettime(CLOCK_MONOTONIC, &t1);
	printf("4. %d children, each exiting 50 ms after the fork while the forking thread waits in waitpid and the main thread in pthread_join: handler runs %d (%d on the waiting thread, %d on the main thread), waitpid EINTR %d, %lld s\n",
	       NCHILD4, (int)count, (int)onwaiter, (int)(count - onwaiter), eintrs, (long long)(t1.tv_sec - t0.tv_sec));
	return 0;
}
