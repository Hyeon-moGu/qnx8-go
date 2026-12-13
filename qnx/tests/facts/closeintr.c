/* Facts: what close(2) does on QNX 8.0 when a signal arrives while the
 * caller waits for the server of the descriptor, and what the server
 * sees. close is a message (_IO_CLOSE) to that server.
 *
 * The program forks a server made with the SDP's C resource-manager
 * framework, that is dispatch_*, resmgr_attach and the iofunc_*
 * defaults. The server is attached at /dev/closeintr.<pid>. Its
 * close_dup or close_ocb handler can be told to sleep 300 ms before it
 * returns. The client then waits for the reply, so it is reply-blocked.
 * Or a write on another descriptor can keep the one receiving thread of
 * the server busy for 300 ms. The close then waits to be received, so it
 * is send-blocked. The server counts what it handles in memory shared
 * with this process, so that reading the counts sends it no message.
 *
 * There are three servers:
 *   U1  the channel of dispatch_create() and one receiving thread
 *   N1  a channel made with ChannelCreate(_NTO_CHF_DISCONNECT), without
 *       _NTO_CHF_UNBLOCK
 *   U2  like U1, with two receiving threads
 * SIGALRM arrives 100 ms into the call. It comes from setitimer, and its
 * handler is installed with sigaction and no flags.
 *
 * The steps:
 *  0. the channel flags of each server (DCMD_PROC_CHANNELS on
 *     /proc/<pid>/as), and the __libc_close_retry of libc in this process
 *  1. open and close: what the server ran, and whether the number is
 *     free
 *  2. close while the server delays. The step shows the result, the time
 *     and what the server ran. It shows whether the descriptor is still
 *     allocated, by F_GETFD, which asks only the kernel, and by fstat,
 *     which asks the server. It also shows whether a write still reaches
 *     the server.
 *  3. after an interrupted close, close again immediately, and again
 *     after the server's handler has finished
 *  4. after an interrupted close, ConnectDetach instead. This runs with
 *     no other connection to the server, and with a second descriptor of
 *     it open.
 *  5. like 2, with SIGALRM blocked during close, and with SIGURG sent by
 *     pthread_kill to the calling thread. SIGURG is handled, blocked or
 *     left at SIG_DFL.
 *  6. real servers: the servers of a qnx6 file, a pipe, a TCP socket,
 *     /dev/null and a pty, and their channel flags. Then closes under
 *     SIGUSR1, sent every millisecond with pthread_kill:
 *       - 2,000 rounds of a 64 MB qnx6 file written and closed without
 *         fsync
 *       - 8 threads writing and closing 1 MB files at the same time for
 *         60 s
 *       - both again, for what is left of 60 s, while a second process
 *         holds all but about 300 MB of free memory
 *       - 2,000 rounds of a pipe, a TCP connection over loopback,
 *         /dev/null and a pty
 *     For every close that fails with EINTR, the step checks whether the
 *     descriptor is still allocated. It reads the file back after such a
 *     close and after every 100th round.
 *  7. dup2 onto a descriptor of the server while its close is delayed or
 *     the server is busy. Then dup2 of a descriptor of the server onto
 *     that of /dev/null while the server is busy, so the _IO_DUP waits.
 *  8. fclose of a stream on the server while it is busy, in this process
 *     and in one started with LIBC_CLOSE_NO_RETRY=1
 *  9. that no /dev/closeintr.* entry is left. This step runs last.
 *
 * The printed lines show these facts on x86_64:
 *  - close fails with EINTR and keeps the descriptor (F_GETFD succeeds)
 *    in two cases. The first is send-blocked, when the server never got
 *    the message. The server then ran nothing, and fstat and write still
 *    work. The second is reply-blocked on the N1 server, which got the
 *    message and closed its open file. fstat and write then fail with
 *    EBADF.
 *  - On U1 and U2, whose channels have _NTO_CHF_UNBLOCK, a close that the
 *    server has received is not interrupted. It returns 0 when the server
 *    replies, 300 ms later. The unblock handler of the server is not
 *    called. Every server in step 6 has _NTO_CHF_UNBLOCK.
 *  - Closing again completes the close. After a send-blocked close, the
 *    server then runs its close handlers once. On N1, the second close
 *    fails with EBADF, and the server runs nothing again. The number is
 *    free afterwards in every case.
 *  - ConnectDetach frees the number. The server closes its open file only
 *    when the last connection of this process to it is gone. With a
 *    second descriptor of the server open, it runs nothing until that one
 *    is closed.
 *  - With the signal blocked, close completes, and the signal is handled
 *    afterwards. A signal sent with pthread_kill acts as SIGALRM does.
 *    SIGURG with SIG_DFL, which ignores it, does not interrupt.
 *  - dup2 fails with EINTR only on N1. It fails after the server has
 *    closed the open file of the target.
 *    The target is left allocated on a connection that the server no
 *    longer knows, and a second dup2 completes. A send-blocked dup2 is not
 *    interrupted.
 *  - __libc_close_retry is 1, and fclose closes again after EINTR. The
 *    server sees one _IO_CLOSE. With LIBC_CLOSE_NO_RETRY=1, it is 0, and
 *    fclose fails with EINTR while the server has seen nothing.
 *  - In step 6, the servers are devb-eide for qnx6, pipe, io-sock,
 *    procnto for /dev/null, and devc-pty.
 *  - When one thread closes 64 MB files, no close fails, with or without
 *    low memory.
 *  - When eight threads close 1 MB files at the same time, some closes
 *    fail with EINTR, with or without low memory. After each of them, the
 *    descriptor is still allocated, and closing again completes it. Every
 *    file read back afterwards holds what was written.
 *  - On a pipe, TCP and /dev/null, no close fails. On a pty, a close of
 *    the slave side can fail with EINTR and leave the descriptor
 *    allocated.
 * The program exits non-zero only if it cannot run its steps. */
#include <sys/iofunc.h>
#include <sys/dispatch.h>
#include <arpa/inet.h>
#include <devctl.h>
#include <errno.h>
#include <fcntl.h>
#include <netinet/in.h>
#include <pthread.h>
#include <signal.h>
#include <spawn.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <dirent.h>
#include <sys/mman.h>
#include <sys/neutrino.h>
#include <sys/procfs.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/time.h>
#include <sys/wait.h>
#include <time.h>
#include <unistd.h>

/* libc.so.6 exports this symbol, and no SDP header declares it. Step 0
 * prints it, and step 8 shows it with LIBC_CLOSE_NO_RETRY=1. */
extern int __libc_close_retry;
extern char **environ;

#define ADD(x) __atomic_add_fetch(&(x), 1, __ATOMIC_SEQ_CST)
#define SUB(x) __atomic_sub_fetch(&(x), 1, __ATOMIC_SEQ_CST)
#define GET(x) __atomic_load_n(&(x), __ATOMIC_SEQ_CST)
#define PUT(x, v) __atomic_store_n(&(x), (v), __ATOMIC_SEQ_CST)
#define XCHG(x, v) __atomic_exchange_n(&(x), (v), __ATOMIC_SEQ_CST)

#define DELAY 300	/* ms the server delays */
#define SIGAT 100	/* ms until the signal */

/* Shared between this process and the server it forks, in MAP_SHARED
 * anonymous memory. So reading the counters sends no message to the
 * server and opens no connection to it. */
struct shared {
	int ready, nchan;
	unsigned chid[8], chflags[8];
	/* one-shot delays in ms, consumed by the next such message */
	int hold_dup, hold_ocb, hold_write;
	int inprogress;
	int n_open, n_write, n_write_held, n_stat;
	/* close_dup is called for a client's _IO_CLOSE (ctp->rcvid > 0), or
	 * by the library itself after the client's connections went away.
	 * In the second case rcvid is 0, and the message is an _IO_CLOSE
	 * that the library made up. close_ocb is called after either. */
	int n_dup_msg, n_dup_lib, n_dup_done;
	int n_ocb_msg, n_ocb_lib, n_ocb_other, n_ocb_done;
	int other_type;
	int n_unblock_io, n_unblock_conn, last_unblock_ret;
	int n_ocb_alloc, n_ocb_free;
	int end_waiting, end_unblockreq; /* at the end of the last delayed handler */
	/* memory hog */
	int hog_ready, hog_mb, hog_free_mb, hog_min_free_mb;
	/* diagnostics */
	long long dbg_dup_rcvid, dbg_ocb_rcvid;
	int dbg_dup_type, dbg_ocb_type;
};
static struct shared *sh;

