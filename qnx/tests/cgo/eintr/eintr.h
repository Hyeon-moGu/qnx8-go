#ifndef EINTR_H
#define EINTR_H

#include <stdint.h>

// How a worker makes its calls.
enum {
	MODE_PLAIN, // one call, and an EINTR is counted and returned
	MODE_RETRY, // the call is repeated while it fails with EINTR
	MODE_MASK,  // the operation runs with signals blocked (pthread_sigmask)
};

// The calls counted. The first NSHORT complete immediately, and the
// others wait.
enum {
	C_OPEN, C_FSTAT, C_READ, C_LSEEK, C_WRITE, C_CLOSE,
	C_PIPE_W, C_PIPE_R, C_SP_W, C_SP_R,
	C_FOPEN, C_FGETS, C_FCLOSE, C_GAI, C_MALLOC, C_MSGSEND, C_SPAWN,
	NSHORT,
	C_PIPE_WAIT = NSHORT, C_NANOSLEEP, C_SEMWAIT, C_POLL, C_SELECT, C_ACCEPT,
	C_RECV, C_WAITPID, C_MUTEX, C_CONDWAIT, C_MSGSEND_WAIT,
	NCALLS
};

// The operations. Each operation has one worker and one goroutine.
enum {
	OP_FILE, OP_PIPE, OP_SOCKPAIR, OP_STDIO, OP_GAI, OP_MALLOC, OP_MSG,
	OP_PIPEWAIT, OP_NANOSLEEP, OP_SEMWAIT, OP_POLL, OP_SELECT, OP_ACCEPT,
	OP_RECV, OP_WAITPID, OP_MUTEX, OP_COND, OP_MSGWAIT,
	NOPS
};

// Counts for one call.
#define NERRS 4
struct cnt {
	int64_t calls;     // calls made
	int64_t eintr;     // calls that failed with EINTR
	int64_t returned;  // operations in which this call's final result was EINTR
	int64_t other;     // calls that failed with another, unexpected error
	int64_t early;     // waits that ended before the delay without EINTR
	int64_t closebadf; // close retried after EINTR that gave EBADF
	int64_t lost;      // after an EINTR, the data or connection never became ready
	int64_t stuck;     // still waiting after the delay and 2 s, freed by the watchdog
	int64_t ns;        // time spent in the call (waiting calls only)
	int64_t held;      // unexpected errors of pthread_mutex_lock or pthread_cond_timedwait
	                   // after which the thread held the mutex
	int64_t abandoned; // such errors after which it did not, so the mutex was replaced
	int firsterr;      // first unexpected error (errno, 1000+EAI_* code or 2000+child status)
	// The first NERRS distinct unexpected errors, coded as firsterr, and
	// how often each occurred. Errors beyond them count in other only.
	int errs[NERRS];
	int64_t errn[NERRS];
};

struct wk;

const char *call_name(int call);
const char *op_name(int op);
const char *errno_name(int e); // a name such as "EINTR", or NULL if not known

// Sockets open in the network stack (sysctl kern.ipc.numopensockets), or
// -1 if it cannot be read.
int open_sockets(void);
int op_first_call(int op);
int op_ncalls(int op);

struct wk *wk_new(int op, const char *dir, const char *self, int64_t delay_ns, char *err, int errlen);
int wk_run(struct wk *w, int mode);
void wk_get(struct wk *w, int call, struct cnt *c);
void wk_reset(struct wk *w);
void wk_free(struct wk *w);

// A C thread, with all signals blocked, that sends sig to the process
// hz times a second.
int sender_start(int sig, int hz);
int64_t sender_stop(void);

// The probe is a C handler for sig. It counts the signals that each
// thread takes, per thread and per tag. The tag says what the thread was
// doing.
enum { TAG_NONE, TAG_BUSY, TAG_OP0 };
#define NTAGS (TAG_OP0 + NOPS)
#define NTIDS 1024
int probe_install(int sig);
int probe_restore(int sig);
void probe_get(int64_t *bytag, int64_t *bytid);
void tag_set(int tag);
int my_tid(void);

// Costs.
void eintr_init(void); // before anything else
int64_t now_ns(void);
int64_t proc_cpu_ns(void);
int64_t bench_sigmask(int n);
int64_t bench_procmask(int n);
int64_t bench_clocktime(int n);
int64_t bench_fstat(int fd, int n);
void c_empty(void);
int c_clocktime(void);
int c_clocktime_masked(void);
int c_fstat(int fd);
int c_fstat_masked(int fd);
int open_rdonly(const char *path);
void close_fd(int fd);

#endif
