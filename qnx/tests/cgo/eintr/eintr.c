// C side of the eintr program. It holds:
//   - the calls that the program counts
//   - the helper threads that make the waiting calls complete
//   - a signal sender
//   - the probe handler
//   - the cost loops
#include "eintr.h"

#include <arpa/inet.h>
#include <errno.h>
#include <fcntl.h>
#include <netdb.h>
#include <netinet/in.h>
#include <netinet/tcp.h>
#include <poll.h>
#include <pthread.h>
#include <semaphore.h>
#include <signal.h>
#include <spawn.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/neutrino.h>
#include <sys/select.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/sysctl.h>
#include <sys/wait.h>
#include <time.h>
#include <unistd.h>

// ---- Child processes ----------------------------------------------------

// The program starts itself as a child process. With QNX8GO_EINTR_CHILD
// set, a constructor ends the child before the Go runtime starts. The
// value "exit" ends it immediately, and "sleep:NS" after NS nanoseconds.
__attribute__((constructor)) static void child_ctor(void) {
	const char *e = getenv("QNX8GO_EINTR_CHILD");
	if (e == NULL)
		return;
	if (strncmp(e, "sleep:", 6) == 0) {
		long long ns = strtoll(e + 6, NULL, 10);
		struct timespec ts = {ns / 1000000000, ns % 1000000000}, rem;
		while (nanosleep(&ts, &rem) != 0 && errno == EINTR)
			ts = rem;
	}
	_exit(0);
}

// ---- Time ----------------------------------------------------------------

int64_t now_ns(void) {
	struct timespec t;
	clock_gettime(CLOCK_MONOTONIC, &t);
	return (int64_t)t.tv_sec * 1000000000 + t.tv_nsec;
}

int64_t proc_cpu_ns(void) {
	struct timespec t;
	if (clock_gettime(CLOCK_PROCESS_CPUTIME_ID, &t) != 0)
		return -1;
	return (int64_t)t.tv_sec * 1000000000 + t.tv_nsec;
}

static void sleepns(int64_t ns) {
	struct timespec ts = {ns / 1000000000, ns % 1000000000}, rem;
	while (nanosleep(&ts, &rem) != 0 && errno == EINTR)
		ts = rem;
}

static struct timespec realtime_after(int64_t ns) {
	struct timespec t;
	clock_gettime(CLOCK_REALTIME, &t);
	int64_t v = (int64_t)t.tv_nsec + ns;
	t.tv_sec += v / 1000000000;
	t.tv_nsec = v % 1000000000;
	return t;
}

// ---- Signal sets -----------------------------------------------------------

// maskset is the set that a remedy blocks. It holds every signal except
// those the kernel sends for a fault in the thread itself, which must not
// be blocked.
static sigset_t maskset, allset;

void eintr_init(void) {
	sigfillset(&allset);
	sigfillset(&maskset);
	sigdelset(&maskset, SIGSEGV);
	sigdelset(&maskset, SIGBUS);
	sigdelset(&maskset, SIGFPE);
	sigdelset(&maskset, SIGILL);
	sigdelset(&maskset, SIGTRAP);
	sigdelset(&maskset, SIGSYS);
}

// Create a thread with every signal blocked, so that it never takes a
// signal meant for the process.
static int thread_blocked(pthread_t *t, void *(*fn)(void *), void *arg) {
	sigset_t old;
	pthread_sigmask(SIG_BLOCK, &allset, &old);
	int r = pthread_create(t, NULL, fn, arg);
	pthread_sigmask(SIG_SETMASK, &old, NULL);
	return r;
}

// ---- Names -----------------------------------------------------------------

static const char *calls[NCALLS] = {
	"open", "fstat", "read", "lseek", "write", "close",
	"write(pipe)", "read(pipe)", "write(socketpair)", "read(socketpair)",
	"fopen", "fgets", "fclose", "getaddrinfo", "malloc(1MB)", "MsgSend", "posix_spawn",
	"read(pipe, waits)", "nanosleep", "sem_timedwait", "poll", "select", "accept4",
	"recv", "waitpid", "pthread_mutex_lock", "pthread_cond_timedwait", "MsgSend(waits)",
};

static const char *ops[NOPS] = {
	"file", "pipe", "socketpair", "stdio", "getaddrinfo", "malloc", "msgsend",
	"pipewait", "nanosleep", "semwait", "poll", "select", "accept4",
	"recv", "waitpid", "mutex", "cond", "msgwait",
};

// The first call of each operation and its number of calls.
static const int opcalls[NOPS][2] = {
	{C_OPEN, 6}, {C_PIPE_W, 2}, {C_SP_W, 2}, {C_FOPEN, 3}, {C_GAI, 1}, {C_MALLOC, 1},
	{C_MSGSEND, 1}, {C_PIPE_WAIT, 1}, {C_NANOSLEEP, 1}, {C_SEMWAIT, 1}, {C_POLL, 1},
	{C_SELECT, 1}, {C_ACCEPT, 1}, {C_RECV, 1}, {C_SPAWN, 0}, {C_MUTEX, 1},
	{C_CONDWAIT, 1}, {C_MSGSEND_WAIT, 1},
};