static int debug, filerounds_arg;
static void serverflags(const char *what, int fd);
static volatile sig_atomic_t nalrm, nurg, nusr1;
static void onalrm(int s) { (void)s; nalrm++; }
static void onurg(int s) { (void)s; nurg++; }
static void onusr1(int s) { (void)s; nusr1++; }

static double now(void) {
	struct timespec t;
	clock_gettime(CLOCK_MONOTONIC, &t);
	return t.tv_sec + t.tv_nsec / 1e9;
}

static void msleep(int ms) {
	struct timespec ts = {ms / 1000, (ms % 1000) * 1000000L};
	while (nanosleep(&ts, &ts) == -1 && errno == EINTR)
		;
}

static const char *ename(int e) {
	static char buf[4][24];
	static int k;
	switch (e) {
	case 0: return "0";
	case EINTR: return "EINTR";
	case EBADF: return "EBADF";
	case ESRCH: return "ESRCH";
	case EINVAL: return "EINVAL";
	case ENOSYS: return "ENOSYS";
	case EIO: return "EIO";
	case ENOENT: return "ENOENT";
	case EAGAIN: return "EAGAIN";
	case ENOMEM: return "ENOMEM";
	case EPERM: return "EPERM";
	}
	k = (k + 1) % 4;
	snprintf(buf[k], sizeof buf[k], "errno %d", e);
	return buf[k];
}

static void die(const char *what) {
	printf("cannot run: %s: %s\n", what, strerror(errno));
	fflush(stdout);
	exit(1);
}

static long long freemem(void) {
	struct stat st;
	int r;
	while ((r = stat("/proc", &st)) != 0 && errno == EINTR)
		;
	return r != 0 ? -1 : st.st_size;
}

/* ---------------------------------------------------------------- server */

static resmgr_connect_funcs_t cf;
static resmgr_io_funcs_t iof;
static iofunc_attr_t attr;
static iofunc_mount_t mnt;
static iofunc_funcs_t ocbf;
static int (*def_open)(resmgr_context_t *, io_open_t *, iofunc_attr_t *, void *);
static int (*def_cunblock)(resmgr_context_t *, io_pulse_t *, iofunc_attr_t *, void *);
static int (*def_close_dup)(resmgr_context_t *, io_close_t *, iofunc_ocb_t *);
static int (*def_close_ocb)(resmgr_context_t *, void *, iofunc_ocb_t *);
static int (*def_iunblock)(resmgr_context_t *, io_pulse_t *, iofunc_ocb_t *);
static int (*def_stat)(resmgr_context_t *, io_stat_t *, iofunc_ocb_t *);

/* close_dup gets the client's rcvid for the client's _IO_CLOSE. It gets
 * rcvid 0 with an _IO_CLOSE message when the library closes the bindings
 * of connections that went away. close_ocb always gets rcvid 0. So the
 * thread remembers what its last close_dup was for. The values are 1 for
 * the client's message, 2 for the library and 0 for none. */
static __thread int last_dup;
static __thread rcvid_t last_rcvid;

/* Sleep ms, then record whether the client (rcvid) is still waiting for
 * the reply. */
static void hold(rcvid_t rcvid, int ms) {
	ADD(sh->inprogress);
	msleep(ms);
	struct _msg_info info;
	int waiting = rcvid > 0 && MsgInfo(rcvid, &info) != -1;
	PUT(sh->end_waiting, waiting);
	PUT(sh->end_unblockreq, waiting && (info.flags & _NTO_MI_UNBLOCK_REQ) != 0);
	SUB(sh->inprogress);
}

static int my_open(resmgr_context_t *ctp, io_open_t *msg, iofunc_attr_t *a, void *extra) {
	ADD(sh->n_open);
	return def_open(ctp, msg, a, extra);
}

static int my_cunblock(resmgr_context_t *ctp, io_pulse_t *msg, iofunc_attr_t *a, void *r) {
	ADD(sh->n_unblock_conn);
	return def_cunblock ? def_cunblock(ctp, msg, a, r) : _RESMGR_DEFAULT;
}

static int my_iunblock(resmgr_context_t *ctp, io_pulse_t *msg, iofunc_ocb_t *ocb) {
	ADD(sh->n_unblock_io);
	int r = def_iunblock ? def_iunblock(ctp, msg, ocb) : _RESMGR_DEFAULT;
	PUT(sh->last_unblock_ret, r);
	return r;
}

static int my_close_dup(resmgr_context_t *ctp, io_close_t *msg, iofunc_ocb_t *ocb) {
	PUT(sh->dbg_dup_rcvid, (long long)ctp->rcvid);
	PUT(sh->dbg_dup_type, ctp->msg ? ctp->msg->type : -1);
	last_rcvid = ctp->rcvid;
	if (ctp->rcvid > 0) {
		last_dup = 1;
		ADD(sh->n_dup_msg);
		int ms = XCHG(sh->hold_dup, 0);
		if (ms)
			hold(ctp->rcvid, ms);
	} else {
		last_dup = 2;
		ADD(sh->n_dup_lib);
	}
	int r = def_close_dup(ctp, msg, ocb);
	ADD(sh->n_dup_done);
	return r;
}

static int my_close_ocb(resmgr_context_t *ctp, void *reserved, iofunc_ocb_t *ocb) {
	PUT(sh->dbg_ocb_rcvid, (long long)ctp->rcvid);
	PUT(sh->dbg_ocb_type, ctp->msg ? ctp->msg->type : -1);
	if (last_dup == 1) {
		ADD(sh->n_ocb_msg);
		int ms = XCHG(sh->hold_ocb, 0);
		if (ms)
			hold(last_rcvid, ms);
	} else if (last_dup == 2)
		ADD(sh->n_ocb_lib);
	else {
		ADD(sh->n_ocb_other);
		PUT(sh->other_type, ctp->msg ? ctp->msg->type : -1);
	}
	last_dup = 0;
	int r = def_close_ocb(ctp, reserved, ocb);
	ADD(sh->n_ocb_done);
	return r;
}

static int my_write(resmgr_context_t *ctp, io_write_t *msg, iofunc_ocb_t *ocb) {
	(void)ocb;
	ADD(sh->n_write);
	int ms = XCHG(sh->hold_write, 0);
	if (ms) {
		ADD(sh->n_write_held);
		ADD(sh->inprogress);
		msleep(ms);
		SUB(sh->inprogress);
	}
	_IO_SET_WRITE_NBYTES(ctp, _IO_WRITE_GET_NBYTES(msg));
	return _RESMGR_NPARTS(0);
}

static int my_stat(resmgr_context_t *ctp, io_stat_t *msg, iofunc_ocb_t *ocb) {
	ADD(sh->n_stat);
	return def_stat(ctp, msg, ocb);
}

static iofunc_ocb_t *my_calloc(resmgr_context_t *ctp, iofunc_attr_t *a) {
	(void)ctp;
	(void)a;
	ADD(sh->n_ocb_alloc);
	return calloc(1, sizeof(iofunc_ocb_t));
}

static void my_free(iofunc_ocb_t *ocb) {
	ADD(sh->n_ocb_free);
	free(ocb);
}

static volatile sig_atomic_t srv_term;
static void srv_onterm(int s) { (void)s; srv_term = 1; }

/* Ends the server when the program that started it is gone. */
static void *srv_watch(void *a) {
	pid_t parent = (pid_t)(intptr_t)a;
	while (getppid() == parent)
		msleep(100);
	_exit(3);
}

static void *srv_loop(void *a) {
	dispatch_context_t *ctp = a;
	while (!srv_term) {
		dispatch_context_t *c = dispatch_block(ctp);
		if (c != NULL)
			dispatch_handler(c);
	}
	return NULL;
}

