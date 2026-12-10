/* Facts about signals that arrive while a thread starts or exits, and
 * about the thread's TLS. A C thread in a cgo program runs the signal
 * handler of Go. That handler first loads g from the thread's TLS, at a
 * fixed offset from the thread pointer.
 *  - The C library does not block signals while a thread exits. A handler
 *    still runs on the thread after its start routine has returned and
 *    after its pthread key destructors have run. This holds for
 *    pthread_kill, and for kill(getpid()) when the exiting thread is the
 *    only one that leaves the signal unblocked.
 *  - The key destructors run first, with the thread's TLS intact. A
 *    __thread variable still holds what the thread wrote.
 *  - After them, the thread pointer no longer leads to the thread's TLS.
 *    A handler that reads the variable at its offset from the thread
 *    pointer, as Go reads g, either faults or finds another value. It
 *    faults when the thread pointer is 0. The other value is neither the
 *    initial value of the variable nor what the thread wrote.
 *  - A key destructor that blocks every signal closes that window. No
 *    handler runs on the thread after it.
 *  - On aarch64le, a new thread starts with its thread pointer at the top
 *    of its stack. Its TLS block is installed before the start routine
 *    runs. The thread starts with the signal mask of its creator. A signal
 *    sent to it right after pthread_create runs the handler before the TLS
 *    block is installed, and the read faults. On x86_64, this case is
 *    reported but not required.
 * Each case runs in a child process with RLIMIT_CORE set to 0 and a time
 * limit of 120 s on x86_64 and 600 s on aarch64le. A SIGSEGV handler
 * reports a fault in the handler and ends the child with status 4. The
 * sender signals only a thread that has not been joined yet. So no signal
 * reaches a new thread that was given the id of a joined thread.
 *
 * Usage: cgo-exitsig [threads]
 * threads is the number of threads per case. The default is 4000 on
 * x86_64 and 1000 on aarch64le, whose target is emulated.
 * The program exits 1 when an observation differs from these facts. */
#include <dlfcn.h>
#include <errno.h>
#include <pthread.h>
#include <sched.h>
#include <signal.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/resource.h>
#include <sys/wait.h>
#include <unistd.h>

#define MAGIC ((uintptr_t)0x5a5a5a5a5a5a5a5aULL)
#define NBAD 4

#if defined(__x86_64__)
#define DEFTHREADS 4000
#define LIMIT 120 /* seconds a case may run */
#elif defined(__aarch64__)
#define DEFTHREADS 1000
#define LIMIT 600
#else
#error unsupported
#endif

/* The handler checks tv. It is 0 until the thread writes MAGIC. It is
 * local-exec, like g of Go in an executable. */
static __thread uintptr_t tv __attribute__((tls_model("local-exec")));

/* tp returns the thread pointer as the C library sees it. On x86_64 that
 * is the self pointer of the TCB at %fs:0. tpword returns the word at
 * offset off from the thread pointer register. It reads the word the way
 * Go reads g, which on x86_64 is through %fs directly. */
#if defined(__x86_64__)
static inline uintptr_t tp(void) {
	uintptr_t v;
	__asm__ volatile("movq %%fs:0, %0" : "=r"(v));
	return v;
}
static inline uintptr_t tpword(long off) {
	uintptr_t v;
	__asm__ volatile("movq %%fs:(%1), %0" : "=r"(v) : "r"(off));
	return v;
}
#else
static inline uintptr_t tp(void) {
	uintptr_t v;
	__asm__ volatile("mrs %0, tpidr_el0" : "=r"(v));
	return v;
}
static inline uintptr_t tpword(long off) { return *(volatile uintptr_t *)(tp() + off); }
#endif

/* Stages of the current thread. main creates and joins one at a time. */
enum { STARTING, RUNNING, RETURNED, DTORDONE, JOINED };
static const char *const stagenames[] = {
	"before the start routine ran",
	"in the start routine",
	"start routine returned, key destructor not yet run",
	"after the key destructor",
	"joined",
};