#define ERRNO(x) {x, #x}
static const struct {
	int e;
	const char *name;
} errnos[] = {
	ERRNO(EPERM), ERRNO(ENOENT), ERRNO(ESRCH), ERRNO(EINTR), ERRNO(EIO), ERRNO(ENXIO),
	ERRNO(E2BIG), ERRNO(ENOEXEC), ERRNO(EBADF), ERRNO(ECHILD), ERRNO(EAGAIN), ERRNO(ENOMEM),
	ERRNO(EACCES), ERRNO(EFAULT), ERRNO(EBUSY), ERRNO(EEXIST), ERRNO(EXDEV), ERRNO(ENODEV),
	ERRNO(ENOTDIR), ERRNO(EISDIR), ERRNO(EINVAL), ERRNO(ENFILE), ERRNO(EMFILE), ERRNO(ENOTTY),
	ERRNO(ETXTBSY), ERRNO(EFBIG), ERRNO(ENOSPC), ERRNO(ESPIPE), ERRNO(EROFS), ERRNO(EMLINK),
	ERRNO(EPIPE), ERRNO(EDOM), ERRNO(ERANGE), ERRNO(EDEADLK), ERRNO(ENAMETOOLONG), ERRNO(ENOLCK),
	ERRNO(ENOSYS), ERRNO(ENOTEMPTY), ERRNO(ELOOP), ERRNO(ENOMSG), ERRNO(EIDRM), ERRNO(ENODATA),
	ERRNO(ETIME), ERRNO(EREMCHG), ERRNO(ENOBUFS), ERRNO(EADDRINUSE), ERRNO(EADDRNOTAVAIL),
	ERRNO(ECONNREFUSED), ERRNO(ECONNRESET), ERRNO(ECONNABORTED), ERRNO(ENOTCONN),
	ERRNO(ENOTSOCK), ERRNO(EOPNOTSUPP), ERRNO(ENOTSUP), ERRNO(ETIMEDOUT), ERRNO(EHOSTUNREACH),
	ERRNO(ENETDOWN), ERRNO(ENETUNREACH), ERRNO(EINPROGRESS), ERRNO(EALREADY), ERRNO(EOVERFLOW),
	ERRNO(ECANCELED), ERRNO(EOWNERDEAD), ERRNO(ENOTRECOVERABLE), ERRNO(EBADMSG), ERRNO(EPROTO),
	ERRNO(EMSGSIZE), ERRNO(ESHUTDOWN), ERRNO(ENOTUNIQ),
};

const char *errno_name(int e) {
	for (size_t i = 0; i < sizeof errnos / sizeof errnos[0]; i++)
		if (errnos[i].e == e)
			return errnos[i].name;
	return NULL;
}

int open_sockets(void) {
	int n = -1;
	size_t len = sizeof n;
	if (sysctlbyname("kern.ipc.numopensockets", &n, &len, NULL, 0) != 0 || len != sizeof n)
		return -1;
	return n;
}

const char *call_name(int c) { return c >= 0 && c < NCALLS ? calls[c] : "?"; }
const char *op_name(int op) { return op >= 0 && op < NOPS ? ops[op] : "?"; }
int op_first_call(int op) { return opcalls[op][0]; }
int op_ncalls(int op) { return op == OP_WAITPID ? 2 : opcalls[op][1]; }

// ---- Workers -----------------------------------------------------------

struct wk {
	int op;
	int64_t delay;
	struct cnt c[NCALLS];
	char last[NCALLS]; // the last call of each kind failed with EINTR
	int bad; // an unexpected error in the current operation

	char path[512];   // file with a line of text
	char self[512];   // this program
	int p[2];         // pipe
	int sp[2];        // socket pair
	int empty[2];     // pipe nothing is written to (poll, select)
	int lsn;          // listener (accept)
	struct sockaddr_in lsin;
	int conn[2];      // connected TCP sockets (recv), [0] worker's, [1] helper's
	sem_t sem;        // never posted (sem_timedwait)
	// The mutex and condition variable of the mutex and cond operations.
	// They are replaced by new ones when an unexpected error leaves the
	// mutex in a state that its user cannot undo (see newsync).
	pthread_mutex_t *volatile mu;
	pthread_cond_t *volatile cv;
	int chid, coid;   // channel served by srv, and the connection to it

	// The helper thread does what op needs delay ns after each request.
	pthread_t helper, srv;
	int hashelper, hassrv;
	sem_t req, held;
	volatile int stop;
	int hsock;        // the helper's connected socket (accept)

	// For the watchdog, since is the time when the thread thr entered a
	// call that waits for the helper or server. It is 0 outside such a
	// call. kicked says that the watchdog signalled the thread.
	volatile int64_t since;
	volatile pthread_t thr;
	volatile int kicked;
};

static int fail(char *err, int errlen, const char *what) {
	snprintf(err, errlen, "%s: %s", what, strerror(errno));
	return -1;
}

// ---- Watchdog --------------------------------------------------------------