static void server_main(int nounblock, int nthreads, const char *path, pid_t parent) {
	signal(SIGALRM, SIG_DFL);
	signal(SIGUSR1, SIG_DFL);
	signal(SIGURG, SIG_DFL);
	alarm(1200); /* end a run that hangs */
	struct sigaction sa;
	memset(&sa, 0, sizeof sa);
	sa.sa_handler = srv_onterm;
	sigaction(SIGTERM, &sa, NULL);

	dispatch_t *dpp;
	if (nounblock) {
		int chid = ChannelCreate(_NTO_CHF_DISCONNECT);
		dpp = chid == -1 ? NULL : dispatch_create_channel(chid, 0);
	} else
		dpp = dispatch_create();
	if (dpp == NULL) {
		PUT(sh->ready, -errno);
		_exit(1);
	}
	iofunc_func_init(_RESMGR_CONNECT_NFUNCS, &cf, _RESMGR_IO_NFUNCS, &iof);
	def_open = cf.open;
	cf.open = my_open;
	def_cunblock = cf.unblock;
	cf.unblock = my_cunblock;
	def_close_dup = iof.close_dup;
	iof.close_dup = my_close_dup;
	def_close_ocb = iof.close_ocb;
	iof.close_ocb = my_close_ocb;
	def_iunblock = iof.unblock;
	iof.unblock = my_iunblock;
	def_stat = iof.stat;
	iof.stat = my_stat;
	iof.write = my_write;
	ocbf.nfuncs = _IOFUNC_NFUNCS;
	ocbf.ocb_calloc = my_calloc;
	ocbf.ocb_free = my_free;
	mnt.funcs = &ocbf;
	iofunc_attr_init(&attr, S_IFCHR | 0666, NULL, NULL);
	attr.mount = &mnt;
	int id = resmgr_attach(dpp, NULL, path, _FTYPE_ANY, 0, &cf, &iof, &attr);
	if (id == -1) {
		PUT(sh->ready, -errno);
		_exit(1);
	}
	dispatch_context_t *ctp = dispatch_context_alloc(dpp);
	if (ctp == NULL) {
		PUT(sh->ready, -errno);
		resmgr_detach(dpp, id, _RESMGR_DETACH_ALL);
		_exit(1);
	}
	/* The channels this process owns, with their flags. */
	int pfd = open("/proc/self/as", O_RDONLY);
	debug_channel_t ch[8];
	int n = 0;
	if (pfd != -1 && devctl(pfd, DCMD_PROC_CHANNELS, ch, sizeof ch, &n) == EOK) {
		if (n > 8)
			n = 8;
		for (int i = 0; i < n; i++) {
			sh->chid[i] = ch[i].chid;
			sh->chflags[i] = ch[i].flags;
		}
		sh->nchan = n;
	} else
		sh->nchan = -1;
	if (pfd != -1)
		close(pfd);

	/* Helper threads take no signals, because SIGTERM must reach this
	 * thread. */
	sigset_t all, old;
	sigfillset(&all);
	pthread_sigmask(SIG_BLOCK, &all, &old);
	pthread_t w, t2;
	pthread_create(&w, NULL, srv_watch, (void *)(intptr_t)parent);
	if (nthreads > 1) {
		dispatch_context_t *ctp2 = dispatch_context_alloc(dpp);
		if (ctp2 == NULL || pthread_create(&t2, NULL, srv_loop, ctp2) != 0) {
			PUT(sh->ready, -ENOMEM);
			resmgr_detach(dpp, id, _RESMGR_DETACH_ALL);
			_exit(1);
		}
	}
	pthread_sigmask(SIG_SETMASK, &old, NULL);
	PUT(sh->ready, 1);
	srv_loop(ctp);
	resmgr_detach(dpp, id, _RESMGR_DETACH_ALL);
	_exit(0);
}

/* ---------------------------------------------------------------- client */

static pid_t srvpid = -1, hogpid = -1;
static char srvpath[64];
static const char *V = "";	/* variant name for the output */
static int nounblock_v;

static void stop_children(void) {
	if (hogpid > 0) {
		kill(hogpid, SIGKILL);
		waitpid(hogpid, NULL, 0);
		hogpid = -1;
	}
	if (srvpid > 0) {
		kill(srvpid, SIGTERM);
		int st;
		double t0 = now();
		while (waitpid(srvpid, &st, WNOHANG) == 0) {
			if (now() - t0 > 2) {
				kill(srvpid, SIGKILL);
				waitpid(srvpid, &st, 0);
				break;
			}
			msleep(10);
		}
		srvpid = -1;
	}
}

static void onfatal(int s) {
	stop_children();
	signal(s, SIG_DFL);
	raise(s);
}

static void start_server(const char *name, int nounblock, int nthreads) {
	memset(sh, 0, sizeof *sh);
	V = name;
	nounblock_v = nounblock;
	snprintf(srvpath, sizeof srvpath, "/dev/closeintr.%d", getpid());
	fflush(stdout);
	pid_t parent = getpid();
	srvpid = fork();
	if (srvpid == -1)
		die("fork");
	if (srvpid == 0)
		server_main(nounblock, nthreads, srvpath, parent);
	double t0 = now();
	while (GET(sh->ready) == 0 && now() - t0 < 5)
		msleep(5);
	if (GET(sh->ready) != 1) {
		errno = GET(sh->ready) < 0 ? -GET(sh->ready) : ETIMEDOUT;
		die("server start");
	}
	printf("0. [%s] server pid %d at %s (%s), %d receiving thread%s; channels it owns:", name, srvpid, srvpath,
	       nounblock ? "own channel from ChannelCreate(_NTO_CHF_DISCONNECT), dispatch_create_channel"
			 : "dispatch_create()",
	       nthreads, nthreads > 1 ? "s" : "");
	for (int i = 0; i < sh->nchan; i++) {
		unsigned f = sh->chflags[i];
		printf(" chid %u flags %#x (_NTO_CHF_UNBLOCK %s, _NTO_CHF_DISCONNECT %s)", sh->chid[i], f,
		       f & _NTO_CHF_UNBLOCK ? "set" : "clear", f & _NTO_CHF_DISCONNECT ? "set" : "clear");
	}
	if (sh->nchan < 0)
		printf(" DCMD_PROC_CHANNELS failed");
	printf("\n");
}

/* A snapshot of the server's counters. */
struct snap {
	int open, write, dupm, dupl, ocbm, ocbl, ocbo, ublk, ublkc, alloc, freed;
};

static struct snap snap(void) {
	struct snap s = {GET(sh->n_open), GET(sh->n_write), GET(sh->n_dup_msg),
			 GET(sh->n_dup_lib), GET(sh->n_ocb_msg), GET(sh->n_ocb_lib), GET(sh->n_ocb_other),
			 GET(sh->n_unblock_io), GET(sh->n_unblock_conn), GET(sh->n_ocb_alloc),
			 GET(sh->n_ocb_free)};
	return s;
}

/* What the server saw between a and b. */
static const char *saw(struct snap a, struct snap b) {
	static char buf[4][512];
	static int k;
	k = (k + 1) % 4;
	char *p = buf[k];
	int n = snprintf(p, 512, "client's _IO_CLOSE %d (close_ocb after it %d), closes by the library for connections that went away %d (close_ocb %d)",
			 b.dupm - a.dupm, b.ocbm - a.ocbm, b.dupl - a.dupl, b.ocbl - a.ocbl);
	if (b.ocbo - a.ocbo)
		n += snprintf(p + n, 512 - n, ", close_ocb on its own %d (message type %#x)", b.ocbo - a.ocbo,
			      GET(sh->other_type));
	n += snprintf(p + n, 512 - n, ", OCBs freed %d", b.freed - a.freed);
	if (b.ublk - a.ublk || b.ublkc - a.ublkc)
		n += snprintf(p + n, 512 - n, ", unblock handler %d (returned %s)", b.ublk - a.ublk + b.ublkc - a.ublkc,
			      GET(sh->last_unblock_ret) == _RESMGR_DEFAULT ? "_RESMGR_DEFAULT"
			      : GET(sh->last_unblock_ret) == _RESMGR_NOREPLY ? "_RESMGR_NOREPLY"
									    : ename(GET(sh->last_unblock_ret)));
	else
		n += snprintf(p + n, 512 - n, ", unblock handler 0");
	if (debug)
		snprintf(p + n, 512 - n, " [last close_dup: rcvid %lld type %#x; close_ocb: rcvid %lld type %#x]",
			 GET(sh->dbg_dup_rcvid), GET(sh->dbg_dup_type), GET(sh->dbg_ocb_rcvid), GET(sh->dbg_ocb_type));
	return p;
}

/* Wait until the server has no delayed handler running, then a little. */
static void settle(void) {
	double t0 = now();
	msleep(30);
	while (GET(sh->inprogress) != 0 && now() - t0 < 3)
		msleep(5);
	msleep(30);
}

