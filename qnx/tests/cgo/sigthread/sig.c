#include <devctl.h>
#include <errno.h>
#include <fcntl.h>
#include <pthread.h>
#include <semaphore.h>
#include <signal.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/procfs.h>
#include <sys/resource.h>
#include <sys/states.h>
#include <unistd.h>

#include "_cgo_export.h"
#include "sig.h"

// ---- handlers installed before the Go runtime starts ----

int ctor_installed;
volatile int usr2_count;
volatile unsigned usr2_tid;
volatile int segv_count;
volatile unsigned segv_tid;

// trap is one page that touch_trap makes PROT_NONE and then writes to. A
// SIGSEGV handler that recognizes the address makes it writable again,
// and the write is restarted.
static char *trap;
static long pagesz;

static int on_trap(siginfo_t *info) {
	char *a = info->si_addr;
	if (trap == NULL || a < trap || a >= trap + pagesz)
		return 0;
	mprotect(trap, pagesz, PROT_READ | PROT_WRITE);
	return 1;
}

static void ctor_usr2(int sig, siginfo_t *info, void *ctx) {
	usr2_count++;
	usr2_tid = (unsigned)pthread_self();
}

static void ctor_segv(int sig, siginfo_t *info, void *ctx) {
	if (on_trap(info)) {
		segv_count++;
		segv_tid = (unsigned)pthread_self();
		return;
	}
	// Not the trap page. Let the fault happen again with the default
	// action.
	signal(SIGSEGV, SIG_DFL);
}

// setup runs before the Go runtime starts, because crt1.o runs the
// constructors before main. With SIGTHREAD_HANDLERS set, it installs C
// handlers for SIGUSR2 and SIGSEGV. Go then replaces them with its own
// handlers and keeps them for forwarding. setup also blocks SIGWINCH, so
// that every thread the runtime starts blocks it too.
__attribute__((constructor)) static void setup(void) {
	struct sigaction sa;
	sigset_t s;

	pagesz = sysconf(_SC_PAGESIZE);
	trap = mmap(NULL, pagesz, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANON, -1, 0);
	if (trap == MAP_FAILED)
		trap = NULL;
	if (getenv("SIGTHREAD_HANDLERS") == NULL)
		return;
	memset(&sa, 0, sizeof sa);
	sa.sa_flags = SA_SIGINFO;
	sigemptyset(&sa.sa_mask);
	sa.sa_sigaction = ctor_usr2;
	sigaction(SIGUSR2, &sa, NULL);
	sa.sa_sigaction = ctor_segv;
	sigaction(SIGSEGV, &sa, NULL);
	sigemptyset(&s);
	sigaddset(&s, SIGWINCH);
	sigprocmask(SIG_BLOCK, &s, NULL);
	ctor_installed = 1;
}

// touch_trap makes the trap page PROT_NONE and writes to it. It returns 1
// if the write went through, that is if a SIGSEGV handler made the page
// writable again.
int touch_trap(void) {
	if (trap == NULL)
		return 0;
	mprotect(trap, pagesz, PROT_NONE);
	*(volatile char *)trap = 7;
	return *(volatile char *)trap == 7;
}

// ---- a handler installed after the Go runtime started ----

volatile int later_count, later_onstack, later_chained;
volatile unsigned later_tid;
static struct sigaction go_segv;

// later_segv handles faults on the trap page. It passes every other
// SIGSEGV to the handler it replaced, which is Go's, as a C library must
// do for faults in Go code.
static void later_segv(int sig, siginfo_t *info, void *ctx) {
	stack_t cur;

	if (on_trap(info)) {
		later_count++;
		later_tid = (unsigned)pthread_self();
		if (sigaltstack(NULL, &cur) == 0 && (cur.ss_flags & SS_ONSTACK))
			later_onstack++;
		return;
	}
	later_chained++;
	if (go_segv.sa_flags & SA_SIGINFO)
		go_segv.sa_sigaction(sig, info, ctx);
	else if (go_segv.sa_handler != SIG_DFL && go_segv.sa_handler != SIG_IGN)
		go_segv.sa_handler(sig);
	else
		signal(SIGSEGV, SIG_DFL);
}