// A thread that waits in a call for more than its delay and LOSTMS is
// sent SIGWD, so that the call returns and the run goes on. The program
// does not otherwise use SIGWD, and the runtime's handler ignores it.
// Such calls are counted as stuck.
#define LOSTMS 2000
#define SIGWD (SIGRTMIN + 4)
#define NWD 64
static pthread_mutex_t wdmu = PTHREAD_MUTEX_INITIALIZER;
static struct wk *wdlist[NWD];
static pthread_t wdthr;
static int wdstarted;

static void *watchdog(void *a) {
	for (;;) {
		sleepns(100000000);
		pthread_mutex_lock(&wdmu);
		for (int i = 0; i < NWD; i++) {
			struct wk *w = wdlist[i];
			if (w == NULL)
				continue;
			int64_t s = w->since;
			if (s != 0 && !w->kicked && now_ns() - s > w->delay + (int64_t)LOSTMS * 1000000) {
				w->kicked = 1;
				pthread_kill(w->thr, SIGWD);
			}
		}
		pthread_mutex_unlock(&wdmu);
	}
	return a;
}

static void wd_add(struct wk *w) {
	pthread_mutex_lock(&wdmu);
	if (!wdstarted)
		wdstarted = thread_blocked(&wdthr, watchdog, NULL) == 0;
	for (int i = 0; i < NWD; i++)
		if (wdlist[i] == NULL) {
			wdlist[i] = w;
			break;
		}
	pthread_mutex_unlock(&wdmu);
}

static void wd_del(struct wk *w) {
	pthread_mutex_lock(&wdmu);
	for (int i = 0; i < NWD; i++)
		if (wdlist[i] == w)
			wdlist[i] = NULL;
	pthread_mutex_unlock(&wdmu);
}

// Run a call that waits for a helper or server under the watchdog.
#define WATCHED(w, expr)                         \
	({                                       \
		(w)->thr = pthread_self();       \
		(w)->since = now_ns();           \
		long _r = (long)(expr);          \
		int _e = errno;                  \
		(w)->since = 0;                  \
		errno = _e;                      \
		_r;                              \
	})

static void *helper(void *a) {
	struct wk *w = a;
	for (;;) {
		while (sem_wait(&w->req) != 0)
			;
		if (w->stop)
			break;
		switch (w->op) {
		case OP_PIPEWAIT:
			sleepns(w->delay);
			while (write(w->p[1], "x", 1) < 0 && errno == EINTR)
				;
			break;
		case OP_ACCEPT: {
			if (w->hsock >= 0)
				close(w->hsock);
			sleepns(w->delay);
			int s = socket(AF_INET, SOCK_STREAM | SOCK_CLOEXEC, 0);
			if (s >= 0 && connect(s, (struct sockaddr *)&w->lsin, sizeof w->lsin) != 0) {
				close(s);
				s = -1;
			}
			w->hsock = s;
			break;
		}
		case OP_RECV:
			sleepns(w->delay);
			while (send(w->conn[1], "x", 1, 0) < 0 && errno == EINTR)
				;
			break;
		case OP_MUTEX: {
			pthread_mutex_t *mu = w->mu;
			pthread_mutex_lock(mu);
			sem_post(&w->held);
			sleepns(w->delay);
			pthread_mutex_unlock(mu);
			break;
		}
		}
	}
	return NULL;
}

// newsync gives w a new mutex and condition variable. The mutex is error
// checking. After an unexpected error from pthread_mutex_lock or
// pthread_cond_timedwait, an unlock tells whether the thread held the
// mutex and releases it. The unlock returns 0 when the thread held it. If
// the unlock fails too, the state of the mutex is not known. It may stay
// locked by a thread that no longer uses it, which would block the helper
// and the worker for good. So the old mutex and condition variable are
// abandoned and new ones are made. An abandoned pair stays allocated and
// is never used again.
static void newsync(struct wk *w) {
	pthread_mutexattr_t ma;
	pthread_mutex_t *mu = malloc(sizeof *mu);
	pthread_cond_t *cv = malloc(sizeof *cv);
	pthread_mutexattr_init(&ma);
	pthread_mutexattr_settype(&ma, PTHREAD_MUTEX_ERRORCHECK);
	pthread_mutex_init(mu, &ma);
	pthread_mutexattr_destroy(&ma);
	pthread_cond_init(cv, NULL);
	w->mu = mu;
	w->cv = cv;
}

// syncerr runs after an unexpected error of call, which is C_MUTEX or
// C_CONDWAIT. It releases the mutex if this thread holds it, and abandons
// the mutex otherwise.
static void syncerr(struct wk *w, int call) {
	if (pthread_mutex_unlock(w->mu) == 0)
		w->c[call].held++;
	else {
		w->c[call].abandoned++;
		newsync(w);
	}
}