/* Client-side and server-side state of descriptor fd. */
static const char *fdstate(int fd) {
	static char buf[4][128];
	static int k;
	k = (k + 1) % 4;
	int f = fcntl(fd, F_GETFD);
	if (f == -1) {
		snprintf(buf[k], 128, "free (F_GETFD %s)", ename(errno));
		return buf[k];
	}
	struct stat st;
	int s = fstat(fd, &st);
	snprintf(buf[k], 128, "allocated (F_GETFD ok, fstat %s)", s == 0 ? "ok" : ename(errno));
	return buf[k];
}

/* Whether a write on fd reaches the server. */
static const char *writes(int fd) {
	static char buf[96];
	int w0 = GET(sh->n_write);
	ssize_t r = write(fd, "w", 1);
	int e = errno;
	msleep(10);
	snprintf(buf, sizeof buf, "write(fd, 1 byte) %zd%s%s, server's write handler ran %d time(s)", r,
		 r < 0 ? " " : "", r < 0 ? ename(e) : "", GET(sh->n_write) - w0);
	return buf;
}

static int srvopen(void) {
	int fd;
	while ((fd = open(srvpath, O_RDWR)) == -1 && errno == EINTR)
		;
	if (fd == -1)
		die(srvpath);
	return fd;
}

/* Close until it does not fail with EINTR. No signals are expected. */
static void cleanclose(int fd) {
	while (close(fd) == -1 && errno == EINTR)
		;
}

static void timer_ms(int ms) {
	struct itimerval it;
	memset(&it, 0, sizeof it);
	it.it_value.tv_sec = ms / 1000;
	it.it_value.tv_usec = (ms % 1000) * 1000;
	setitimer(ITIMER_REAL, &it, NULL);
}

/* A thread with every signal blocked. */
static void startthread(pthread_t *t, void *(*fn)(void *), void *arg) {
	sigset_t all, old;
	sigfillset(&all);
	pthread_sigmask(SIG_BLOCK, &all, &old);
	if (pthread_create(t, NULL, fn, arg) != 0)
		die("pthread_create");
	pthread_sigmask(SIG_SETMASK, &old, NULL);
}

/* Ways to make the next close of a descriptor of the server wait. */
enum kind { REPLY_DUP, REPLY_OCB, SEND };
static const char *kname(enum kind k) {
	switch (k) {
	case REPLY_DUP: return "reply-blocked (close_dup sleeps 300 ms)";
	case REPLY_OCB: return "reply-blocked (close_ocb sleeps 300 ms)";
	default: return "send-blocked (server busy 300 ms with a write on another descriptor)";
	}
}

static int busyfd = -1;
static pthread_t busyt;
static void *busy(void *a) {
	(void)a;
	ssize_t r;
	while ((r = write(busyfd, "b", 1)) == -1 && errno == EINTR)
		;
	return NULL;
}

static void prepare(enum kind k) {
	switch (k) {
	case REPLY_DUP:
		PUT(sh->hold_dup, DELAY);
		break;
	case REPLY_OCB:
		PUT(sh->hold_ocb, DELAY);
		break;
	case SEND: {
		busyfd = srvopen();
		int h0 = GET(sh->n_write_held);
		PUT(sh->hold_write, DELAY);
		startthread(&busyt, busy, NULL);
		double t0 = now();
		while (GET(sh->n_write_held) == h0 && now() - t0 < 2)
			msleep(1);
		if (GET(sh->n_write_held) == h0)
			die("server did not take the busy write");
		break;
	}
	}
}

/* After the measured call, let the server finish. For SEND, end the busy
 * write and close its descriptor. Returns the server's counters from
 * before the busy descriptor was closed. */
static struct snap finish(enum kind k) {
	if (k == SEND)
		pthread_join(busyt, NULL);
	settle();
	struct snap s = snap();
	if (k == SEND) {
		cleanclose(busyfd);
		busyfd = -1;
		settle();
	}
	PUT(sh->hold_dup, 0);
	PUT(sh->hold_ocb, 0);
	PUT(sh->hold_write, 0);
	return s;
}

struct res {
	int r, e, sigs;
	double ms;
};

/* close(fd) with SIGALRM at SIGAT ms. */
static struct res alarmed_close(int fd) {
	struct res x;
	int a0 = nalrm;
	timer_ms(SIGAT);
	double t0 = now();
	x.r = close(fd);
	x.e = errno;
	x.ms = (now() - t0) * 1e3;
	msleep(SIGAT + 20 > x.ms ? (int)(SIGAT + 20 - x.ms) : 1);
	timer_ms(0);
	x.sigs = nalrm - a0;
	return x;
}

static const char *rstr(const char *call, struct res x) {
	static char buf[4][96];
	static int k;
	k = (k + 1) % 4;
	if (x.r == 0)
		snprintf(buf[k], 96, "%s 0 after %.0f ms", call, x.ms);
	else
		snprintf(buf[k], 96, "%s -1 %s after %.0f ms", call, ename(x.e), x.ms);
	return buf[k];
}

static void step1(void) {
	struct snap a = snap();
	int fd = srvopen();
	struct res x = {0, 0, 0, 0};
	double t0 = now();
	x.r = close(fd);
	x.e = errno;
	x.ms = (now() - t0) * 1e3;
	settle();
	struct snap b = snap();
	const char *st = fdstate(fd);
	int fd2 = srvopen();
	printf("1. [%s] open gave descriptor %d; %s; server: %s; descriptor afterwards: %s; next open gives %d (%s)\n", V,
	       fd, rstr("close", x), saw(a, b), st, fd2, fd2 == fd ? "the same number" : "another number");
	cleanclose(fd2);
	settle();
}

/* Follow-ups after an interrupted close. */
enum follow { F_NONE, F_RETRY_NOW, F_RETRY_AFTER, F_DETACH_ALONE, F_DETACH_OTHER };

static void interrupted(enum kind k, enum follow f) {
	int other = f == F_DETACH_OTHER ? srvopen() : -1;
	int fd = srvopen();
	settle();
	struct snap a = snap();
	prepare(k);
	struct res x = alarmed_close(fd);
	struct res y;
	double t0;
	if (x.r == -1 && f == F_RETRY_NOW) {
		/* the server is still busy with the first one */
		t0 = now();
		y.r = close(fd);
		y.e = errno;
		y.ms = (now() - t0) * 1e3;
		struct snap b = finish(k);
		printf("3. [%s] %s, interrupted (%s), then close again at once: %s; server for both: %s; descriptor afterwards: %s\n",
		       V, kname(k), rstr("close", x), rstr("close", y), saw(a, b), fdstate(fd));
		if (y.r == -1)
			cleanclose(fd);
		if (other != -1)
			cleanclose(other);
		settle();
		return;
	}
	settle();
	struct snap b = snap();
	int waiting = GET(sh->end_waiting), ureq = GET(sh->end_unblockreq);
	if (f == F_NONE) {
		printf("2. [%s] %s, SIGALRM at %d ms: %s, SIGALRM handled %d; server: %s", V, kname(k), SIGAT,
		       rstr("close", x), x.sigs, saw(a, b));
		if (k != SEND)
			printf("; at the end of the delayed handler the client was %s",
			       waiting ? (ureq ? "still waiting, with _NTO_MI_UNBLOCK_REQ set" : "still waiting")
				       : "no longer waiting (MsgInfo failed)");
		printf("; descriptor afterwards: %s", fdstate(fd));
		if (x.r == -1)
			printf("; %s", writes(fd));
		printf("\n");
	}
	if (x.r == 0) {
		finish(k);
		if (f != F_NONE)
			printf("%d. [%s] %s: close was not interrupted (0 after %.0f ms), nothing to follow up\n",
			       f <= F_RETRY_AFTER ? 3 : 4, V, kname(k), x.ms);
		if (other != -1)
			cleanclose(other);
		settle();
		return;
	}
	struct snap c, d;
	switch (f) {
	case F_NONE:
		finish(k);
		cleanclose(fd);
		break;
	case F_RETRY_NOW:
	case F_RETRY_AFTER:
		finish(k);
		c = snap();
		t0 = now();
		y.r = close(fd);
		y.e = errno;
		y.ms = (now() - t0) * 1e3;
		settle();
		d = snap();
		printf("3. [%s] %s, interrupted (%s), then close again after the server had finished its handler: %s; server for the second close: %s; descriptor afterwards: %s\n",
		       V, kname(k), rstr("close", x), rstr("close", y), saw(c, d), fdstate(fd));
		if (y.r == -1)
			cleanclose(fd);
		break;
	case F_DETACH_ALONE:
	case F_DETACH_OTHER:
		finish(k);
		c = snap();
		int r = ConnectDetach(fd);
		int e = errno;
		msleep(500);
		d = snap();
		printf("4. [%s] %s, interrupted (%s), then ConnectDetach(fd) with %s: %d%s%s; descriptor afterwards: %s; server within 500 ms: %s\n",
		       V, kname(k), rstr("close", x),
		       f == F_DETACH_ALONE ? "no other connection to the server" : "a second descriptor of the server open",
		       r, r == -1 ? " " : "", r == -1 ? ename(e) : "", fdstate(fd), saw(c, d));
		if (f == F_DETACH_OTHER) {
			struct snap g = snap();
			cleanclose(other);
			other = -1;
			msleep(500);
			struct snap h = snap();
			printf("4. [%s] %s: then close of the second descriptor (the last connection): server within 500 ms: %s; OCBs allocated %d, freed %d since the server started\n",
			       V, kname(k), saw(g, h), h.alloc, h.freed);
		}
		break;
	}
	if (other != -1)
		cleanclose(other);
	settle();
}