int install_later(void) {
	struct sigaction sa;

	memset(&sa, 0, sizeof sa);
	sa.sa_flags = SA_SIGINFO | SA_ONSTACK;
	sigfillset(&sa.sa_mask);
	sa.sa_sigaction = later_segv;
	return sigaction(SIGSEGV, &sa, &go_segv) == 0 ? 0 : errno;
}

int restore_go_segv(void) {
	return sigaction(SIGSEGV, &go_segv, NULL) == 0 ? 0 : errno;
}

// ---- small helpers ----

void get_alt(struct altinfo *a) {
	stack_t st;

	memset(&st, 0, sizeof st);
	sigaltstack(NULL, &st);
	a->flags = st.ss_flags;
	a->sp = (uintptr_t)st.ss_sp;
	a->size = st.ss_size;
}

// usr2_is_ctor reports whether the constructor's SIGUSR2 handler is the
// installed one. The runtime forwards a signal to a non-Go thread by
// installing the old handler for a moment and raising the signal again.
int usr2_is_ctor(void) {
	struct sigaction sa;

	sigaction(SIGUSR2, NULL, &sa);
	return (sa.sa_flags & SA_SIGINFO) && sa.sa_sigaction == ctor_usr2;
}

int raise_here(int sig) {
	return pthread_kill(pthread_self(), sig);
}

int kill_process(int sig) {
	return kill(getpid(), sig) == 0 ? 0 : errno;
}

unsigned self_tid(void) {
	return (unsigned)pthread_self();
}

// no_core sets RLIMIT_CORE to 0, so that a crash on purpose leaves no
// core file.
void no_core(void) {
	struct rlimit rl = {0, 0};
	setrlimit(RLIMIT_CORE, &rl);
}

void segv_here(void) {
	*(volatile int *)(uintptr_t)8 = 1;
}

// ---- C threads that take commands ----

#define NTHR 32
#define ALTSZ (64 * 1024)

struct cthr {
	pthread_t t;
	unsigned tid;
	int ownstack;
	void *ss;
	sem_t cmd, ack;
	volatile int op, arg, result, eintr, release;
	volatile int posts, taken, other, last_r, last_errno, kill_state;
	struct altinfo alt;
};

// thread_state returns the state of thread tid of this process, as a
// STATE_* value of <sys/states.h>. It asks the process manager
// (DCMD_PROC_TIDSTATUS). On failure it returns -1 with errno set.
int thread_state(unsigned tid) {
	static int fd = -1;
	procfs_status st;
	int e;

	if (fd < 0 && (fd = open("/proc/self/ctl", O_RDONLY)) < 0)
		return -1;
	memset(&st, 0, sizeof st);
	st.tid = tid;
	if ((e = devctl(fd, DCMD_PROC_TIDSTATUS, &st, sizeof st, NULL)) != EOK) {
		errno = e;
		return -1;
	}
	if ((unsigned)st.tid != tid) { // no such thread, this is the next one's status
		errno = ESRCH;
		return -1;
	}
	return st.state;
}

static struct cthr thr[NTHR];
static int nthr;