// server serves MsgSend. It replies immediately for msgsend and after the
// delay for msgwait. Its channel is made with no flags, like the channel
// of a simple server. Without _NTO_CHF_UNBLOCK, a signal unblocks a
// reply-blocked client immediately.
static void *server(void *a) {
	struct wk *w = a;
	for (;;) {
		int64_t msg;
		int rcvid = MsgReceive(w->chid, &msg, sizeof msg, NULL);
		if (rcvid <= 0)
			continue;
		if (msg == 0) { // stop
			MsgReply(rcvid, EOK, &msg, sizeof msg);
			break;
		}
		if (w->op == OP_MSGWAIT)
			sleepns(w->delay);
		MsgReply(rcvid, EOK, &msg, sizeof msg); // ESRCH if the client gave up
	}
	return NULL;
}

struct wk *wk_new(int op, const char *dir, const char *self, int64_t delay, char *err, int errlen) {
	struct wk *w = calloc(1, sizeof *w);
	w->op = op;
	w->delay = delay;
	w->hsock = -1;
	w->p[0] = w->p[1] = w->sp[0] = w->sp[1] = w->empty[0] = w->empty[1] = -1;
	w->lsn = w->conn[0] = w->conn[1] = -1;
	w->chid = w->coid = -1;
	snprintf(w->path, sizeof w->path, "%s/eintr.%s", dir, ops[op]);
	snprintf(w->self, sizeof w->self, "%s", self);
	switch (op) {
	case OP_FILE:
	case OP_STDIO: {
		int fd = open(w->path, O_CREAT | O_TRUNC | O_WRONLY | O_CLOEXEC, 0644);
		if (fd < 0)
			return fail(err, errlen, "create file"), NULL;
		const char line[] = "a line of text, 32 bytes long..\n";
		if (write(fd, line, sizeof line - 1) != sizeof line - 1)
			return fail(err, errlen, "write file"), NULL;
		close(fd);
		break;
	}
	case OP_PIPE:
	case OP_PIPEWAIT:
		if (pipe2(w->p, O_CLOEXEC) != 0)
			return fail(err, errlen, "pipe"), NULL;
		break;
	case OP_SOCKPAIR:
		if (socketpair(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC, 0, w->sp) != 0)
			return fail(err, errlen, "socketpair"), NULL;
		break;
	case OP_POLL:
	case OP_SELECT:
		if (pipe2(w->empty, O_CLOEXEC) != 0)
			return fail(err, errlen, "pipe"), NULL;
		break;
	case OP_ACCEPT:
	case OP_RECV: {
		socklen_t len = sizeof w->lsin;
		w->lsn = socket(AF_INET, SOCK_STREAM | SOCK_CLOEXEC, 0);
		memset(&w->lsin, 0, sizeof w->lsin);
		w->lsin.sin_len = sizeof w->lsin;
		w->lsin.sin_family = AF_INET;
		w->lsin.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
		if (w->lsn < 0 || bind(w->lsn, (struct sockaddr *)&w->lsin, sizeof w->lsin) != 0 ||
		    listen(w->lsn, 16) != 0 || getsockname(w->lsn, (struct sockaddr *)&w->lsin, &len) != 0)
			return fail(err, errlen, "listener"), NULL;
		if (op == OP_RECV) {
			w->conn[1] = socket(AF_INET, SOCK_STREAM | SOCK_CLOEXEC, 0);
			if (w->conn[1] < 0 || connect(w->conn[1], (struct sockaddr *)&w->lsin, sizeof w->lsin) != 0)
				return fail(err, errlen, "connect"), NULL;
			int one = 1; // each byte goes out immediately (no Nagle delay)
			setsockopt(w->conn[1], IPPROTO_TCP, TCP_NODELAY, &one, sizeof one);
			w->conn[0] = accept4(w->lsn, NULL, NULL, SOCK_CLOEXEC);
			if (w->conn[0] < 0)
				return fail(err, errlen, "accept"), NULL;
		}
		break;
	}
	case OP_SEMWAIT:
		sem_init(&w->sem, 0, 0);
		break;
	case OP_MUTEX:
	case OP_COND:
		newsync(w);
		break;
	case OP_MSG:
	case OP_MSGWAIT:
		w->chid = ChannelCreate(0);
		if (w->chid < 0)
			return fail(err, errlen, "ChannelCreate"), NULL;
		w->coid = ConnectAttach(0, 0, w->chid, _NTO_SIDE_CHANNEL, 0);
		if (w->coid < 0)
			return fail(err, errlen, "ConnectAttach"), NULL;
		if (thread_blocked(&w->srv, server, w) != 0)
			return fail(err, errlen, "pthread_create"), NULL;
		w->hassrv = 1;
		break;
	}
	if (op == OP_PIPEWAIT || op == OP_ACCEPT || op == OP_RECV || op == OP_MUTEX) {
		sem_init(&w->req, 0, 0);
		sem_init(&w->held, 0, 0);
		if (thread_blocked(&w->helper, helper, w) != 0)
			return fail(err, errlen, "pthread_create"), NULL;
		w->hashelper = 1;
	}
	wd_add(w);
	return w;
}

static void closeq(int fd) {
	if (fd >= 0)
		close(fd);
}