/* Step 5: signal blocked, pthread_kill, default disposition. */
struct killer {
	pthread_t target;
	int sig, ms;
};
static void *killafter(void *a) {
	struct killer *k = a;
	msleep(k->ms);
	pthread_kill(k->target, k->sig);
	return NULL;
}

static void step5(enum kind k) {
	struct sigaction sa, old;
	sigset_t set, oset;
	for (int mode = 0; mode < 4; mode++) {
		int fd = srvopen();
		settle();
		struct snap a = snap();
		prepare(k);
		struct res x;
		int u0 = nurg, a0 = nalrm, pend = 0;
		pthread_t kt;
		struct killer kk = {pthread_self(), SIGURG, SIGAT};
		if (mode == 3) {
			memset(&sa, 0, sizeof sa);
			sa.sa_handler = SIG_DFL;
			sigaction(SIGURG, &sa, &old);
		}
		if (mode == 0 || mode == 2) {
			sigemptyset(&set);
			sigaddset(&set, mode == 0 ? SIGALRM : SIGURG);
			pthread_sigmask(SIG_BLOCK, &set, &oset);
		}
		if (mode == 0)
			timer_ms(SIGAT);
		else
			startthread(&kt, killafter, &kk);
		double t0 = now();
		x.r = close(fd);
		x.e = errno;
		x.ms = (now() - t0) * 1e3;
		if (mode != 0)
			pthread_join(kt, NULL);
		else
			msleep(x.ms < SIGAT + 20 ? (int)(SIGAT + 20 - x.ms) : 1);
		int during = mode == 0 ? nalrm - a0 : nurg - u0;
		if (mode == 0 || mode == 2) {
			sigset_t p;
			sigpending(&p);
			pend = sigismember(&p, mode == 0 ? SIGALRM : SIGURG);
			pthread_sigmask(SIG_SETMASK, &oset, NULL);
		}
		if (mode == 3)
			sigaction(SIGURG, &old, NULL);
		int after = mode == 0 ? nalrm - a0 : nurg - u0;
		struct snap b = finish(k);
		const char *how[] = {"SIGALRM at 100 ms, blocked in the calling thread during close (pthread_sigmask)",
				     "SIGURG sent with pthread_kill to the calling thread at 100 ms, handler installed (sigaction, no flags)",
				     "SIGURG sent with pthread_kill at 100 ms, blocked in the calling thread during close",
				     "SIGURG sent with pthread_kill at 100 ms, disposition SIG_DFL (default action: ignore)"};
		printf("5. [%s] %s, %s: %s; handler ran %d time(s) during close", V, kname(k), how[mode], rstr("close", x),
		       during);
		if (mode == 0 || mode == 2)
			printf(", pending at the end of close: %s, handled after unblocking: %d", pend ? "yes" : "no",
			       after - during);
		printf("; server: %s", saw(a, b));
		if (x.r == -1) {
			printf("; descriptor afterwards: %s", fdstate(fd));
			cleanclose(fd);
		}
		printf("\n");
		settle();
	}
}

/* Step 7: dup2 onto a descriptor of the server, and dup2 of one. */
static const char *refers(int fd, struct stat *srv, struct stat *nul) {
	struct stat st;
	if (fcntl(fd, F_GETFD) == -1)
		return "nothing (F_GETFD EBADF)";
	if (fstat(fd, &st) == -1)
		return errno == EBADF ? "a connection the server no longer knows (fstat EBADF)" : "something (fstat failed)";
	if (st.st_dev == nul->st_dev && st.st_ino == nul->st_ino)
		return "/dev/null";
	if (st.st_dev == srv->st_dev && st.st_ino == srv->st_ino)
		return "the server";
	return "something else";
}

/* dup2(from, to) with SIGALRM at SIGAT ms. r is 0 on success. */
static struct res alarmed_dup2(int from, int to) {
	struct res x;
	int a0 = nalrm;
	timer_ms(SIGAT);
	double t0 = now();
	x.r = dup2(from, to) == -1 ? -1 : 0;
	x.e = errno;
	x.ms = (now() - t0) * 1e3;
	msleep(x.ms < SIGAT + 20 ? (int)(SIGAT + 20 - x.ms) : 1);
	timer_ms(0);
	x.sigs = nalrm - a0;
	return x;
}

/* dup2 sends _IO_CLOSE to the server of the target, if it is open, and
 * then _IO_DUP to the server of the source. With srcsrv set, the source
 * is the server's descriptor and the target is /dev/null. The server is
 * busy, so the _IO_DUP waits. Otherwise the source is /dev/null and the
 * target is the server's descriptor, whose close waits as k says. */
static void step7(enum kind k, int srcsrv) {
	struct stat ssrv, snul;
	int nul = open("/dev/null", O_RDWR);
	int fd = srvopen();
	if (nul == -1 || fstat(fd, &ssrv) == -1 || fstat(nul, &snul) == -1)
		die("step 7 setup");
	settle();
	struct snap a = snap();
	int from = srcsrv ? fd : nul, to = srcsrv ? nul : fd;
	prepare(k);
	struct res x = alarmed_dup2(from, to);
	settle();
	struct snap b = snap();
	printf("7. [%s] dup2(%s, %s), %s, SIGALRM at %d ms: %s, SIGALRM handled %d; target now refers to %s, source to %s; server: %s\n",
	       V, srcsrv ? "server descriptor" : "/dev/null descriptor", srcsrv ? "/dev/null descriptor" : "server descriptor",
	       srcsrv ? "_IO_DUP to the server send-blocked (server busy 300 ms with a write on another descriptor)" : kname(k),
	       SIGAT, rstr("dup2", x), x.sigs, refers(to, &ssrv, &snul), refers(from, &ssrv, &snul), saw(a, b));
	finish(k);
	if (x.r == -1) {
		struct snap c = snap();
		double t0 = now();
		struct res y;
		y.r = dup2(from, to) == -1 ? -1 : 0;
		y.e = errno;
		y.ms = (now() - t0) * 1e3;
		settle();
		struct snap d = snap();
		printf("7. [%s] then dup2 again: %s; target now refers to %s; server: %s\n", V, rstr("dup2", y),
		       refers(to, &ssrv, &snul), saw(c, d));
	}
	cleanclose(nul);
	cleanclose(fd);
	settle();
}

/* Step 8: the callers of close inside libc retry after EINTR when
 * __libc_close_retry is set. The step runs fclose of a stream on the
 * server while the server is busy. */
static void step8(const char *tag) {
	struct snap a = snap();
	FILE *f;
	while ((f = fopen(srvpath, "r+")) == NULL && errno == EINTR)
		;
	if (f == NULL)
		die("fopen");
	settle();
	prepare(SEND);
	struct res x;
	int a0 = nalrm;
	timer_ms(SIGAT);
	double t0 = now();
	x.r = fclose(f) == 0 ? 0 : -1;
	x.e = errno;
	x.ms = (now() - t0) * 1e3;
	msleep(x.ms < SIGAT + 20 ? (int)(SIGAT + 20 - x.ms) : 1);
	timer_ms(0);
	x.sigs = nalrm - a0;
	struct snap b = finish(SEND);
	printf("8. [%s] __libc_close_retry %d: fclose of a stream on the server, %s, SIGALRM at %d ms: %s, SIGALRM handled %d; server: %s\n",
	       tag, __libc_close_retry, kname(SEND), SIGAT, rstr("fclose", x), x.sigs, saw(a, b));
}

