/* A C program with its own signal handlers that links the Go library
 * golib of qnx/tests/cgo/carchive as a shared library. The loader runs
 * the init-array function of the library before any code of the program,
 * so the Go runtime has started when the program installs its handlers.
 * A program in that position leaves the synchronous signals to Go and
 * gives its own handlers SA_ONSTACK, because they can run on a thread
 * that is inside Go code. The program checks:
 *   - handlers for SIGUSR1 and SIGUSR2 that C installs run on the main
 *     thread, before and after calls into Go
 *   - SIGUSR1 sent to a C thread while it runs Go code: the C handler
 *     runs on that thread, on an alternate signal stack, and the Go code
 *     goes on
 *   - SIGSEGV has a handler of Go, and a fault of Go code becomes a Go
 *     panic
 *   - SIGHUP, SIGTERM and SIGALRM have no handler of Go
 *   - SIGPROF: no handler before a profile, samples during it, and the
 *     earlier disposition after it
 *   - the preemption signal: a collection stops a goroutine that loops
 *     without calls
 * It prints one line per check and exits with status 1 if a check failed. */
#include <pthread.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

#include "libgolib.h"

static int failed;

static void check(const char *what, int ok) {
	printf("%s: %s\n", ok ? "ok" : "FAIL", what);
	if (!ok)
		failed = 1;
}

static volatile sig_atomic_t usr1_count, usr2_count, usr1_onstack;
static volatile pthread_t usr1_thread;
static int spin_flag;

static void on_usr1(int sig, siginfo_t *info, void *ctx) {
	stack_t ss;
	usr1_count++;
	usr1_thread = pthread_self();
	usr1_onstack = sigaltstack(NULL, &ss) == 0 && (ss.ss_flags & SS_ONSTACK) != 0;
	__atomic_store_n(&spin_flag, 1, __ATOMIC_SEQ_CST);
}

static void on_usr2(int sig, siginfo_t *info, void *ctx) { usr2_count++; }

static void *spin(void *arg) { return (void *)GoSpin(&spin_flag); }

/* handler returns the handler installed for sig, as a pointer. */
static void *handler(int sig) {
	struct sigaction sa;
	sigaction(sig, NULL, &sa);
	return (sa.sa_flags & SA_SIGINFO) ? (void *)sa.sa_sigaction : (void *)sa.sa_handler;
}

static int has_no_handler(int sig) {
	void *h = handler(sig);
	return h == (void *)SIG_DFL || h == (void *)SIG_IGN;
}

int main(void) {
	struct sigaction sa;

	setvbuf(stdout, NULL, _IOLBF, 0);
	check("SIGSEGV, SIGPIPE and SIGURG have a handler of Go when main starts", !has_no_handler(SIGSEGV) && !has_no_handler(SIGPIPE) && !has_no_handler(SIGURG));
	check("SIGUSR1, SIGUSR2, SIGHUP, SIGTERM and SIGALRM have none",
	      has_no_handler(SIGUSR1) && has_no_handler(SIGUSR2) && has_no_handler(SIGHUP) && has_no_handler(SIGTERM) && has_no_handler(SIGALRM));

	memset(&sa, 0, sizeof sa);
	sa.sa_flags = SA_SIGINFO | SA_ONSTACK;
	sigemptyset(&sa.sa_mask);
	sa.sa_sigaction = on_usr1;
	sigaction(SIGUSR1, &sa, NULL);
	sa.sa_sigaction = on_usr2;
	sigaction(SIGUSR2, &sa, NULL);

	raise(SIGUSR1);
	raise(SIGUSR2);
	check("before the first call into Go: both C handlers ran", usr1_count == 1 && usr2_count == 1);

	check("a call into Go: GoWork(0, 100) == 5050", GoWork(0, 100) == 5050);
	for (int i = 0; i < 200; i++)
		GoWork(0, 50);
	raise(SIGUSR1);
	raise(SIGUSR2);
	check("after calls into Go and collections: both C handlers ran again", usr1_count == 2 && usr2_count == 2);

	/* SIGUSR1 to a thread that is running Go code. */
	pthread_t t;
	void *iters = NULL;
	__atomic_store_n(&spin_flag, 0, __ATOMIC_SEQ_CST);
	pthread_create(&t, NULL, spin, NULL);
	usleep(200 * 1000);
	pthread_kill(t, SIGUSR1);
	pthread_join(t, &iters);
	printf("the thread ran %ld iterations of Go code before the signal\n", (long)iters);
	check("SIGUSR1 to a C thread inside Go: the C handler ran on that thread", usr1_count == 3 && pthread_equal(usr1_thread, t));
	check("that handler ran on an alternate signal stack", usr1_onstack);
	check("the Go code went on and returned", (long)iters > 0);

	/* Synchronous signals. */
	check("a nil dereference in Go code became a Go panic", GoNilDeref() == 1);

	/* Signals that Go leaves alone in a library. */
	check("SIGHUP, SIGTERM and SIGALRM still have no handler", has_no_handler(SIGHUP) && has_no_handler(SIGTERM) && has_no_handler(SIGALRM));
	check("SIGUSR1 and SIGUSR2 still have the handlers of C", handler(SIGUSR1) == (void *)on_usr1 && handler(SIGUSR2) == (void *)on_usr2);

	/* SIGPROF. */
	check("SIGPROF has no handler before a profile", has_no_handler(SIGPROF));
	int samples = GoProfile(500);
	printf("a CPU profile of 500 ms of Go code has %d samples\n", samples);
	check("the profile has samples", samples >= 10);
	check("SIGPROF has no handler after the profile", has_no_handler(SIGPROF));

	/* The preemption signal. */
	long ms = GoPreempt();
	printf("a collection beside a goroutine that loops without calls took %ld ms\n", ms);
	check("the collection finished", ms >= 0);

	raise(SIGUSR1);
	raise(SIGUSR2);
	check("at the end: both C handlers ran again", usr1_count == 4 && usr2_count == 3);

	printf("%s\n", failed ? "FAIL" : "PASS");
	return failed;
}