static void *cthr_main(void *v) {
	struct cthr *c = v;
	sigset_t none;
	stack_t ss;

	c->tid = (unsigned)pthread_self();
	// The thread is created from a thread of the Go runtime. Take no
	// part of its signal mask.
	sigemptyset(&none);
	pthread_sigmask(SIG_SETMASK, &none, NULL);
	if (c->ownstack) {
		c->ss = mmap(NULL, ALTSZ, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANON, -1, 0);
		memset(&ss, 0, sizeof ss);
		ss.ss_sp = c->ss;
		ss.ss_size = ALTSZ;
		sigaltstack(&ss, NULL);
	}
	sem_post(&c->ack);
	for (;;) {
		int r;
		while ((r = sem_wait(&c->cmd)) != 0) {
			int e = errno;
			c->last_r = r;
			c->last_errno = e;
			if (e == EINTR)
				c->eintr++;
			else
				c->other++;
		}
		c->taken++;
		switch (c->op) {
		case OP_GO:
			goCallback(c - thr, c->arg);
			break;
		case OP_TOUCH:
			c->result = touch_trap();
			break;
		case OP_ALT:
			get_alt(&c->alt);
			break;
		case OP_DROPALT:
			memset(&ss, 0, sizeof ss);
			ss.ss_flags = SS_DISABLE;
			c->result = sigaltstack(&ss, NULL);
			mprotect(c->ss, ALTSZ, PROT_NONE);
			break;
		case OP_SEGV:
			segv_here();
			break;
		case OP_SPIN:
			while (!c->release)
				;
			c->release = 0;
			break;
		case OP_EXIT:
			sem_post(&c->ack);
			return NULL;
		}
		sem_post(&c->ack);
	}
}

static int semwait(sem_t *s) {
	while (sem_wait(s) != 0)
		if (errno != EINTR)
			return errno;
	return 0;
}

// cthr_new starts a C thread and returns its index or -1. If ownstack is
// set, the thread allocates and sets an alternate signal stack.
int cthr_new(int ownstack) {
	struct cthr *c;

	if (nthr == NTHR)
		return -1;
	c = &thr[nthr];
	memset(c, 0, sizeof *c);
	c->ownstack = ownstack;
	sem_init(&c->cmd, 0, 0);
	sem_init(&c->ack, 0, 0);
	if (pthread_create(&c->t, NULL, cthr_main, c) != 0)
		return -1;
	semwait(&c->ack);
	return nthr++;
}

int cthr_post(int id, int op, int arg) {
	thr[id].op = op;
	thr[id].arg = arg;
	thr[id].posts++;
	return sem_post(&thr[id].cmd);
}

int cthr_wait(int id) { return semwait(&thr[id].ack); }

int cthr_do(int id, int op, int arg) {
	cthr_post(id, op, arg);
	return cthr_wait(id);
}

unsigned cthr_tid(int id) { return thr[id].tid; }
int cthr_eintr(int id) { return thr[id].eintr; }
int cthr_result(int id) { return thr[id].result; }
struct altinfo cthr_alt(int id) { return thr[id].alt; }
uintptr_t cthr_ownstack(int id) { return (uintptr_t)thr[id].ss; }

// cthr_blocked reports whether the thread is blocked on a semaphore. Once
// cthr_new or cthr_do has returned, that is the sem_wait for its next
// command.
int cthr_blocked(int id) { return thread_state(thr[id].tid) == STATE_SEM; }

// cthr_note records the thread's state as the one at the next signal
// (struct waitinfo's kill_state).
void cthr_note(int id) { thr[id].kill_state = thread_state(thr[id].tid); }

int cthr_kill(int id, int sig) {
	cthr_note(id);
	return pthread_kill(thr[id].t, sig);
}

void cthr_waitinfo(int id, struct waitinfo *w) {
	struct cthr *c = &thr[id];

	w->posts = c->posts;
	w->taken = c->taken;
	w->eintr = c->eintr;
	w->other = c->other;
	w->last_r = c->last_r;
	w->last_errno = c->last_errno;
	w->kill_state = c->kill_state;
	w->state = thread_state(c->tid);
}

void cthr_release(int id) { thr[id].release = 1; }

// cthr_mark fills the alternate stack that the thread allocated with a
// pattern. cthr_marked reports whether the pattern is intact, that is,
// whether no signal handler has run on that stack since.
void cthr_mark(int id) { memset(thr[id].ss, 0xa5, ALTSZ); }

int cthr_marked(int id) {
	unsigned char *p = thr[id].ss;
	size_t i;

	for (i = 0; i < ALTSZ; i++)
		if (p[i] != 0xa5)
			return 0;
	return 1;
}

int cthr_join(int id) {
	cthr_post(id, OP_EXIT, 0);
	return pthread_join(thr[id].t, NULL);
}