/* ------------------------------------------------------ step 6: real servers */

static volatile int flood_stop;
static long flood_sent;
static void *flood(void *a) {
	pthread_t t = *(pthread_t *)a;
	struct timespec next;
	clock_gettime(CLOCK_MONOTONIC, &next);
	while (!flood_stop) {
		/* every millisecond, on absolute deadlines */
		next.tv_nsec += 1000000;
		if (next.tv_nsec >= 1000000000) {
			next.tv_nsec -= 1000000000;
			next.tv_sec++;
		}
		while (clock_nanosleep(CLOCK_MONOTONIC, TIMER_ABSTIME, &next, NULL) == EINTR)
			;
		pthread_kill(t, SIGUSR1);
		flood_sent++;
	}
	return NULL;
}

struct cstat {
	long closes, intr, still, retries, other;
};

/* close(fd) under the flood. On EINTR, record whether fd is still
 * allocated, and close it until done. */
static void cclose(int fd, struct cstat *c) {
	c->closes++;
	if (close(fd) == 0)
		return;
	if (errno != EINTR) {
		c->other++;
		return;
	}
	c->intr++;
	if (fcntl(fd, F_GETFD) != -1)
		c->still++;
	int r;
	do {
		c->retries++;
		r = close(fd);
	} while (r == -1 && errno == EINTR);
}

static void wall(int fd, const void *p, size_t n) {
	const char *b = p;
	while (n > 0) {
		ssize_t r = write(fd, b, n);
		if (r == -1 && errno == EINTR)
			continue;
		if (r <= 0)
			die("write");
		b += r;
		n -= r;
	}
}

static int ropen(const char *path, int flags, int mode) {
	int fd;
	while ((fd = open(path, flags, mode)) == -1 && errno == EINTR)
		;
	return fd;
}

#define MB (1 << 20)
static char *chunk;

/* Write mb MB stamped with round r. */
static void writefile(int fd, int mb, int r) {
	for (int i = 0; i < mb; i++) {
		long long stamp = (long long)r << 32 | i;
		memcpy(chunk, &stamp, sizeof stamp);
		wall(fd, chunk, MB);
	}
}

/* Read the file back. Returns 1 if every chunk is as written in round r. */
static int checkfile(const char *path, int mb, int r) {
	int fd = ropen(path, O_RDONLY, 0);
	if (fd == -1)
		return 0;
	static char *rb;
	if (rb == NULL)
		rb = malloc(MB);
	int ok = 1;
	for (int i = 0; i < mb && ok; i++) {
		size_t got = 0;
		while (got < MB) {
			ssize_t n = read(fd, rb + got, MB - got);
			if (n == -1 && errno == EINTR)
				continue;
			if (n <= 0)
				break;
			got += n;
		}
		long long stamp = (long long)r << 32 | i;
		if (got != MB || memcmp(rb, &stamp, sizeof stamp) != 0 ||
		    memcmp(rb + sizeof stamp, chunk + sizeof stamp, MB - sizeof stamp) != 0)
			ok = 0;
	}
	cleanclose(fd);
	return ok;
}

static void filerounds(const char *what, int rounds, int mb, double maxsec) {
	struct cstat c = {0, 0, 0, 0, 0};
	long checked = 0, bad = 0, badintr = 0, s0 = flood_sent, h0 = nusr1;
	double t0 = now();
	int r;
	for (r = 0; r < rounds && now() - t0 < maxsec; r++) {
		int fd = ropen("closeintr.f", O_WRONLY | O_CREAT | O_TRUNC, 0644);
		if (fd == -1)
			die("closeintr.f");
		writefile(fd, mb, r);
		long i0 = c.intr;
		cclose(fd, &c);
		if (c.intr != i0 || r % 100 == 0) {
			checked++;
			if (!checkfile("closeintr.f", mb, r)) {
				bad++;
				if (c.intr != i0)
					badintr++;
			}
		}
	}
	printf("6. %s: %d rounds in %.0f s (%ld signals sent, %ld handled): %ld closes, %ld failed with EINTR (descriptor still allocated after %ld of them, closed by %ld further close calls), %ld failed otherwise; file read back after %ld closes (every EINTR and every 100th round): %ld differed from what was written (%ld after an EINTR)\n",
	       what, r, now() - t0, flood_sent - s0, (long)(nusr1 - h0), c.closes, c.intr, c.still,
	       c.retries, c.other, checked, bad, badintr);
	unlink("closeintr.f");
}

/* Several threads write and close files at the same time, so that the
 * file system has more requests than it serves concurrently. Every
 * thread gets SIGUSR1 every millisecond. */
enum { NBUSY = 8 };
static pthread_t busyth[NBUSY];
static volatile int busy_stop;
static long busy_sent;
static struct cstat busyc[NBUSY];
static long busychecked[NBUSY], busybad[NBUSY], busyrounds[NBUSY];

static void *busyflood(void *a) {
	(void)a;
	struct timespec next;
	clock_gettime(CLOCK_MONOTONIC, &next);
	while (!busy_stop) {
		next.tv_nsec += 1000000;
		if (next.tv_nsec >= 1000000000) {
			next.tv_nsec -= 1000000000;
			next.tv_sec++;
		}
		while (clock_nanosleep(CLOCK_MONOTONIC, TIMER_ABSTIME, &next, NULL) == EINTR)
			;
		for (int i = 0; i < NBUSY; i++) {
			pthread_kill(busyth[i], SIGUSR1);
			busy_sent++;
		}
	}
	return NULL;
}

static void *busywriter(void *a) {
	int id = (int)(intptr_t)a;
	sigset_t u;
	sigemptyset(&u);
	sigaddset(&u, SIGUSR1);
	pthread_sigmask(SIG_UNBLOCK, &u, NULL);
	char name[32];
	snprintf(name, sizeof name, "closeintr.b%d", id);
	char *buf = malloc(MB), *rb = malloc(MB);
	if (buf == NULL || rb == NULL)
		die("malloc");
	memcpy(buf, chunk, MB);
	for (long r = 0; !busy_stop; r++) {
		int fd = ropen(name, O_WRONLY | O_CREAT | O_TRUNC, 0644);
		if (fd == -1)
			die(name);
		long long stamp = (long long)id << 48 | r;
		memcpy(buf, &stamp, sizeof stamp);
		wall(fd, buf, MB);
		long i0 = busyc[id].intr;
		cclose(fd, &busyc[id]);
		busyrounds[id]++;
		if (busyc[id].intr != i0 || r % 100 == 0) {
			busychecked[id]++;
			int ok = 0;
			fd = ropen(name, O_RDONLY, 0);
			if (fd != -1) {
				size_t got = 0;
				while (got < MB) {
					ssize_t n = read(fd, rb + got, MB - got);
					if (n == -1 && errno == EINTR)
						continue;
					if (n <= 0)
						break;
					got += n;
				}
				ok = got == MB && memcmp(rb, buf, MB) == 0;
				cleanclose(fd);
			}
			if (!ok)
				busybad[id]++;
		}
	}
	unlink(name);
	free(buf);
	free(rb);
	return NULL;
}

static void filebusy(int seconds, const char *tag) {
	busy_stop = 0;
	busy_sent = 0;
	for (int i = 0; i < NBUSY; i++)
		startthread(&busyth[i], busywriter, (void *)(intptr_t)i);
	pthread_t ft;
	startthread(&ft, busyflood, NULL);
	double t0 = now();
	msleep(seconds * 1000);
	busy_stop = 1;
	pthread_join(ft, NULL);
	struct cstat c = {0, 0, 0, 0, 0};
	long rounds = 0, checked = 0, bad = 0;
	for (int i = 0; i < NBUSY; i++) {
		pthread_join(busyth[i], NULL);
		c.closes += busyc[i].closes;
		c.intr += busyc[i].intr;
		c.still += busyc[i].still;
		c.retries += busyc[i].retries;
		c.other += busyc[i].other;
		rounds += busyrounds[i];
		checked += busychecked[i];
		bad += busybad[i];
	}
	printf("6. %s%d threads each writing 1 MB to its own qnx6 file and closing it without fsync, SIGUSR1 to every thread every millisecond, %.0f s (%ld signals sent): %ld closes, %ld failed with EINTR (descriptor still allocated after %ld of them, closed by %ld further close calls), %ld failed otherwise; file read back after %ld closes (every EINTR and every 100th round of a thread): %ld differed\n",
	       tag, NBUSY, now() - t0, busy_sent, c.closes, c.intr, c.still, c.retries, c.other, checked, bad);
}