static volatile int stage;
static pthread_mutex_t curmu = PTHREAD_MUTEX_INITIALIZER;
static int have;          /* cur has not been joined yet (under curmu) */
static pthread_t cur;     /* the current thread (under curmu) */
static volatile int done; /* the sender stops */
static volatile int iter;
static int nthreads;
static int mode_proc;  /* the sender uses kill(getpid()) */
static int mode_block; /* the key destructor blocks every signal */
static int mode_start; /* main signals each thread right after creating it */
static long off;       /* &tv - thread pointer, the same in every thread */
static pthread_key_t key;

static volatile int handled, late, afterdtor, bad, badstart;
static volatile uintptr_t badval[NBAD], badtp[NBAD];
static volatile int badstage[NBAD];
static volatile int dtors, dtorok;

static void handler(int sig, siginfo_t *info, void *ctx) {
	uintptr_t v = tpword(off), t = tp();
	int st = stage;

	(void)sig;
	(void)info;
	(void)ctx;
	handled++;
	if (st == RETURNED || st == DTORDONE)
		late++;
	if (st == DTORDONE)
		afterdtor++;
	if (v != 0 && v != MAGIC) {
		int k = bad++;
		if (st == STARTING)
			badstart++;
		if (k < NBAD) {
			badval[k] = v;
			badtp[k] = t;
			badstage[k] = st;
		}
	}
}

/* on_segv reports a fault in the handler and ends the child. It uses only
 * write and _exit, because the thread's TLS may be unusable. */
static void on_segv(int sig, siginfo_t *info, void *ctx) {
	static const char hex[] = "0123456789abcdef";
	char buf[192] = "  handler faulted: SIGSEGV at address 0x";
	int n = strlen(buf), i, st = stage;
	uintptr_t a = (uintptr_t)info->si_addr;
	const char *s;

	(void)sig;
	(void)ctx;
	for (i = 60; i >= 0; i -= 4)
		buf[n++] = hex[(a >> i) & 15];
	memcpy(buf + n, ", stage ", 8);
	n += 8;
	buf[n++] = "0123456789"[st % 10];
	buf[n++] = ' ';
	buf[n++] = '(';
	s = st >= STARTING && st <= JOINED ? stagenames[st] : "?";
	while (*s && n < (int)sizeof buf - 3)
		buf[n++] = *s++;
	buf[n++] = ')';
	buf[n++] = '\n';
	write(1, buf, n);
	_exit(4);
}

static void dtor(void *p) {
	(void)p;
	dtors++;
	if (tv == MAGIC)
		dtorok++;
	if (mode_block) {
		sigset_t all;
		sigfillset(&all);
		pthread_sigmask(SIG_SETMASK, &all, NULL);
	}
	stage = DTORDONE;
}

static void *thread(void *arg) {
	sigset_t s;

	(void)arg;
	tv = MAGIC;
	pthread_setspecific(key, (void *)1);
	if (mode_proc) {
		sigemptyset(&s);
		sigaddset(&s, SIGUSR1);
		pthread_sigmask(SIG_UNBLOCK, &s, NULL);
	}
	stage = RUNNING;
	sched_yield();
	stage = RETURNED;
	return NULL;
}

/* sender signals the process or the current thread. It signals the thread
 * once it runs its start routine and until it is joined. In the start
 * case, it signals the thread only before the start routine runs. */
static void *sender(void *arg) {
	(void)arg;
	while (!done) {
		if (mode_proc)
			kill(getpid(), SIGUSR1);
		else {
			pthread_mutex_lock(&curmu);
			if (have && (mode_start ? stage == STARTING : stage >= RUNNING))
				pthread_kill(cur, SIGUSR1);
			pthread_mutex_unlock(&curmu);
		}
		sched_yield();
	}
	return NULL;
}

static void *getoff(void *arg) {
	(void)arg;
	off = (long)((uintptr_t)&tv - tp());
	return NULL;
}

