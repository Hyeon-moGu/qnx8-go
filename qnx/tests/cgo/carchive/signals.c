/* A C program with its own signal handlers that links the Go library
 * golib. In a C archive or a C shared library the Go runtime installs
 * handlers only for the synchronous signals (SIGSEGV, SIGBUS, SIGFPE), for
 * SIGPIPE and for its preemption signal SIGURG. It installs one for
 * SIGPROF while a CPU profile is taken. The program checks:
 *   - a handler for SIGUSR1 that C installed in a constructor, before the
 *     Go runtime started, is still installed and was given SA_ONSTACK
 *   - that handler and one for SIGUSR2 installed in main run on the main
 *     thread, before and after calls into Go
 *   - SIGUSR1 sent to a C thread while it runs Go code: the C handler
 *     runs on that thread, on an alternate signal stack, and the Go code
 *     goes on
 *   - a SIGSEGV handler that C installed before the Go runtime started
 *     gets a fault of C code, and a fault of Go code becomes a Go panic
 *   - SIGHUP, SIGTERM, SIGUSR2 and SIGALRM have no handler of Go
 *   - SIGPROF: no handler before a profile, samples during it, and the
 *     earlier disposition after it
 *   - the preemption signal: a collection stops a goroutine that loops
 *     without calls
 * It prints one line per check and exits with status 1 if a check failed. */
#include <pthread.h>
#include <setjmp.h>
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

static sigjmp_buf segv_jmp;
static volatile sig_atomic_t segv_count, segv_armed;

static void on_segv(int sig, siginfo_t *info, void *ctx) {
	segv_count++;
	if (segv_armed)
		siglongjmp(segv_jmp, 1);
	/* A fault nobody expects: die of it. */
	signal(SIGSEGV, SIG_DFL);
	raise(SIGSEGV);
}

/* early runs before the init-array function of the Go library, because
 * the linker puts constructors with a priority first. */
__attribute__((constructor(101))) static void early(void) {
	struct sigaction sa;
	memset(&sa, 0, sizeof sa);
	sa.sa_sigaction = on_usr1;
	sa.sa_flags = SA_SIGINFO; /* no SA_ONSTACK */
	sigemptyset(&sa.sa_mask);
	sigaction(SIGUSR1, &sa, NULL);
	sa.sa_sigaction = on_segv;
	sigaction(SIGSEGV, &sa, NULL);
}

static void *spin(void *arg) { return (void *)GoSpin(&spin_flag); }

/* handler returns the handler installed for sig, as a pointer. */
static void *handler(int sig, int *flags) {
	struct sigaction sa;
	sigaction(sig, NULL, &sa);
	if (flags)
		*flags = sa.sa_flags;
	return (sa.sa_flags & SA_SIGINFO) ? (void *)sa.sa_sigaction : (void *)sa.sa_handler;
}

static int has_no_handler(int sig) {
	void *h = handler(sig, NULL);
	return h == (void *)SIG_DFL || h == (void *)SIG_IGN;
}

static int *volatile nullp;

int main(void) {
	int flags;
	struct sigaction sa;

	check("SIGUSR1: the handler of the C constructor is installed", handler(SIGUSR1, &flags) == (void *)on_usr1);
	check("SIGUSR1: the Go runtime gave that handler SA_ONSTACK", (flags & SA_ONSTACK) != 0);

	memset(&sa, 0, sizeof sa);
	sa.sa_sigaction = on_usr2;
	sa.sa_flags = SA_SIGINFO | SA_ONSTACK;
	sigemptyset(&sa.sa_mask);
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
	check("SIGSEGV: Go installed its handler over the one of the C constructor", handler(SIGSEGV, NULL) != (void *)on_segv && !has_no_handler(SIGSEGV));
	if (sigsetjmp(segv_jmp, 1) == 0) {
		segv_armed = 1;
		*nullp = 1; /* a fault in C code */
	}
	segv_armed = 0;
	check("a fault in C code reached the SIGSEGV handler of C", segv_count == 1);
	check("a nil dereference in Go code became a Go panic", GoNilDeref() == 1);
	check("and did not reach the SIGSEGV handler of C", segv_count == 1);

	/* Signals that Go leaves alone in a library. */
	check("SIGHUP, SIGTERM and SIGALRM have no handler", has_no_handler(SIGHUP) && has_no_handler(SIGTERM) && has_no_handler(SIGALRM));
	check("SIGUSR2 still has the handler of C", handler(SIGUSR2, NULL) == (void *)on_usr2);
	check("SIGPIPE and SIGURG have a handler of Go", !has_no_handler(SIGPIPE) && !has_no_handler(SIGURG));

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