/* A child that maps and touches memory until about target MB are free,
 * never letting free memory fall below floor MB, for at most 60 s. */
static void hog_main(int target, int floor) {
	signal(SIGALRM, SIG_DFL);
	signal(SIGUSR1, SIG_DFL);
	alarm(60);
	char *maps[512];
	int n = 0;
	const size_t sz = 16 * MB;
	PUT(sh->hog_min_free_mb, 1 << 30);
	for (;;) {
		long long f = freemem() / MB;
		if (f < GET(sh->hog_min_free_mb))
			PUT(sh->hog_min_free_mb, (int)f);
		if (f < floor + 8 && n > 0) {
			munmap(maps[--n], sz);
		} else if (f > target + 16 && n < 512) {
			char *p = mmap(NULL, sz, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANON, -1, 0);
			if (p != MAP_FAILED) {
				for (size_t o = 0; o < sz; o += 4096)
					p[o] = 1;
				maps[n++] = p;
			}
		} else
			PUT(sh->hog_ready, 1);
		PUT(sh->hog_mb, n * 16);
		PUT(sh->hog_free_mb, (int)(freemem() / MB));
		msleep(f > target + 16 ? 1 : 100);
	}
}

static void step6(void) {
	chunk = malloc(MB);
	if (chunk == NULL)
		die("malloc");
	for (int i = 0; i < MB; i++)
		chunk[i] = (char)(i * 7 + 3);
	int rounds = 2000, mb = 64;
	if (filerounds_arg > 0)
		rounds = filerounds_arg;

	/* The servers of the descriptors below, and whether their channels
	 * have _NTO_CHF_UNBLOCK. With that flag, a reply-blocked close can
	 * only end with EINTR if the server replies EINTR. */
	{
		int fd = ropen("closeintr.f", O_WRONLY | O_CREAT | O_TRUNC, 0644), p[2] = {-1, -1};
		if (fd == -1 || pipe(p) == -1)
			die("step 6 setup");
		serverflags("qnx6 file", fd);
		serverflags("pipe", p[0]);
		cleanclose(fd);
		cleanclose(p[0]);
		cleanclose(p[1]);
		int s = socket(AF_INET, SOCK_STREAM, 0);
		if (s == -1)
			die("socket");
		serverflags("TCP socket", s);
		cleanclose(s);
		fd = ropen("/dev/null", O_RDWR, 0);
		serverflags("/dev/null", fd);
		cleanclose(fd);
		int m = posix_openpt(O_RDWR | O_NOCTTY);
		char name[64];
		if (m == -1 || grantpt(m) == -1 || unlockpt(m) == -1 || ptsname_r(m, name, sizeof name) == -1)
			die("pty");
		fd = ropen(name, O_RDWR | O_NOCTTY, 0);
		serverflags("pty master", m);
		serverflags("pty slave", fd);
		cleanclose(fd);
		cleanclose(m);
	}

	pthread_t self = pthread_self(), ft;
	flood_stop = 0;
	startthread(&ft, flood, &self);

	char what[128];
	snprintf(what, sizeof what, "qnx6 file in the current directory, %d MB written, close without fsync", mb);
	filerounds(what, rounds, mb, 1e9);
	filebusy(60, "");

	/* Low memory. */
	long long f0 = freemem() / MB;
	if (f0 < 400) {
		printf("6. low memory: skipped, only %lld MB free at the start\n", f0);
	} else {
		fflush(stdout);
		PUT(sh->hog_ready, 0);
		while ((hogpid = fork()) == -1 && errno == EINTR)
			;
		if (hogpid == -1)
			die("fork");
		if (hogpid == 0)
			hog_main(300, 250);
		double t0 = now();
		while (!GET(sh->hog_ready) && now() - t0 < 20)
			msleep(50);
		printf("6. low memory: %lld MB free before; a second process mapped and touched %d MB in %.1f s, leaving %d MB free\n",
		       f0, GET(sh->hog_mb), now() - t0, GET(sh->hog_free_mb));
		snprintf(what, sizeof what, "with about 300 MB free: qnx6 file, %d MB written, close without fsync", mb);
		filerounds(what, rounds, mb, (60 - (now() - t0) - 8) / 2);
		int left = (int)(60 - (now() - t0) - 8);
		if (left >= 2)
			filebusy(left, "with about 300 MB free: ");
		kill(hogpid, SIGKILL);
		waitpid(hogpid, NULL, 0);
		hogpid = -1;
		msleep(500);
		printf("6. low memory: the second process ended; lowest free memory it saw %d MB; %lld MB free now\n",
		       GET(sh->hog_min_free_mb), freemem() / MB);
	}
	/* Pipe. */
	{
		struct cstat w = {0, 0, 0, 0, 0}, rd = {0, 0, 0, 0, 0};
		long s0 = flood_sent;
		double t0 = now();
		for (int r = 0; r < 2000; r++) {
			int p[2];
			while (pipe(p) == -1)
				if (errno != EINTR)
					die("pipe");
			wall(p[1], chunk, 4096);
			cclose(p[1], &w);
			cclose(p[0], &rd);
		}
		printf("6. pipe with 4 KB unread: 2000 rounds in %.1f s (%ld signals): write end %ld closes, %ld EINTR (still allocated %ld), %ld other; read end %ld closes, %ld EINTR (still allocated %ld), %ld other\n",
		       now() - t0, flood_sent - s0, w.closes, w.intr, w.still, w.other, rd.closes, rd.intr, rd.still,
		       rd.other);
	}

	/* TCP. */
	{
		int l = socket(AF_INET, SOCK_STREAM, 0);
		struct sockaddr_in sin;
		memset(&sin, 0, sizeof sin);
		sin.sin_len = sizeof sin;
		sin.sin_family = AF_INET;
		sin.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
		socklen_t sl = sizeof sin;
		if (l == -1 || bind(l, (struct sockaddr *)&sin, sizeof sin) == -1 || listen(l, 16) == -1 ||
		    getsockname(l, (struct sockaddr *)&sin, &sl) == -1)
			die("tcp listener");
		struct cstat cc = {0, 0, 0, 0, 0}, ac = {0, 0, 0, 0, 0};
		long s0 = flood_sent;
		double t0 = now();
		sigset_t u, o;
		sigemptyset(&u);
		sigaddset(&u, SIGUSR1);
		for (int r = 0; r < 2000; r++) {
			/* connect and accept with SIGUSR1 blocked, as setup only */
			pthread_sigmask(SIG_BLOCK, &u, &o);
			int c = socket(AF_INET, SOCK_STREAM, 0);
			if (c == -1 || connect(c, (struct sockaddr *)&sin, sizeof sin) == -1)
				die("connect");
			int a = accept(l, NULL, NULL);
			if (a == -1)
				die("accept");
			pthread_sigmask(SIG_SETMASK, &o, NULL);
			wall(c, chunk, 4096);
			cclose(c, &cc);
			cclose(a, &ac);
		}
		cleanclose(l);
		printf("6. TCP over loopback, 4 KB sent and unread: 2000 rounds in %.1f s (%ld signals): connecting side %ld closes, %ld EINTR (still allocated %ld), %ld other; accepted side %ld closes, %ld EINTR (still allocated %ld), %ld other\n",
		       now() - t0, flood_sent - s0, cc.closes, cc.intr, cc.still, cc.other, ac.closes, ac.intr, ac.still,
		       ac.other);
	}

	/* /dev/null. */
	{
		struct cstat c = {0, 0, 0, 0, 0};
		long s0 = flood_sent;
		double t0 = now();
		for (int r = 0; r < 2000; r++) {
			int fd = ropen("/dev/null", O_RDWR, 0);
			if (fd == -1)
				die("/dev/null");
			cclose(fd, &c);
		}
		printf("6. /dev/null: 2000 rounds in %.1f s (%ld signals): %ld closes, %ld EINTR (still allocated %ld), %ld other\n",
		       now() - t0, flood_sent - s0, c.closes, c.intr, c.still, c.other);
	}

	/* pty. */
	{
		struct cstat m = {0, 0, 0, 0, 0}, s = {0, 0, 0, 0, 0};
		long s0 = flood_sent;
		double t0 = now();
		int r;
		for (r = 0; r < 2000; r++) {
			int mfd;
			while ((mfd = posix_openpt(O_RDWR | O_NOCTTY)) == -1 && errno == EINTR)
				;
			if (mfd == -1)
				die("posix_openpt");
			while (grantpt(mfd) == -1)
				if (errno != EINTR)
					die("grantpt");
			while (unlockpt(mfd) == -1)
				if (errno != EINTR)
					die("unlockpt");
			char name[64];
			while (ptsname_r(mfd, name, sizeof name) == -1)
				if (errno != EINTR)
					die("ptsname_r");
			int sfd = ropen(name, O_RDWR | O_NOCTTY, 0);
			if (sfd == -1)
				die(name);
			wall(sfd, "line\n", 5);
			cclose(sfd, &s);
			cclose(mfd, &m);
		}
		printf("6. pty: %d rounds in %.1f s (%ld signals): slave %ld closes, %ld EINTR (still allocated %ld), %ld other; master %ld closes, %ld EINTR (still allocated %ld), %ld other\n",
		       r, now() - t0, flood_sent - s0, s.closes, s.intr, s.still, s.other, m.closes, m.intr, m.still,
		       m.other);
	}

	flood_stop = 1;
	pthread_join(ft, NULL);
	free(chunk);
}