static void on_alarm(int sig) {
	char buf[128];
	int n = snprintf(buf, sizeof buf, "  timed out after %d s at thread %d of %d (stage %d)\n", LIMIT, iter,
			 nthreads, stage);
	(void)sig;
	write(1, buf, n);
	_exit(3);
}

static const char *sym(uintptr_t v) {
	static char buf[NBAD][160];
	static int k;
	Dl_info di;
	char *b = buf[k++ % NBAD];
	const char *f;

	b[0] = 0;
	if (dladdr((void *)v, &di) && di.dli_fname != NULL) {
		f = strrchr(di.dli_fname, '/') ? strrchr(di.dli_fname, '/') + 1 : di.dli_fname;
		if (di.dli_sname != NULL)
			snprintf(b, 160, " (%s+%lu in %s)", di.dli_sname, (unsigned long)(v - (uintptr_t)di.dli_saddr), f);
		else
			snprintf(b, 160, " (in %s)", f);
	}
	return b;
}

/* run is the child: n threads, each signalled as the case says. */
static int run(int n, int proc, int block, int start) {
	struct sigaction sa;
	struct rlimit rl = {0, 0};
	sigset_t s;
	pthread_t snd, t;
	int i;

	setrlimit(RLIMIT_CORE, &rl);
	nthreads = n;
	mode_proc = proc;
	mode_block = block;
	mode_start = start;
	pthread_create(&t, NULL, getoff, NULL);
	pthread_join(t, NULL);
	signal(SIGALRM, on_alarm);
	alarm(LIMIT);
	memset(&sa, 0, sizeof sa);
	sa.sa_flags = SA_SIGINFO;
	sigemptyset(&sa.sa_mask);
	sa.sa_sigaction = handler;
	sigaction(SIGUSR1, &sa, NULL);
	sa.sa_sigaction = on_segv;
	sigaction(SIGSEGV, &sa, NULL);
	pthread_key_create(&key, dtor);
	if (proc) {
		/* Only the running thread leaves SIGUSR1 unblocked. main and
		 * the sender block it, and every thread starts with the mask
		 * of main. */
		sigemptyset(&s);
		sigaddset(&s, SIGUSR1);
		pthread_sigmask(SIG_BLOCK, &s, NULL);
	}
	pthread_create(&snd, NULL, sender, NULL);
	for (i = 0; i < n; i++) {
		iter = i;
		stage = STARTING;
		pthread_mutex_lock(&curmu);
		if (pthread_create(&t, NULL, thread, NULL) != 0) {
			printf("  pthread_create failed\n");
			return 2;
		}
		cur = t;
		have = 1;
		if (start)
			pthread_kill(t, SIGUSR1);
		pthread_mutex_unlock(&curmu);
		pthread_join(t, NULL);
		pthread_mutex_lock(&curmu);
		have = 0;
		stage = JOINED;
		pthread_mutex_unlock(&curmu);
	}
	done = 1;
	pthread_join(snd, NULL);
	alarm(0);

	printf("  %d threads; key destructor ran %d times, saw tv intact %d times%s\n", n, dtors, dtorok,
	       block ? ", blocked every signal" : "");
	printf("  handler runs: %d in all, %d after the start routine returned, %d of them after the key destructor\n",
	       handled, late, afterdtor);
	printf("  handler read a wrong tv at TP%+ld: %d times, %d of them before the start routine ran\n", off, bad,
	       badstart);
	for (i = 0; i < bad && i < NBAD; i++)
		printf("    read %#lx%s, thread pointer %#lx, %s\n", (unsigned long)badval[i], sym(badval[i]),
		       (unsigned long)badtp[i], stagenames[badstage[i]]);
	fflush(stdout);
	return 0;
}