void wk_free(struct wk *w) {
	if (w == NULL)
		return;
	wd_del(w);
	if (w->hashelper) {
		w->stop = 1;
		sem_post(&w->req);
		pthread_join(w->helper, NULL);
	}
	if (w->hassrv) {
		sigset_t old;
		int64_t stop = 0, rep;
		pthread_sigmask(SIG_BLOCK, &allset, &old);
		int r = MsgSend(w->coid, &stop, sizeof stop, &rep, sizeof rep);
		pthread_sigmask(SIG_SETMASK, &old, NULL);
		if (r < 0)
			fprintf(stderr, "eintr: stopping the server of %s: MsgSend: %s\n", ops[w->op], strerror(errno));
		else
			pthread_join(w->srv, NULL);
	}
	if (w->coid >= 0)
		ConnectDetach(w->coid);
	if (w->chid >= 0)
		ChannelDestroy(w->chid);
	closeq(w->p[0]);
	closeq(w->p[1]);
	closeq(w->sp[0]);
	closeq(w->sp[1]);
	closeq(w->empty[0]);
	closeq(w->empty[1]);
	closeq(w->lsn);
	closeq(w->conn[0]);
	closeq(w->conn[1]);
	closeq(w->hsock);
	if (w->op == OP_FILE || w->op == OP_STDIO)
		unlink(w->path);
	free(w->mu);
	free(w->cv);
	free(w);
}

void wk_get(struct wk *w, int call, struct cnt *c) { *c = w->c[call]; }

void wk_reset(struct wk *w) { memset(w->c, 0, sizeof w->c); }

// unexpected counts an unexpected error of a call. The error is an errno,
// a 1000+EAI_* code or a 2000+child status. It is counted in the total,
// and per distinct error for the first NERRS errors.
static void unexpected(struct cnt *c, int code) {
	c->other++;
	if (c->firsterr == 0)
		c->firsterr = code;
	for (int i = 0; i < NERRS; i++) {
		if (c->errn[i] == 0)
			c->errs[i] = code;
		if (c->errs[i] == code) {
			c->errn[i]++;
			break;
		}
	}
}

// rec records whether one call failed, with which error and how long it
// took. It returns 1 if the call failed with EINTR.
static int rec(struct wk *w, int call, int failed, int err, int64_t ns) {
	struct cnt *c = &w->c[call];
	c->calls++;
	c->ns += ns;
	w->last[call] = failed && err == EINTR;
	if (!failed)
		return 0;
	if (err == EINTR) {
		if (w->kicked) { // the watchdog's signal, not counted as EINTR
			w->kicked = 0;
			c->stuck++;
			return 1;
		}
		c->eintr++;
		return 1;
	}
	unexpected(c, err);
	w->bad = 1;
	return 0;
}

// A waiting call that returned without EINTR before the delay had passed.
static void early(struct wk *w, int call, int64_t t0) {
	if (now_ns() - t0 < w->delay - w->delay / 100)
		w->c[call].early++;
}

// ready runs after a read, recv or accept failed with EINTR. It waits
// until fd is readable, for at most LOSTMS after the helper's delay, and
// the wait is not counted. If fd never becomes readable, the interrupted
// call consumed the data or the connection. ready then counts the
// operation as lost and returns 0.
static int ready(struct wk *w, int call, int fd) {
	int64_t until = now_ns() + w->delay + (int64_t)LOSTMS * 1000000;
	for (;;) {
		int64_t left = until - now_ns();
		struct pollfd pf = {fd, POLLIN, 0};
		int r = poll(&pf, 1, left > 0 ? (int)(left / 1000000) : 0);
		if (r > 0)
			return 1;
		if (r == 0 || errno != EINTR) {
			w->c[call].lost++;
			return 0;
		}
	}
}

// closefd closes fd and repeats the close after EINTR. It does so in
// every mode, because a descriptor must not be left open. On QNX, a close
// that fails with EINTR while the request is still queued at the server
// leaves the descriptor open. A close interrupted while the server works
// on it leaves the descriptor reserved, and the next close gives EBADF
// (qnx/tests/facts/closeintr.c).
static void closefd(struct wk *w, int call, int fd) {
	int intr = 0;
	for (;;) {
		int r = close(fd);
		int e = errno;
		if (r == 0) {
			rec(w, call, 0, 0, 0);
			return;
		}
		if (e == EBADF && intr) {
			w->c[call].calls++;
			w->c[call].closebadf++;
			w->last[call] = 0;
			return;
		}
		if (!rec(w, call, 1, e, 0))
			return;
		intr = 1;
	}
}

// Run the call in expr, recording it, while it fails with EINTR and again
// is true. The value of expr is left in r and its errno in e.
#define CALL(call, failed_expr, expr, again)                         \
	do {                                                         \
		r = (expr);                                          \
		e = errno;                                           \
	} while (rec(w, call, (failed_expr), e, 0) && (again))

static int tagged(int tag);