/* Channel flags of the server behind fd. ConnectServerInfo finds the
 * server, and DCMD_PROC_CHANNELS on that process gives the flags. */
static void serverflags(const char *what, int fd) {
	struct _server_info si;
	if (ConnectServerInfo(0, fd, &si) != fd) {
		printf("6. %s: ConnectServerInfo failed: %s\n", what, strerror(errno));
		return;
	}
	char p[64], exe[256] = "?";
	snprintf(p, sizeof p, "/proc/%d/exefile", si.pid);
	int e = open(p, O_RDONLY);
	if (e != -1) {
		ssize_t n = read(e, exe, sizeof exe - 1);
		exe[n > 0 ? n : 0] = 0;
		while (n > 0 && (exe[n - 1] == '\n' || exe[n - 1] == 0))
			exe[--n] = 0;
		close(e);
	}
	snprintf(p, sizeof p, "/proc/%d/as", si.pid);
	int a = open(p, O_RDONLY);
	debug_channel_t ch[64];
	int n = 0;
	if (a == -1 || devctl(a, DCMD_PROC_CHANNELS, ch, sizeof ch, &n) != EOK) {
		printf("6. %s: server pid %d (%s), chid %d: DCMD_PROC_CHANNELS failed\n", what, si.pid, exe, si.chid);
		if (a != -1)
			close(a);
		return;
	}
	close(a);
	if (n > 64)
		n = 64;
	for (int i = 0; i < n; i++)
		if ((int)ch[i].chid == si.chid) {
			printf("6. %s: server pid %d (%s), chid %d, channel flags %#x (_NTO_CHF_UNBLOCK %s)\n", what, si.pid,
			       exe, si.chid, ch[i].flags, ch[i].flags & _NTO_CHF_UNBLOCK ? "set" : "clear");
			return;
		}
	printf("6. %s: server pid %d (%s): chid %d not among its %d channels\n", what, si.pid, exe, si.chid, n);
}

static int leftover(void) {
	DIR *d = opendir("/dev");
	if (d == NULL)
		return -1;
	int n = 0;
	struct dirent *de;
	while ((de = readdir(d)) != NULL)
		if (strncmp(de->d_name, "closeintr.", 10) == 0)
			n++;
	closedir(d);
	return n;
}

static void setup_signals(void) {
	struct sigaction sa;
	memset(&sa, 0, sizeof sa); /* no flags, as QNX has no SA_RESTART */
	sa.sa_handler = onalrm;
	sigaction(SIGALRM, &sa, NULL);
	sa.sa_handler = onurg;
	sigaction(SIGURG, &sa, NULL);
	sa.sa_handler = onusr1;
	sigaction(SIGUSR1, &sa, NULL);
	sa.sa_handler = onfatal;
	sigaction(SIGINT, &sa, NULL);
	sigaction(SIGTERM, &sa, NULL);
	sigaction(SIGHUP, &sa, NULL);
	sigaction(SIGPIPE, &sa, NULL);
	atexit(stop_children);
}

int main(int argc, char **argv) {
	setvbuf(stdout, NULL, _IOLBF, 0);
	sh = mmap(NULL, sizeof *sh, PROT_READ | PROT_WRITE, MAP_SHARED | MAP_ANON, -1, 0);
	if (sh == MAP_FAILED)
		die("mmap shared");
	setup_signals();

	/* The arguments are for development, and the evidence run passes
	 * none. They are noretry, which is internal, debug, only6 and no6. */
	int only6 = 0, skip6 = 0;
	for (int i = 1; i < argc; i++) {
		if (strcmp(argv[i], "noretry") == 0) {
			start_server("U1", 0, 1);
			step8("LIBC_CLOSE_NO_RETRY=1");
			stop_children();
			return 0;
		}
		debug |= strcmp(argv[i], "debug") == 0;
		only6 |= strcmp(argv[i], "only6") == 0;
		skip6 |= strcmp(argv[i], "no6") == 0;
		if (strncmp(argv[i], "rounds=", 7) == 0)
			filerounds_arg = atoi(argv[i] + 7);
	}

	printf("0. this process: __libc_close_retry = %d (LIBC_CLOSE_NO_RETRY %s in the environment)\n",
	       __libc_close_retry, getenv("LIBC_CLOSE_NO_RETRY") ? "set" : "not set");

	if (!only6) {
		static const struct {
			const char *name;
			int nounblock, nthreads;
		} vs[] = {{"U1", 0, 1}, {"N1", 1, 1}, {"U2", 0, 2}};
		for (int v = 0; v < 3; v++) {
			start_server(vs[v].name, vs[v].nounblock, vs[v].nthreads);
			step1();
			enum kind kinds[] = {REPLY_DUP, REPLY_OCB, SEND};
			int nk = vs[v].nthreads > 1 ? 2 : 3;
			for (int i = 0; i < nk; i++) {
				interrupted(kinds[i], F_NONE);
				interrupted(kinds[i], F_RETRY_NOW);
				interrupted(kinds[i], F_RETRY_AFTER);
				interrupted(kinds[i], F_DETACH_ALONE);
				interrupted(kinds[i], F_DETACH_OTHER);
			}
			if (vs[v].nthreads == 1) {
				step5(REPLY_DUP);
				step5(SEND);
				step7(REPLY_DUP, 0);
				step7(SEND, 0);
				step7(SEND, 1);
			}
			if (v == 0)
				step8("this process");
			stop_children();
		}

		/* step 8 again in a process started with LIBC_CLOSE_NO_RETRY=1 */
		char self[1024];
		int pf = open("/proc/self/exefile", O_RDONLY);
		ssize_t n = pf == -1 ? -1 : read(pf, self, sizeof self - 1);
		if (pf != -1)
			close(pf);
		if (n <= 0)
			die("/proc/self/exefile");
		while (n > 0 && (self[n - 1] == '\n' || self[n - 1] == 0))
			n--;
		self[n] = 0;
		int ne = 0;
		while (environ[ne])
			ne++;
		char **env = calloc(ne + 2, sizeof *env);
		memcpy(env, environ, ne * sizeof *env);
		env[ne] = "LIBC_CLOSE_NO_RETRY=1";
		char *av[] = {self, "noretry", NULL};
		pid_t pid;
		fflush(stdout);
		int se = posix_spawn(&pid, self, NULL, NULL, av, env);
		if (se != 0) {
			errno = se;
			die("posix_spawn");
		}
		int st;
		while (waitpid(pid, &st, 0) == -1 && errno == EINTR)
			;
		printf("8. (the process started with LIBC_CLOSE_NO_RETRY=1 exited with status %d)\n",
		       WIFEXITED(st) ? WEXITSTATUS(st) : -1);
	}
	if (!skip6)
		step6();

	stop_children();
	printf("9. cleanup: servers ended; /dev/closeintr.* entries left: %d\n", leftover());
	return 0;
}