int main(int argc, char **argv) {
	static const struct {
		int proc, block, start;
		const char *what;
	} cases[] = {
		{0, 0, 0, "pthread_kill(thread, SIGUSR1) in a loop while the thread runs and exits"},
		{1, 0, 0, "kill(getpid(), SIGUSR1) in a loop, only the running thread leaves SIGUSR1 unblocked"},
		{0, 1, 0, "as (1), and the key destructor blocks every signal"},
		{1, 1, 0, "as (2), and the key destructor blocks every signal"},
		{0, 1, 1, "pthread_kill(thread, SIGUSR1) right after pthread_create and in a loop until the start routine runs; the key destructor blocks every signal"},
	};
	int n = argc > 1 ? atoi(argv[1]) : DEFTHREADS;
	int c, failed = 0;

	setvbuf(stdout, NULL, _IOLBF, 0);
	printf("%d threads per case, at most %d s per case\n", n, LIMIT);
	for (c = 0; c < 5; c++) {
		int fd[2], st;
		pid_t pid;
		char line[512];
		FILE *f;
		int r_after = -1, r_bad = -1, r_badstart = -1, r_dt = -1, r_dtok = -1, r_n = -1, fault = -1;

		printf("(%d) %s:\n", c + 1, cases[c].what);
		if (cases[c].start)
#if defined(__aarch64__)
			printf("  expected: the handler faults or reads a wrong value before the start routine runs\n");
#else
			printf("  expected: nothing required on x86_64 (reported only)\n");
#endif
		else if (!cases[c].block)
			printf("  expected: the handler runs after the key destructor and faults or reads a wrong value\n");
		else
			printf("  expected: no handler runs after the key destructor, no wrong value\n");
		if (pipe(fd) != 0)
			return 2;
		pid = fork();
		if (pid == 0) {
			close(fd[0]);
			dup2(fd[1], 1);
			_exit(run(n, cases[c].proc, cases[c].block, cases[c].start));
		}
		close(fd[1]);
		f = fdopen(fd[0], "r");
		while (fgets(line, sizeof line, f) != NULL) {
			char *p;
			fputs(line, stdout);
			sscanf(line, "  %d threads; key destructor ran %d times, saw tv intact %d times", &r_n, &r_dt, &r_dtok);
			sscanf(line, "  handler runs: %*d in all, %*d after the start routine returned, %d of them", &r_after);
			sscanf(line, "  handler read a wrong tv at TP%*d: %d times, %d of them", &r_bad, &r_badstart);
			if (strncmp(line, "  handler faulted", 17) == 0 && (p = strstr(line, ", stage ")) != NULL)
				fault = atoi(p + 8);
		}
		fclose(f);
		waitpid(pid, &st, 0);
		if (WIFSIGNALED(st))
			printf("  child killed by signal %d\n", WTERMSIG(st));
		else
			printf("  child exit status %d\n", WEXITSTATUS(st));
		if (WIFEXITED(st) && WEXITSTATUS(st) == 4 && fault >= 0) {
			/* The handler faulted reading tv. */
			if (cases[c].start ? fault != STARTING : cases[c].block || fault < RETURNED) {
				printf("  FACT DIFFERS: a fault at stage %d (%s)\n", fault,
				       fault >= STARTING && fault <= JOINED ? stagenames[fault] : "?");
				failed = 1;
			}
			continue;
		}
		if (!WIFEXITED(st) || WEXITSTATUS(st) != 0) {
			printf("  FACT DIFFERS: the child did not finish\n");
			failed = 1;
			continue;
		}
		if (r_dt != r_n || r_dtok != r_n) {
			printf("  FACT DIFFERS: the key destructor did not run with tv intact on every thread\n");
			failed = 1;
		}
		if (cases[c].start) {
#if defined(__aarch64__)
			if (r_badstart <= 0) {
				printf("  FACT DIFFERS: no handler faulted or read a wrong value before the start routine ran\n");
				failed = 1;
			}
#endif
		} else if (!cases[c].block) {
			if (r_after <= 0 || r_bad <= 0) {
				printf("  FACT DIFFERS: no handler ran after the key destructor and read a wrong value\n");
				failed = 1;
			}
		} else if (r_after != 0 || r_bad != 0) {
			printf("  FACT DIFFERS: a handler ran after the key destructor blocked every signal, or read a wrong value\n");
			failed = 1;
		}
	}
	printf("result: %s\n", failed ? "DIFFERS" : "as stated");
	return failed;
}