int wk_run(struct wk *w, int mode) {
	sigset_t old;
	int retry = mode == MODE_RETRY;
	long r;
	int e;
	char buf[64];
	w->bad = 0;
	memset(w->last, 0, sizeof w->last);
	tagged(TAG_OP0 + w->op);
	if (mode == MODE_MASK) {
		pthread_sigmask(SIG_BLOCK, &maskset, &old);
	}
	switch (w->op) {
	case OP_FILE: {
		struct stat st;
		int fd;
		CALL(C_OPEN, r < 0, open(w->path, O_RDWR | O_CLOEXEC), retry);
		if (r < 0)
			break;
		fd = (int)r;
		CALL(C_FSTAT, r < 0, fstat(fd, &st), retry);
		CALL(C_READ, r < 0, read(fd, buf, 16), retry);
		CALL(C_LSEEK, r < 0, lseek(fd, 0, SEEK_SET), retry);
		CALL(C_WRITE, r < 0, write(fd, buf, 16), retry);
		closefd(w, C_CLOSE, fd);
		break;
	}
	case OP_PIPE:
		// Both are repeated in every mode, because the read needs the byte.
		CALL(C_PIPE_W, r < 0, write(w->p[1], "x", 1), 1);
		CALL(C_PIPE_R, r < 0, WATCHED(w, read(w->p[0], buf, 1)), ready(w, C_PIPE_R, w->p[0]));
		break;
	case OP_SOCKPAIR:
		CALL(C_SP_W, r < 0, write(w->sp[0], "x", 1), 1);
		CALL(C_SP_R, r < 0, WATCHED(w, read(w->sp[1], buf, 1)), ready(w, C_SP_R, w->sp[1]));
		break;
	case OP_STDIO: {
		FILE *f;
		char *s;
		do {
			f = fopen(w->path, "r");
			e = errno;
		} while (rec(w, C_FOPEN, f == NULL, e, 0) && retry);
		if (f == NULL)
			break;
		do {
			clearerr(f);
			s = fgets(buf, sizeof buf, f);
			e = errno;
		} while (rec(w, C_FGETS, s == NULL, ferror(f) ? e : 0, 0) && retry);
		// fclose is not repeated, because the stream is gone even when it
		// fails.
		r = fclose(f);
		e = errno;
		rec(w, C_FCLOSE, r != 0, e, 0);
		break;
	}
	case OP_GAI: {
		struct addrinfo hints, *res = NULL;
		memset(&hints, 0, sizeof hints);
		hints.ai_family = AF_INET;
		hints.ai_socktype = SOCK_STREAM;
		do {
			r = getaddrinfo("localhost", NULL, &hints, &res);
			e = r == EAI_SYSTEM ? errno : (r == 0 ? 0 : 1000 + (int)r);
		} while (rec(w, C_GAI, r != 0, e, 0) && retry);
		if (r == 0)
			freeaddrinfo(res);
		break;
	}
	case OP_MALLOC: {
		char *p;
		do {
			p = malloc(1 << 20);
			e = errno;
		} while (rec(w, C_MALLOC, p == NULL, e, 0) && retry);
		if (p != NULL) {
			p[0] = 1;
			p[(1 << 20) - 1] = 1;
			free(p);
		}
		break;
	}
	case OP_MSG: {
		int64_t m = 1, rep;
		CALL(C_MSGSEND, r < 0, MsgSend(w->coid, &m, sizeof m, &rep, sizeof rep), retry);
		break;
	}
	case OP_PIPEWAIT: {
		int64_t t0;
		sem_post(&w->req);
		do {
			t0 = now_ns();
			r = WATCHED(w, read(w->p[0], buf, 1));
			e = errno;
		} while (rec(w, C_PIPE_WAIT, r < 0, e, now_ns() - t0) && ready(w, C_PIPE_WAIT, w->p[0]));
		break;
	}
	case OP_NANOSLEEP: {
		struct timespec ts = {w->delay / 1000000000, w->delay % 1000000000}, rem;
		int64_t t0 = now_ns(), t;
		for (;;) {
			t = now_ns();
			r = nanosleep(&ts, &rem);
			e = errno;
			if (!rec(w, C_NANOSLEEP, r != 0, e, now_ns() - t) || !retry)
				break;
			ts = rem;
		}
		if (r == 0)
			early(w, C_NANOSLEEP, t0);
		break;
	}
	case OP_SEMWAIT: {
		struct timespec dl = realtime_after(w->delay);
		int64_t t0 = now_ns(), t;
		do {
			t = now_ns();
			r = sem_timedwait(&w->sem, &dl);
			e = errno;
		} while (rec(w, C_SEMWAIT, r != 0 && e != ETIMEDOUT, e, now_ns() - t) && retry);
		if (r != 0 && e == ETIMEDOUT)
			early(w, C_SEMWAIT, t0);
		break;
	}
	case OP_POLL: {
		int64_t t0 = now_ns(), t, left = w->delay;
		for (;;) {
			struct pollfd pf = {w->empty[0], POLLIN, 0};
			t = now_ns();
			r = poll(&pf, 1, (int)((left + 999999) / 1000000));
			e = errno;
			if (!rec(w, C_POLL, r < 0, e, now_ns() - t) || !retry)
				break;
			left = w->delay - (now_ns() - t0);
			if (left < 0)
				left = 0;
		}
		if (r == 0)
			early(w, C_POLL, t0);
		break;
	}
	case OP_SELECT: {
		int64_t t0 = now_ns(), t, left = w->delay;
		for (;;) {
			fd_set rd;
			FD_ZERO(&rd);
			FD_SET(w->empty[0], &rd);
			struct timeval tv = {left / 1000000000, (left % 1000000000) / 1000};
			t = now_ns();
			r = select(w->empty[0] + 1, &rd, NULL, NULL, &tv);
			e = errno;
			if (!rec(w, C_SELECT, r < 0, e, now_ns() - t) || !retry)
				break;
			left = w->delay - (now_ns() - t0);
			if (left < 0)
				left = 0;
		}
		if (r == 0)
			early(w, C_SELECT, t0);
		break;
	}
	case OP_ACCEPT: {
		int64_t t;
		sem_post(&w->req);
		do {
			t = now_ns();
			r = WATCHED(w, accept4(w->lsn, NULL, NULL, SOCK_CLOEXEC));
			e = errno;
		} while (rec(w, C_ACCEPT, r < 0, e, now_ns() - t) && ready(w, C_ACCEPT, w->lsn));
		if (r >= 0) {
			struct linger lg = {1, 0}; // reset, so no TIME_WAIT
			setsockopt((int)r, SOL_SOCKET, SO_LINGER, &lg, sizeof lg);
			close((int)r);
		}
		break;
	}
	case OP_RECV: {
		int64_t t;
		sem_post(&w->req);
		do {
			t = now_ns();
			r = WATCHED(w, recv(w->conn[0], buf, 1, 0));
			e = errno;
		} while (rec(w, C_RECV, r < 0, e, now_ns() - t) && ready(w, C_RECV, w->conn[0]));
		break;
	}
	case OP_WAITPID: {
		pid_t pid;
		char env[64], *argv[] = {w->self, NULL}, *envp[] = {env, NULL};
		int st;
		int64_t t;
		snprintf(env, sizeof env, "QNX8GO_EINTR_CHILD=sleep:%lld", (long long)w->delay);
		do {
			r = posix_spawn(&pid, w->self, NULL, NULL, argv, envp);
			e = (int)r;
		} while (rec(w, C_SPAWN, r != 0, e, 0) && retry);
		if (r != 0)
			break;
		do {
			t = now_ns();
			r = WATCHED(w, waitpid(pid, &st, 0));
			e = errno;
		} while (rec(w, C_WAITPID, r < 0, e, now_ns() - t)); // the child must be reaped
		if (r == pid && !(WIFEXITED(st) && WEXITSTATUS(st) == 0)) {
			unexpected(&w->c[C_WAITPID], 2000 + st);
			w->bad = 1;
		}
		break;
	}
	case OP_MUTEX: {
		int64_t t;
		sem_post(&w->req);
		while (sem_wait(&w->held) != 0 && errno == EINTR)
			; // not counted, because the helper now holds the mutex
		do {
			t = now_ns();
			r = pthread_mutex_lock(w->mu);
		} while (rec(w, C_MUTEX, r != 0, (int)r, now_ns() - t)); // the lock must be taken
		if (r == 0)
			pthread_mutex_unlock(w->mu);
		else
			syncerr(w, C_MUTEX);
		break;
	}
	case OP_COND: {
		struct timespec dl = realtime_after(w->delay);
		int64_t t0 = now_ns(), t;
		// The lock before the wait is not counted as a call. An unexpected
		// error from it is counted with those of pthread_cond_timedwait.
		r = pthread_mutex_lock(w->mu);
		if (r != 0) {
			rec(w, C_CONDWAIT, 1, (int)r, 0);
			syncerr(w, C_CONDWAIT);
			break;
		}
		for (;;) {
			t = now_ns();
			r = pthread_cond_timedwait(w->cv, w->mu, &dl);
			int intr = rec(w, C_CONDWAIT, r != 0 && r != ETIMEDOUT, (int)r, now_ns() - t);
			if (r == ETIMEDOUT || (r != 0 && !intr))
				break;
			// r is EINTR, or 0 for a wakeup that nobody signalled. Such a
			// wakeup is counted as early unless the call is repeated.
			if (!retry)
				break;
		}
		if (r == 0 || r == ETIMEDOUT || r == EINTR)
			pthread_mutex_unlock(w->mu);
		else
			syncerr(w, C_CONDWAIT); // the mutex may not have been taken again
		if (r == ETIMEDOUT || r == 0)
			early(w, C_CONDWAIT, t0);
		break;
	}
	case OP_MSGWAIT: {
		int64_t m = 2, rep, t;
		do {
			t = now_ns();
			r = WATCHED(w, MsgSend(w->coid, &m, sizeof m, &rep, sizeof rep));
			e = errno;
		} while (rec(w, C_MSGSEND_WAIT, r < 0, e, now_ns() - t) && retry);
		break;
	}
	}
	if (mode == MODE_MASK)
		pthread_sigmask(SIG_SETMASK, &old, NULL);
	tagged(TAG_NONE);
	// Calls whose final result, the one the caller of the C function
	// sees, was EINTR.
	for (int c = 0; c < NCALLS; c++)
		if (w->last[c])
			w->c[c].returned++;
	return w->bad ? -1 : 0;
}

// ---- Signal sender -------------------------------------------------------

static pthread_t sender;
static volatile int sender_on, sender_sig, sender_hz;
static volatile int64_t sender_sent;

static void *sendloop(void *a) {
	struct timespec next;
	int64_t period = 1000000000 / sender_hz;
	clock_gettime(CLOCK_MONOTONIC, &next);
	while (sender_on) {
		int64_t v = next.tv_nsec + period;
		next.tv_sec += v / 1000000000;
		next.tv_nsec = v % 1000000000;
		while (clock_nanosleep(CLOCK_MONOTONIC, TIMER_ABSTIME, &next, NULL) == EINTR)
			;
		if (kill(getpid(), sender_sig) == 0)
			sender_sent++;
	}
	return a;
}

int sender_start(int sig, int hz) {
	sender_sig = sig;
	sender_hz = hz;
	sender_sent = 0;
	sender_on = 1;
	return thread_blocked(&sender, sendloop, NULL);
}

int64_t sender_stop(void) {
	sender_on = 0;
	pthread_join(sender, NULL);
	return sender_sent;
}

// ---- Probe -----------------------------------------------------------------

static __thread int mytag;
static int64_t ptag[NTAGS], ptid[NTIDS];
static struct sigaction probe_old;

static int tagged(int tag) {
	int old = mytag;
	mytag = tag;
	return old;
}

void tag_set(int tag) { mytag = tag; }

int my_tid(void) { return (int)pthread_self(); }

static void probe(int sig, siginfo_t *si, void *ctx) {
	(void)sig;
	(void)si;
	(void)ctx;
	int t = mytag;
	__atomic_add_fetch(&ptag[t >= 0 && t < NTAGS ? t : 0], 1, __ATOMIC_RELAXED);
	__atomic_add_fetch(&ptid[pthread_self() & (NTIDS - 1)], 1, __ATOMIC_RELAXED);
}

// probe_install replaces the runtime's handler for sig by the probe. The
// program does not otherwise use sig. probe_restore puts the runtime's
// handler back.
int probe_install(int sig) {
	struct sigaction sa;
	memset(&sa, 0, sizeof sa);
	memset(ptag, 0, sizeof ptag);
	memset(ptid, 0, sizeof ptid);
	sa.sa_sigaction = probe;
	sa.sa_flags = SA_SIGINFO | SA_ONSTACK;
	sigfillset(&sa.sa_mask);
	return sigaction(sig, &sa, &probe_old);
}

int probe_restore(int sig) { return sigaction(sig, &probe_old, NULL); }

void probe_get(int64_t *bytag, int64_t *bytid) {
	for (int i = 0; i < NTAGS; i++)
		bytag[i] = __atomic_load_n(&ptag[i], __ATOMIC_RELAXED);
	for (int i = 0; i < NTIDS; i++)
		bytid[i] = __atomic_load_n(&ptid[i], __ATOMIC_RELAXED);
}

// ---- Costs -----------------------------------------------------------------

int64_t bench_sigmask(int n) {
	sigset_t old;
	int64_t t0 = now_ns();
	for (int i = 0; i < n; i++) {
		pthread_sigmask(SIG_BLOCK, &maskset, &old);
		pthread_sigmask(SIG_SETMASK, &old, NULL);
	}
	return now_ns() - t0;
}

int64_t bench_procmask(int n) {
	sigset_t old;
	int64_t t0 = now_ns();
	for (int i = 0; i < n; i++) {
		SignalProcmask_r(0, 0, SIG_BLOCK, &maskset, &old);
		SignalProcmask_r(0, 0, SIG_SETMASK, &old, NULL);
	}
	return now_ns() - t0;
}

int64_t bench_clocktime(int n) {
	uint64_t t;
	int64_t t0 = now_ns();
	for (int i = 0; i < n; i++)
		ClockTime_r(CLOCK_MONOTONIC, NULL, &t);
	return now_ns() - t0;
}

int64_t bench_fstat(int fd, int n) {
	struct stat st;
	int64_t t0 = now_ns();
	for (int i = 0; i < n; i++)
		fstat(fd, &st);
	return now_ns() - t0;
}

void c_empty(void) {}

int c_clocktime(void) {
	uint64_t t;
	return ClockTime_r(CLOCK_MONOTONIC, NULL, &t);
}

int c_clocktime_masked(void) {
	sigset_t old;
	uint64_t t;
	pthread_sigmask(SIG_BLOCK, &maskset, &old);
	int r = ClockTime_r(CLOCK_MONOTONIC, NULL, &t);
	pthread_sigmask(SIG_SETMASK, &old, NULL);
	return r;
}

int c_fstat(int fd) {
	struct stat st;
	return fstat(fd, &st);
}

int c_fstat_masked(int fd) {
	sigset_t old;
	struct stat st;
	pthread_sigmask(SIG_BLOCK, &maskset, &old);
	int r = fstat(fd, &st);
	pthread_sigmask(SIG_SETMASK, &old, NULL);
	return r;
}

int open_rdonly(const char *path) {
	return open(path, O_RDONLY | O_CLOEXEC);
}

void close_fd(int fd) { close(fd); }
