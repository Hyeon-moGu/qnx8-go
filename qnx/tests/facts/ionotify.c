/* Facts about whether the native I/O notification of QNX 8.0, ionotify()
 * with a pulse delivered to a channel, can carry the network poller of
 * the Go runtime in place of poll(). For every kind of descriptor that Go
 * puts into the poller, the poller needs:
 *   - a one-shot readiness notification that can be armed without losing
 *     a wake-up
 *   - a notification that identifies the descriptor, so that one for a
 *     closed and reused descriptor can be recognised
 *   - a wait with a timeout that another thread can interrupt
 * Steps:
 *  1. which descriptor kinds accept ionotify() and deliver the pulse when
 *     the condition becomes true, and a TCP connect() in progress
 *  2. what each action does on a pipe, a Unix socket, a TCP socket and a
 *     pty:
 *       - a condition already met
 *       - one-shot arming, and arming again
 *       - input and output armed separately
 *       - disarming
 *       - close and dup
 *       - a peer that closes
 *     Then (2.12) the race between a read that found nothing and the arm,
 *     against a concurrent writer.
 *  3. event registration (MsgRegisterEvent): what an unregistered event
 *     does, the scope of a registration, reuse and limits. Also what a
 *     notification armed with an unregistered or re-registered event
 *     does.
 *  4. which bits of the code and the value of a pulse arrive
 *  5. MsgReceivePulse with TimerTimeout:
 *       - zero, 0.1 ms, 1 ms, 10 ms and infinite waits
 *       - a signal during the wait and before it
 *       - a timeout armed for a receive that does not block
 *       - many queued pulses
 *       - priorities
 *       - a wake-up by MsgSendPulse from another thread and from a signal
 *         handler
 *  6. 900 idle TCP connections armed at once, an arm of one more, and a
 *     write to one of the armed
 * Pulses go to a private channel through a side-channel connection.
 * Unless a step says otherwise, an event is a pulse with priority
 * SIGEV_PULSE_PRIO_INHERIT registered for the server of the descriptor,
 * by MsgRegisterEvent with the descriptor as coid. Every wait for a pulse
 * has a timeout, so a pulse that does not come is reported as "none".
 * The program prints results and no durations. Output lines start with
 * the number of the step. */
#include <arpa/inet.h>
#include <errno.h>
#include <fcntl.h>
#include <netinet/in.h>
#include <netinet/tcp.h>
#include <poll.h>
#include <pthread.h>
#include <signal.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/iomgr.h>
#include <sys/neutrino.h>
#include <sys/resource.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/un.h>
#include <time.h>
#include <unistd.h>

#define WAIT_MS		1000	/* longest wait for an expected pulse */
#define QUIET_MS	100	/* wait that shows that no pulse comes */
#define NREG		2000	/* registrations tried in step 3 */
#define NREGMAX		70000	/* then continued up to this many */
#define NQUEUE		10000	/* pulses queued in step 5 */
#define NQUEUEMAX	200000	/* then continued up to this many */
#define NIDLEMAX	900	/* idle connections armed in step 6 */
#define MS		1000000LL
#define ANY		_NTO_REGEVENT_ALLOW_ANY_SERVER
#define NOREG		(-100)	/* event() argument: do not register */
#define NBUF		16
#define BUFSZ		256

static int chid, coid;		/* the channel and the connection to it */
static int lasterr;		/* errno of the last arm() */

static int64_t now_ns(void) {
	struct timespec t;
	clock_gettime(CLOCK_MONOTONIC, &t);
	return t.tv_sec * 1000000000LL + t.tv_nsec;
}

/* Several result texts can be used in one printf. */
static char *buf(void) {
	static char b[NBUF][BUFSZ];
	static int i;
	return b[i++ % NBUF];
}

static const char *errname(int e) {
	switch (e) {
	case 0: return "no error";
	case EPERM: return "EPERM";
	case ENOENT: return "ENOENT";
	case ESRCH: return "ESRCH";
	case EINTR: return "EINTR";
	case EIO: return "EIO";
	case ENXIO: return "ENXIO";
	case EBADF: return "EBADF";
	case EAGAIN: return "EAGAIN";
	case ENOMEM: return "ENOMEM";
	case EACCES: return "EACCES";
	case EFAULT: return "EFAULT";
	case EBUSY: return "EBUSY";
	case EEXIST: return "EEXIST";
	case ENODEV: return "ENODEV";
	case EISDIR: return "EISDIR";
	case EINVAL: return "EINVAL";
	case ENFILE: return "ENFILE";
	case EMFILE: return "EMFILE";
	case ENOTTY: return "ENOTTY";
	case EPIPE: return "EPIPE";
	case ENOTSUP: return "ENOTSUP";
	case EBADMSG: return "EBADMSG";
	case EOVERFLOW: return "EOVERFLOW";
	case ENOSYS: return "ENOSYS";
	case EOPNOTSUPP: return "EOPNOTSUPP";
	case EINPROGRESS: return "EINPROGRESS";
	case ENOTSOCK: return "ENOTSOCK";
	case ECONNRESET: return "ECONNRESET";
	case ENOBUFS: return "ENOBUFS";
	case ENOTCONN: return "ENOTCONN";
	case ETIMEDOUT: return "ETIMEDOUT";
	case ECONNREFUSED: return "ECONNREFUSED";
	default: {
		char *s = buf();
		snprintf(s, BUFSZ, "errno %d", e);
		return s;
	}
	}
}

/* conds names the condition bits of an ionotify() result or argument. */
static const char *conds(unsigned c) {
	static const struct { unsigned bit; const char *name; } names[] = {
		{_NOTIFY_COND_INPUT, "INPUT"}, {_NOTIFY_COND_OUTPUT, "OUTPUT"},
		{_NOTIFY_COND_OBAND, "OBAND"}, {_NOTIFY_COND_EXTEN, "EXTEN"},
		{_NOTIFY_CONDE_RDNORM, "RDNORM"}, {_NOTIFY_CONDE_WRNORM, "WRNORM"},
		{_NOTIFY_CONDE_RDBAND, "RDBAND"}, {_NOTIFY_CONDE_PRI, "PRI"},
		{_NOTIFY_CONDE_WRBAND, "WRBAND"}, {_NOTIFY_CONDE_ERR, "ERR"},
		{_NOTIFY_CONDE_HUP, "HUP"}, {_NOTIFY_CONDE_NVAL, "NVAL"},
	};
	char *s = buf();
	s[0] = 0;
	for (unsigned i = 0; i < sizeof names / sizeof names[0]; i++)
		if (c & names[i].bit) {
			snprintf(s + strlen(s), BUFSZ - strlen(s), "%s%s", s[0] ? "|" : "", names[i].name);
			c &= ~names[i].bit;
		}
	if (c)
		snprintf(s + strlen(s), BUFSZ - strlen(s), "%s%#x", s[0] ? "|" : "", c);
	return s[0] ? s : "none";
}

/* res formats an ionotify() result r with errno e. */
static const char *res(int r, int e) {
	char *s = buf();
	if (r == -1)
		snprintf(s, BUFSZ, "-1 (%s)", errname(e));
	else
		snprintf(s, BUFSZ, "%#x (%s)", (unsigned)r, conds(r));
	return s;
}

/* arm calls ionotify() and formats its result. */
static int lastres;		/* result of the last arm() */

static const char *arm(int fd, int action, int cond, const struct sigevent *ev) {
	int r = ionotify(fd, action, cond, ev);
	lasterr = r == -1 ? errno : 0;
	lastres = r;
	return res(r, lasterr);
}

/* event makes *ev a pulse to the channel of this program. The pulse has
 * code and value and the extra sigev_notify flags. event registers it for
 * the server behind fd. With fd ANY it registers it for any server, and
 * with NOREG for none. It returns the errno of MsgRegisterEvent, or 0. */
static int event(struct sigevent *ev, int code, long value, unsigned flags, int fd) {
	memset(ev, 0, sizeof *ev);
	SIGEV_PULSE_INIT(ev, coid, SIGEV_PULSE_PRIO_INHERIT, code, value);
	ev->sigev_notify |= flags;
	if (fd == NOREG)
		return 0;
	return MsgRegisterEvent(ev, fd) == -1 ? errno : 0;
}

static void unevent(struct sigevent *ev) {
	if (ev->sigev_notify & SIGEV_FLAG_HANDLE)
		MsgUnregisterEvent(ev);
}

/* precv waits up to ns nanoseconds for a pulse, or forever if ns < 0. It
 * returns 1 with the pulse in *p, 0 on timeout, or -errno. */
static int precv(int64_t ns, struct _pulse *p) {
	if (ns >= 0) {
		uint64_t t = ns;
		TimerTimeout(CLOCK_MONOTONIC, _NTO_TIMEOUT_RECEIVE, NULL, &t, NULL);
	}
	if (MsgReceivePulse(chid, p, sizeof *p, NULL) != -1)
		return 1;
	return errno == ETIMEDOUT ? 0 : -errno;
}

/* collect receives pulses until none comes for ms milliseconds. It
 * describes them by value, and by code where it is not the default 1. */
static const char *collect(int ms) {
	char *s = buf();
	struct _pulse p;
	int n = 0;
	s[0] = 0;
	while (n < 6 && precv(ms * MS, &p) == 1) {
		size_t l = strlen(s);
		snprintf(s + l, BUFSZ - l, "%s%#lx", n ? ", " : "", p.value.sival_long);
		if (p.code != 1) {
			l = strlen(s);
			snprintf(s + l, BUFSZ - l, " (code %d)", p.code);
		}
		n++;
	}
	return n ? s : "none";
}

/* waitfirst waits up to ms milliseconds for one pulse and describes it. */
static const char *waitfirst(int ms) {
	char *s = buf();
	struct _pulse p;
	int r = precv(ms * MS, &p);
	if (r == 1)
		snprintf(s, BUFSZ, "pulse with code %d, value %#lx", p.code, p.value.sival_long);
	else if (r == 0)
		snprintf(s, BUFSZ, "none within %d ms", ms);
	else
		snprintf(s, BUFSZ, "MsgReceivePulse failed, %s", errname(-r));
	return s;
}

static void drain(int fd);

/* drained reads everything from peer every 10 ms until a pulse comes, for
 * at most WAIT_MS. It describes the pulses then received. */
static const char *drained(int peer) {
	struct _pulse p;
	for (int i = 0; i < WAIT_MS / 10; i++) {
		drain(peer);
		if (precv(10 * MS, &p) == 1) {
			char *s = buf();
			snprintf(s, BUFSZ, "%#lx", p.value.sival_long);
			if (p.code != 1)
				snprintf(s + strlen(s), BUFSZ - strlen(s), " (code %d)", p.code);
			const char *more = collect(QUIET_MS);
			if (strcmp(more, "none") != 0)
				snprintf(s + strlen(s), BUFSZ - strlen(s), ", %s", more);
			return s;
		}
	}
	return "none";
}

static void flush(void) {
	struct _pulse p;
	while (precv(0, &p) == 1)
		;
}

static void sleep_ms(int ms) {
	struct timespec t = {ms / 1000, (ms % 1000) * MS};
	while (nanosleep(&t, &t) != 0 && errno == EINTR)
		;
}

static void nb(int fd) {
	fcntl(fd, F_SETFL, fcntl(fd, F_GETFL) | O_NONBLOCK);
}

static void put(int fd) {
	ssize_t r = write(fd, "x\n", 2);
	(void)r;
}

static void drain(int fd) {
	char b[4096];
	while (read(fd, b, sizeof b) > 0)
		;
}

/* fill writes to fd until even a 1-byte write fails, and repeats that
 * every 20 ms until a round writes nothing. Data still moving to a TCP
 * peer frees space. */
static long fill(int fd) {
	static char b[4096];
	long n = 0;
	for (int round = 0; round < 50; round++) {
		ssize_t w;
		long n0 = n;
		while ((w = write(fd, b, sizeof b)) > 0)
			n += w;
		for (int i = 0; i < 65536 && (w = write(fd, b, 1)) > 0; i++)
			n += w;
		if (round > 0 && n == n0)
			break;
		sleep_ms(20);
	}
	return n;
}

/* A pair of connected descriptors. in is armed for input and becomes
 * readable when trig is written to. out is armed for output and becomes
 * writable when peer is read from. other is a listener to close. */
struct pair {
	int in, out, trig, peer, other;
};

/* fixbuf gives a TCP socket fixed 16 KB buffers. io-sock otherwise grows
 * them while data moves, and a full connection becomes writable again by
 * itself. An accepted socket gets the sizes of its listener. */
static void fixbuf(int fd) {
	int sz = 16384;
	setsockopt(fd, SOL_SOCKET, SO_SNDBUF, &sz, sizeof sz);
	setsockopt(fd, SOL_SOCKET, SO_RCVBUF, &sz, sizeof sz);
}

static int tcplisten(struct sockaddr_in *sa) {
	int l = socket(AF_INET, SOCK_STREAM, 0);
	fixbuf(l);
	memset(sa, 0, sizeof *sa);
	sa->sin_family = AF_INET;
	sa->sin_addr.s_addr = htonl(INADDR_LOOPBACK);
	socklen_t sl = sizeof *sa;
	if (l < 0 || bind(l, (struct sockaddr *)sa, sizeof *sa) != 0 || listen(l, 128) != 0 ||
		getsockname(l, (struct sockaddr *)sa, &sl) != 0)
		return -1;
	return l;
}

/* tcpconn connects to the listener l at sa and returns both ends,
 * non-blocking and with TCP_NODELAY, as the net package of Go sets them. */
static int tcpconn(int l, struct sockaddr_in *sa, int *c, int *s) {
	int one = 1;
	*c = socket(AF_INET, SOCK_STREAM, 0);
	fixbuf(*c);
	if (*c < 0 || connect(*c, (struct sockaddr *)sa, sizeof *sa) != 0)
		return -1;
	*s = accept(l, NULL, NULL);
	if (*s < 0)
		return -1;
	nb(*c);
	nb(*s);
	setsockopt(*c, IPPROTO_TCP, TCP_NODELAY, &one, sizeof one);
	setsockopt(*s, IPPROTO_TCP, TCP_NODELAY, &one, sizeof one);
	return 0;
}

enum { PIPE, UNIX, TCP, PTY };

static int mkpair(int kind, struct pair *pp) {
	int f[2];
	struct sockaddr_in sa;
	pp->other = -1;
	switch (kind) {
	case PTY:
		pp->in = pp->out = posix_openpt(O_RDWR | O_NOCTTY);
		if (pp->in < 0 || grantpt(pp->in) != 0 || unlockpt(pp->in) != 0 || ptsname(pp->in) == NULL)
			return -1;
		pp->trig = pp->peer = open(ptsname(pp->in), O_RDWR | O_NOCTTY);
		if (pp->trig < 0)
			return -1;
		nb(pp->in);
		nb(pp->trig);
		return 0;
	case PIPE:
		if (pipe2(f, O_NONBLOCK) != 0)
			return -1;
		pp->in = pp->peer = f[0];
		pp->out = pp->trig = f[1];
		return 0;
	case UNIX:
		if (socketpair(AF_UNIX, SOCK_STREAM, 0, f) != 0)
			return -1;
		nb(f[0]);
		nb(f[1]);
		pp->in = pp->out = f[0];
		pp->trig = pp->peer = f[1];
		return 0;
	default:
		pp->other = tcplisten(&sa);
		if (pp->other < 0 || tcpconn(pp->other, &sa, &f[0], &f[1]) != 0)
			return -1;
		pp->in = pp->out = f[0];
		pp->trig = pp->peer = f[1];
		return 0;
	}
}

static void closefds(int *fds, int n) {
	for (int i = 0; i < n; i++)
		if (fds[i] >= 0) {
			for (int j = i + 1; j < n; j++)
				if (fds[j] == fds[i])
					fds[j] = -1;
			close(fds[i]);
			fds[i] = -1;
		}
}

static void closepair(struct pair *pp) {
	int fds[] = {pp->in, pp->out, pp->trig, pp->peer, pp->other};
	closefds(fds, 5);
	flush();
}

static const char *kindname[] = {"pipe", "unix", "tcp", "pty"};

/* server names the process that serves descriptor fd. */
static const char *server(int fd) {
	char *s = buf();
	struct _server_info si;
	if (ConnectServerInfo(0, fd, &si) != fd) {
		snprintf(s, BUFSZ, "ConnectServerInfo failed, %s", errname(errno));
		return s;
	}
	char path[64], exe[128] = "?";
	snprintf(path, sizeof path, "/proc/%d/exefile", si.pid);
	FILE *f = fopen(path, "r");
	if (f != NULL) {
		if (fgets(exe, sizeof exe, f) == NULL)
			strcpy(exe, "?");
		fclose(f);
	}
	snprintf(s, BUFSZ, "pid %d (%s)", si.pid, exe);
	return s;
}

/* ---- 1. Descriptor kinds ------------------------------------------------ */

enum { K_PIPE, K_FIFO, K_UNIX, K_TCP, K_LISTEN, K_UDP, K_PTY, K_TTY, K_NULL, K_FILE, K_DIR, NKINDS };

static const char *kname[NKINDS] = {
	"pipe (pipe2)", "FIFO (mkfifo)", "Unix stream socket (socketpair)", "TCP connection (127.0.0.1)",
	"TCP listener (127.0.0.1)", "UDP socket (127.0.0.1)", "pty master (posix_openpt)", "pty slave",
	"/dev/null", "regular file", "directory",
};

static void kinds(void) {
	for (int k = 0; k < NKINDS; k++) {
		int in = -1, out = -1, trig = -1, peer = -1, ext[3] = {-1, -1, -1};
		int f[2];
		struct sockaddr_in sa, sb;
		socklen_t sl = sizeof sb;
		const char *setup = NULL;
		switch (k) {
		case K_PIPE:
			if (pipe2(f, O_NONBLOCK) != 0)
				setup = "pipe2";
			in = peer = f[0];
			out = trig = f[1];
			break;
		case K_FIFO:
			unlink("ionotify.fifo");
			if (mkfifo("ionotify.fifo", 0600) != 0)
				setup = "mkfifo";
			in = peer = open("ionotify.fifo", O_RDONLY | O_NONBLOCK);
			out = trig = open("ionotify.fifo", O_WRONLY | O_NONBLOCK);
			if (in < 0 || out < 0)
				setup = "open FIFO";
			break;
		case K_UNIX:
			if (socketpair(AF_UNIX, SOCK_STREAM, 0, f) != 0)
				setup = "socketpair";
			nb(f[0]);
			nb(f[1]);
			in = out = f[0];
			trig = peer = f[1];
			break;
		case K_TCP:
			ext[0] = tcplisten(&sa);
			if (ext[0] < 0 || tcpconn(ext[0], &sa, &f[0], &f[1]) != 0)
				setup = "TCP connection";
			in = out = f[0];
			trig = peer = f[1];
			break;
		case K_LISTEN:
			in = out = tcplisten(&sa);
			if (in < 0)
				setup = "listen";
			nb(in);
			break;
		case K_UDP:
			in = out = socket(AF_INET, SOCK_DGRAM, 0);
			trig = socket(AF_INET, SOCK_DGRAM, 0);
			memset(&sa, 0, sizeof sa);
			sa.sin_family = AF_INET;
			sa.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
			if (in < 0 || trig < 0 || bind(in, (struct sockaddr *)&sa, sizeof sa) != 0 ||
				getsockname(in, (struct sockaddr *)&sb, &sl) != 0 ||
				connect(trig, (struct sockaddr *)&sb, sizeof sb) != 0)
				setup = "UDP sockets";
			nb(in);
			break;
		case K_PTY:
		case K_TTY: {
			int m = posix_openpt(O_RDWR | O_NOCTTY);
			int s = -1;
			if (m >= 0 && grantpt(m) == 0 && unlockpt(m) == 0 && ptsname(m) != NULL)
				s = open(ptsname(m), O_RDWR | O_NOCTTY);
			if (m < 0 || s < 0)
				setup = "pty";
			nb(m);
			nb(s);
			in = out = k == K_PTY ? m : s;
			trig = k == K_PTY ? s : m;
			break;
		}
		case K_NULL:
			in = out = open("/dev/null", O_RDWR);
			if (in < 0)
				setup = "open /dev/null";
			break;
		case K_FILE:
			in = out = open("ionotify.f", O_RDWR | O_CREAT | O_TRUNC, 0600);
			if (in < 0 || write(in, "data", 4) != 4)
				setup = "regular file";
			lseek(in, 0, SEEK_SET);
			break;
		case K_DIR:
			in = out = open(".", O_RDONLY | O_DIRECTORY);
			if (in < 0)
				setup = "open .";
			break;
		}
		if (setup != NULL) {
			printf("1. %s: setup failed (%s: %s)\n", kname[k], setup, errname(errno));
			goto done;
		}
		printf("1. %s: served by %s\n", kname[k], server(in));

		struct sigevent evi, evo;
		int e = event(&evi, 1, 0x100 + k, 0, in);
		printf("1. %s: MsgRegisterEvent(coid = the descriptor): %s\n", kname[k], e ? errname(e) : "ok");
		if (e)
			event(&evi, 1, 0x100 + k, 0, ANY);

		/* Input. */
		const char *r = arm(in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &evi);
		const char *before = collect(QUIET_MS);
		const char *how = "no input made";
		if (k == K_LISTEN) {
			ext[1] = socket(AF_INET, SOCK_STREAM, 0);
			nb(ext[1]);
			int cr = connect(ext[1], (struct sockaddr *)&sa, sizeof sa);
			(void)cr;
			how = "a connect() to it";
		} else if (trig >= 0) {
			put(trig);
			how = "the peer wrote 2 bytes";
		}
		printf("1. %s: POLLARM INPUT: returned %s; pulse before input: %s; after %s: %s\n",
			kname[k], r, before, how, trig >= 0 || k == K_LISTEN ? waitfirst(WAIT_MS) : collect(QUIET_MS));
		if (k == K_LISTEN) {
			int a = accept(in, NULL, NULL);
			if (a >= 0)
				close(a);
		} else
			drain(in);
		flush();

		/* Output. */
		e = event(&evo, 2, 0x200 + k, 0, out);
		if (e)
			event(&evo, 2, 0x200 + k, 0, ANY);
		if (peer >= 0) {
			long n = fill(out);
			r = arm(out, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_OUTPUT, &evo);
			before = collect(QUIET_MS);
			const char *got = "none";
			struct _pulse p;
			for (int i = 0; i < WAIT_MS / 10; i++) {
				drain(peer);
				int w = precv(10 * MS, &p);
				if (w == 1) {
					char *s = buf();
					snprintf(s, BUFSZ, "pulse with code %d, value %#lx", p.code, p.value.sival_long);
					got = s;
					break;
				}
			}
			printf("1. %s: POLLARM OUTPUT after filling it with %ld bytes: returned %s; pulse before draining: %s; after the peer drained it: %s\n",
				kname[k], n, r, before, got);
		} else {
			r = arm(out, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_OUTPUT, &evo);
			printf("1. %s: POLLARM OUTPUT: returned %s; pulse within %d ms: %s\n",
				kname[k], r, QUIET_MS, collect(QUIET_MS));
		}
		r = arm(in, _NOTIFY_ACTION_POLL, _NOTIFY_COND_INPUT | _NOTIFY_COND_OUTPUT, NULL);
		printf("1. %s: POLL INPUT|OUTPUT: returned %s\n", kname[k], r);
		unevent(&evi);
		unevent(&evo);
	done:;
		int fds[] = {in, out, trig, peer, ext[0], ext[1], ext[2]};
		closefds(fds, 7);
		flush();
	}
	unlink("ionotify.fifo");
	unlink("ionotify.f");

	/* A TCP connect() that has not completed, to a listener and to a port
	 * without one. Go waits for output (POLLARM OUTPUT) until it
	 * completes. */
	for (int refused = 0; refused < 2; refused++) {
		struct sockaddr_in sa;
		int l = tcplisten(&sa);
		if (refused) {
			close(l);
			l = -1;
		}
		int c = socket(AF_INET, SOCK_STREAM, 0);
		nb(c);
		struct sigevent e;
		event(&e, 2, 0x1c0 + refused, 0, c);
		int cr = connect(c, (struct sockaddr *)&sa, sizeof sa);
		int ce = cr == 0 ? 0 : errno;
		const char *r = arm(c, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_OUTPUT, &e);
		const char *got = lastres == 0 ? waitfirst(WAIT_MS) : collect(QUIET_MS);
		int soerr = 0;
		socklen_t sl = sizeof soerr;
		getsockopt(c, SOL_SOCKET, SO_ERROR, &soerr, &sl);
		printf("1. TCP connect() %s, non-blocking: connect returned %d (%s); POLLARM OUTPUT: returned %s; pulse: %s; SO_ERROR then: %s\n",
			refused ? "to a port without a listener" : "to a listener", cr, errname(ce), r, got, errname(soerr));
		unevent(&e);
		close(c);
		if (l >= 0)
			close(l);
		flush();
	}
}

/* ---- 2. Actions ---------------------------------------------------------- */

static void actions(int kind) {
	const char *kn = kindname[kind];
	struct pair pp;
	struct sigevent a, b, c, none;
	if (mkpair(kind, &pp) != 0) {
		printf("2. %s: setup failed (%s)\n", kn, errname(errno));
		return;
	}
	event(&a, 1, 0xa, 0, pp.in);
	event(&b, 1, 0xb, 0, pp.in);
	event(&c, 1, 0xc, 0, pp.in);
	const char *r, *r2;

	put(pp.trig);
	sleep_ms(10);
	r = arm(pp.in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &a);
	printf("2.1 %s: POLLARM INPUT (event 0xa) with input already there: returned %s; pulses: %s\n",
		kn, r, collect(QUIET_MS));
	drain(pp.in);

	r = arm(pp.in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &a);
	put(pp.trig);
	const char *p1 = collect(QUIET_MS);
	put(pp.trig);
	const char *p2 = collect(QUIET_MS);
	drain(pp.in);
	put(pp.trig);
	const char *p3 = collect(QUIET_MS);
	drain(pp.in);
	printf("2.2 %s: POLLARM INPUT (0xa) with nothing to read: returned %s; pulses after a write: %s; after a second write: %s; after reading all and a third write: %s\n",
		kn, r, p1, p2, p3);

	r = arm(pp.in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &a);
	r2 = arm(pp.in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &b);
	put(pp.trig);
	printf("2.3 %s: POLLARM INPUT with 0xa, then with 0xb, before any input: returned %s, %s; pulses after a write: %s\n",
		kn, r, r2, collect(QUIET_MS));
	drain(pp.in);
	r = arm(pp.in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &a);
	r2 = arm(pp.in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &a);
	put(pp.trig);
	printf("2.3 %s: POLLARM INPUT with 0xa twice: returned %s, %s; pulses after a write: %s\n",
		kn, r, r2, collect(QUIET_MS));
	drain(pp.in);

	if (kind != PIPE) {
		/* Input and output on the same descriptor. */
		r = arm(pp.in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &a);
		r2 = arm(pp.in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_OUTPUT, &b);
		const char *q = collect(QUIET_MS);
		put(pp.trig);
		printf("2.4 %s: POLLARM INPUT (0xa) with nothing to read, then POLLARM OUTPUT (0xb) while writable: returned %s, %s; pulses: %s; after a write: %s\n",
			kn, r, r2, q, collect(QUIET_MS));
		drain(pp.in);

		r = arm(pp.in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &a);
		r2 = arm(pp.in, _NOTIFY_ACTION_POLL, _NOTIFY_COND_OUTPUT, NULL);
		put(pp.trig);
		printf("2.4 %s: POLLARM INPUT (0xa), then POLL OUTPUT (no event): returned %s, %s; pulses after a write: %s\n",
			kn, r, r2, collect(QUIET_MS));
		drain(pp.in);

		fill(pp.out);
		r = arm(pp.in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &a);
		r2 = arm(pp.out, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_OUTPUT, &b);
		const char *q0 = collect(QUIET_MS);
		const char *q1 = drained(pp.peer);
		put(pp.trig);
		printf("2.4 %s: output full, POLLARM INPUT (0xa), POLLARM OUTPUT (0xb): returned %s, %s; pulses: %s; after the peer drained: %s; after the peer wrote: %s\n",
			kn, r, r2, q0, q1, collect(QUIET_MS));
		drain(pp.in);

		fill(pp.out);
		r = arm(pp.in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT | _NOTIFY_COND_OUTPUT, &c);
		put(pp.trig);
		q0 = collect(QUIET_MS);
		q1 = drained(pp.peer);
		printf("2.4 %s: output full, POLLARM INPUT|OUTPUT (0xc): returned %s; pulses after the peer wrote: %s; after the peer then drained: %s\n",
			kn, r, q0, q1);
		drain(pp.in);
		drain(pp.peer);
	}

	r = arm(pp.in, _NOTIFY_ACTION_TRANARM, _NOTIFY_COND_INPUT, &a);
	put(pp.trig);
	printf("2.5 %s: TRANARM INPUT (0xa) with nothing to read: returned %s; pulses after a write: %s\n",
		kn, r, collect(QUIET_MS));
	drain(pp.in);
	put(pp.trig);
	sleep_ms(10);
	r = arm(pp.in, _NOTIFY_ACTION_TRANARM, _NOTIFY_COND_INPUT, &a);
	p1 = collect(QUIET_MS);
	put(pp.trig);
	p2 = collect(QUIET_MS);
	drain(pp.in);
	put(pp.trig);
	p3 = collect(QUIET_MS);
	drain(pp.in);
	printf("2.5 %s: TRANARM INPUT (0xa) with input already there: returned %s; pulses: %s; after another write: %s; after reading all and a write: %s\n",
		kn, r, p1, p2, p3);

	r = arm(pp.in, _NOTIFY_ACTION_CONDARM, _NOTIFY_COND_INPUT, &a);
	put(pp.trig);
	printf("2.6 %s: CONDARM INPUT (0xa) with nothing to read: returned %s; pulses after a write: %s\n",
		kn, r, collect(QUIET_MS));
	r = arm(pp.in, _NOTIFY_ACTION_CONDARM, _NOTIFY_COND_INPUT, &a);
	printf("2.6 %s: CONDARM INPUT (0xa) with input already there: returned %s; pulses: %s\n",
		kn, r, collect(QUIET_MS));
	drain(pp.in);

	r = arm(pp.in, _NOTIFY_ACTION_POLL, _NOTIFY_COND_INPUT, &a);
	put(pp.trig);
	p1 = collect(QUIET_MS);
	r2 = arm(pp.in, _NOTIFY_ACTION_POLL, _NOTIFY_COND_INPUT, &a);
	printf("2.7 %s: POLL INPUT (0xa) with nothing to read: returned %s; pulses after a write: %s; POLL again: returned %s\n",
		kn, r, p1, r2);
	drain(pp.in);

	put(pp.trig);
	sleep_ms(10);
	r = arm(pp.in, _NOTIFY_ACTION_EDGEARM, _NOTIFY_COND_INPUT, &a);
	r2 = arm(pp.in, _NOTIFY_ACTION_EDGEARM, _NOTIFY_COND_INPUT, &a);
	p1 = collect(QUIET_MS);
	put(pp.trig);
	p2 = collect(QUIET_MS);
	printf("2.8 %s: EDGEARM INPUT (0xa) twice with input already there: returned %s, %s; pulses: %s; after another write: %s\n",
		kn, r, r2, p1, p2);
	drain(pp.in);
	r = arm(pp.in, _NOTIFY_ACTION_EDGEARM, _NOTIFY_COND_INPUT, &a);
	put(pp.trig);
	printf("2.8 %s: EDGEARM INPUT (0xa) after reading all: returned %s; pulses after a write: %s\n",
		kn, r, collect(QUIET_MS));
	drain(pp.in);

	/* Disarming. */
	memset(&none, 0, sizeof none);
	SIGEV_NONE_INIT(&none);
	static const struct { int action, cond, ev; const char *what; } dis[] = {
		{_NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, 0, "POLLARM INPUT with a NULL event"},
		{_NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, 1, "POLLARM INPUT with a SIGEV_NONE event"},
		{_NOTIFY_ACTION_POLL, _NOTIFY_COND_INPUT, 0, "POLL INPUT with a NULL event"},
		{_NOTIFY_ACTION_POLLARM, 0, 2, "POLLARM with no condition and event 0xb"},
		{_NOTIFY_ACTION_TRANARM, 0, 0, "TRANARM with no condition and a NULL event"},
	};
	for (unsigned i = 0; i < sizeof dis / sizeof dis[0]; i++) {
		arm(pp.in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &a);
		r = arm(pp.in, dis[i].action, dis[i].cond, dis[i].ev == 0 ? NULL : dis[i].ev == 1 ? &none : &b);
		put(pp.trig);
		printf("2.9 %s: POLLARM INPUT (0xa), then %s: returned %s; pulses after a write: %s\n",
			kn, dis[i].what, r, collect(QUIET_MS));
		drain(pp.in);
	}

	/* Close and dup. */
	int d = dup(pp.in);
	struct sigevent ed;
	event(&ed, 1, 0xd, 0, d);
	r = arm(pp.in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &a);
	r2 = arm(d, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &ed);
	put(pp.trig);
	printf("2.10 %s: d = dup(fd); POLLARM INPUT on fd (0xa) and on d (0xd): returned %s, %s; pulses after a write: %s\n",
		kn, r, r2, collect(QUIET_MS));
	drain(pp.in);
	r = arm(pp.in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &a);
	close(d);
	put(pp.trig);
	printf("2.10 %s: POLLARM INPUT on fd (0xa), close(d): returned %s; pulses after a write: %s\n",
		kn, r, collect(QUIET_MS));
	drain(pp.in);
	d = dup(pp.in);
	r = arm(pp.in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &a);
	close(pp.in);
	p1 = collect(QUIET_MS);
	put(pp.trig);
	printf("2.10 %s: d = dup(fd); POLLARM INPUT on fd (0xa); close(fd): returned %s; pulses after the close: %s; after a write (d still open): %s\n",
		kn, r, p1, collect(QUIET_MS));
	if (pp.out == pp.in)
		pp.out = d;
	if (pp.peer == pp.in)
		pp.peer = d;
	pp.in = d;
	drain(pp.in);
	unevent(&ed);
	unevent(&a);
	unevent(&b);
	unevent(&c);
	closepair(&pp);

	/* Close without a dup. Does the close deliver the event? */
	mkpair(kind, &pp);
	event(&a, 1, 0xa, 0, pp.in);
	r = arm(pp.in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &a);
	close(pp.in);
	p1 = collect(QUIET_MS);
	put(pp.trig);
	printf("2.10 %s: POLLARM INPUT on fd (0xa); close(fd) (the only descriptor): returned %s; pulses after the close: %s; after the peer wrote: %s\n",
		kn, r, p1, collect(QUIET_MS));
	if (pp.out == pp.in)
		pp.out = -1;
	if (pp.peer == pp.in)
		pp.peer = -1;
	pp.in = -1;
	unevent(&a);
	closepair(&pp);

	/* The peer closes with input armed. */
	mkpair(kind, &pp);
	event(&a, 1, 0xa, 0, pp.in);
	r = arm(pp.in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &a);
	close(pp.trig);
	p1 = collect(QUIET_MS);
	r2 = arm(pp.in, _NOTIFY_ACTION_POLL, _NOTIFY_COND_EXTEN | _NOTIFY_CONDE_RDNORM | _NOTIFY_CONDE_WRNORM |
		_NOTIFY_CONDE_ERR | _NOTIFY_CONDE_HUP | _NOTIFY_CONDE_NVAL, NULL);
	const char *r3 = arm(pp.in, _NOTIFY_ACTION_POLL, _NOTIFY_COND_INPUT | _NOTIFY_COND_OUTPUT, NULL);
	struct pollfd pf = {pp.in, POLLIN | POLLOUT, 0};
	int pr = poll(&pf, 1, 0);
	char rb[4];
	ssize_t rn = read(pp.in, rb, sizeof rb);
	printf("2.11 %s: POLLARM INPUT (0xa), then the peer closed: returned %s; pulses: %s; POLL EXTEN RDNORM|WRNORM|ERR|HUP|NVAL: %s; POLL INPUT|OUTPUT: %s; poll(): %d, revents %#x; read: %zd%s%s\n",
		kn, r, p1, r2, r3, pr, (unsigned)pf.revents, rn, rn < 0 ? " " : "", rn < 0 ? errname(errno) : "");
	if (pp.peer == pp.trig)
		pp.peer = -1;
	pp.trig = -1;
	unevent(&a);
	closepair(&pp);

	/* The peer closes with output armed while full. */
	signal(SIGPIPE, SIG_IGN);
	mkpair(kind, &pp);
	event(&b, 2, 0xb, 0, pp.out);
	fill(pp.out);
	r = arm(pp.out, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_OUTPUT, &b);
	close(pp.peer);
	p1 = collect(QUIET_MS);
	r2 = arm(pp.out, _NOTIFY_ACTION_POLL, _NOTIFY_COND_EXTEN | _NOTIFY_CONDE_RDNORM | _NOTIFY_CONDE_WRNORM |
		_NOTIFY_CONDE_ERR | _NOTIFY_CONDE_HUP | _NOTIFY_CONDE_NVAL, NULL);
	pf.fd = pp.out;
	pf.events = POLLOUT;
	pf.revents = 0;
	pr = poll(&pf, 1, 0);
	rn = write(pp.out, rb, 1);
	printf("2.11 %s: output full, POLLARM OUTPUT (0xb), then the peer closed: returned %s; pulses: %s; POLL EXTEN: %s; poll(POLLOUT): %d, revents %#x; write: %zd%s%s\n",
		kn, r, p1, r2, pr, (unsigned)pf.revents, rn, rn < 0 ? " " : "", rn < 0 ? errname(errno) : "");
	if (pp.trig == pp.peer)
		pp.trig = -1;
	pp.peer = -1;
	unevent(&b);
	closepair(&pp);

	if (kind == TCP) {
		mkpair(kind, &pp);
		event(&a, 1, 0xa, 0, pp.in);
		struct linger lg = {1, 0};
		setsockopt(pp.trig, SOL_SOCKET, SO_LINGER, &lg, sizeof lg);
		r = arm(pp.in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &a);
		close(pp.trig);
		p1 = collect(QUIET_MS);
		r2 = arm(pp.in, _NOTIFY_ACTION_POLL, _NOTIFY_COND_EXTEN | _NOTIFY_CONDE_RDNORM | _NOTIFY_CONDE_WRNORM |
			_NOTIFY_CONDE_ERR | _NOTIFY_CONDE_HUP | _NOTIFY_CONDE_NVAL, NULL);
		pf.fd = pp.in;
		pf.events = POLLIN | POLLOUT;
		pf.revents = 0;
		pr = poll(&pf, 1, 0);
		rn = read(pp.in, rb, sizeof rb);
		printf("2.11 %s: POLLARM INPUT (0xa), then the peer reset the connection (SO_LINGER 0): returned %s; pulses: %s; POLL EXTEN: %s; poll(): %d, revents %#x; read: %zd%s%s\n",
			kn, r, p1, r2, pr, (unsigned)pf.revents, rn, rn < 0 ? " " : "", rn < 0 ? errname(errno) : "");
		pp.trig = pp.peer = -1;
		unevent(&a);
		closepair(&pp);
	}
}

/* The race the poller must close. The reader found nothing to read, and
 * data arrives while it arms. The writer writes after the reader has
 * drained the descriptor, after a varying delay, so that the write lands
 * before, during or after the POLLARM. A round in which POLLARM reported
 * nothing to read and no pulse came within WAIT_MS is a lost wake-up. */
enum { RACE_ROUNDS = 20000 };
static volatile int rphase, wphase;
static int rtrig;

static void *racewriter(void *v) {
	(void)v;
	unsigned x = 12345;
	for (int i = 1; i <= RACE_ROUNDS; i++) {
		while (rphase != i)
			if (rphase < 0)
				return NULL;
		x = x * 1103515245 + 12345;
		for (volatile unsigned d = (x >> 16) % 4000; d > 0; d--)
			;
		put(rtrig);
		wphase = i;
	}
	return NULL;
}

static void race(int kind) {
	struct pair pp;
	struct sigevent e;
	if (mkpair(kind, &pp) != 0)
		return;
	event(&e, 1, 0x212, 0, pp.in);
	rtrig = pp.trig;
	rphase = wphase = 0;
	pthread_t th;
	pthread_create(&th, NULL, racewriter, NULL);
	int met = 0, pulsed = 0, lost = 0, failed = 0;
	struct _pulse p;
	for (int i = 1; i <= RACE_ROUNDS; i++) {
		drain(pp.in);
		rphase = i;
		int r = ionotify(pp.in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &e);
		if (r == -1)
			failed++;
		else if (r & _NOTIFY_COND_INPUT)
			met++;
		else if (precv(WAIT_MS * MS, &p) == 1)
			pulsed++;
		else
			lost++;
		while (wphase != i)
			;
		if (lost == 10) {
			printf("2.12 %s: stopped after round %d: 10 lost wake-ups\n", kindname[kind], i);
			rphase = -1;
			break;
		}
	}
	pthread_join(th, NULL);
	drain(pp.in);
	printf("2.12 %s: %d rounds of read-until-EAGAIN, POLLARM INPUT, with a concurrent 2-byte write: POLLARM reported input %d times, pulse arrived %d times, lost wake-ups %d, ionotify failures %d; pulses left over: %s\n",
		kindname[kind], RACE_ROUNDS, met, pulsed, lost, failed, collect(QUIET_MS));
	unevent(&e);
	closepair(&pp);
}

/* ---- 3. Registration ----------------------------------------------------- */

/* regthread registers a pulse event from another thread and stores the
 * errno (0 on success) in *v. */
static void *regthread(void *v) {
	struct sigevent x;
	memset(&x, 0, sizeof x);
	SIGEV_PULSE_INIT(&x, coid, SIGEV_PULSE_PRIO_INHERIT, 1, 0);
	*(int *)v = MsgRegisterEvent(&x, ANY) == -1 ? errno : 0;
	if (*(int *)v == 0)
		MsgUnregisterEvent(&x);
	return NULL;
}

static void registration(void) {
	struct pair pa, pb, ua, ta, tb;
	struct sigevent e, f;
	const char *r;
	if (mkpair(PIPE, &pa) || mkpair(PIPE, &pb) || mkpair(UNIX, &ua) || mkpair(TCP, &ta) || mkpair(TCP, &tb)) {
		printf("3. setup failed (%s)\n", errname(errno));
		return;
	}

	struct pair *ps[] = {&pa, &ua, &ta};
	for (int i = 0; i < 3; i++) {
		event(&e, 1, 0x31, 0, NOREG);
		r = arm(ps[i]->in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &e);
		put(ps[i]->trig);
		printf("3.1 %s: POLLARM INPUT with an unregistered event: returned %s; pulses after a write: %s\n",
			kindname[i], r, collect(3 * QUIET_MS));
		drain(ps[i]->in);
	}

	event(&e, 1, 0x32, 0, NOREG);
	unsigned n0 = e.sigev_notify;
	int c0 = e.sigev_coid;
	int rr = MsgRegisterEvent(&e, pa.in);
	printf("3.2 MsgRegisterEvent(coid = a pipe): returned %d (%s); sigev_notify %#x -> %#x (SIGEV_FLAG_HANDLE %s), sigev_coid %#x -> sigev_handle %#x, value %#lx, code %d unchanged\n",
		rr, rr == -1 ? errname(errno) : "ok", n0, e.sigev_notify,
		e.sigev_notify & SIGEV_FLAG_HANDLE ? "set" : "clear", c0, e.sigev_handle, e.sigev_value.sival_long, e.sigev_code);

	struct { struct pair *p; const char *what; } uses[] = {
		{&pa, "the same pipe"}, {&pb, "another pipe"}, {&ua, "a Unix socket"}, {&ta, "a TCP connection"},
	};
	for (unsigned i = 0; i < 4; i++) {
		r = arm(uses[i].p->in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &e);
		put(uses[i].p->trig);
		printf("3.3 event registered for a pipe, armed on %s: returned %s; pulses after a write: %s\n",
			uses[i].what, r, collect(QUIET_MS));
		drain(uses[i].p->in);
	}
	unevent(&e);
	event(&e, 1, 0x33, 0, ta.in);
	struct { struct pair *p; const char *what; } uses2[] = {
		{&ta, "the same TCP connection"}, {&tb, "another TCP connection"}, {&ua, "a Unix socket"}, {&pa, "a pipe"},
	};
	for (unsigned i = 0; i < 4; i++) {
		r = arm(uses2[i].p->in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &e);
		put(uses2[i].p->trig);
		printf("3.3 event registered for a TCP connection, armed on %s: returned %s; pulses after a write: %s\n",
			uses2[i].what, r, collect(QUIET_MS));
		drain(uses2[i].p->in);
	}
	unevent(&e);

	rr = event(&e, 1, 0x34, 0, ANY);
	for (int i = 0; i < 3; i++) {
		r = arm(ps[i]->in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &e);
		put(ps[i]->trig);
		printf("3.4 event registered with _NTO_REGEVENT_ALLOW_ANY_SERVER (%s), armed on a %s: returned %s; pulses after a write: %s\n",
			rr ? errname(rr) : "ok", kindname[i], r, collect(QUIET_MS));
		drain(ps[i]->in);
	}
	unevent(&e);
	rr = event(&e, 1, 0x35, 0, _NTO_REGEVENT_ALLOW_SELF);
	r = arm(pa.in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &e);
	put(pa.trig);
	printf("3.4 event registered with _NTO_REGEVENT_ALLOW_SELF (%s), armed on a pipe: returned %s; pulses after a write: %s\n",
		rr ? errname(rr) : "ok", r, collect(QUIET_MS));
	drain(pa.in);
	unevent(&e);

	/* Reuse of one registration. */
	event(&e, 1, 0x36, 0, ta.in);
	int got = 0;
	struct _pulse p;
	for (int i = 0; i < 100; i++) {
		arm(ta.in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &e);
		put(ta.trig);
		if (precv(WAIT_MS * MS, &p) == 1 && p.value.sival_long == 0x36)
			got++;
		drain(ta.in);
	}
	printf("3.5 one registered event, 100 times POLLARM INPUT on a TCP connection, write, receive, read: %d pulses received\n", got);
	unevent(&e);
	enum { NP = 10 };
	struct pair many[NP];
	event(&e, 1, 0x37, 0, ANY);
	int armed = 0;
	for (int i = 0; i < NP; i++) {
		mkpair(PIPE, &many[i]);
		if (ionotify(many[i].in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &e) != -1)
			armed++;
	}
	for (int i = 0; i < NP; i++)
		put(many[i].trig);
	got = 0;
	while (precv(QUIET_MS * MS, &p) == 1)
		got++;
	printf("3.5 one event (ALLOW_ANY_SERVER) armed on %d pipes at once (%d arms succeeded), then all written to: %d pulses received\n",
		NP, armed, got);
	for (int i = 0; i < NP; i++)
		closepair(&many[i]);
	unevent(&e);

	/* Changing value and code of a registered event. */
	static const struct { unsigned flags; const char *what; } upd[] = {
		{0, "no flag"},
		{SIGEV_FLAG_UPDATEABLE, "SIGEV_FLAG_UPDATEABLE"},
		{SIGEV_FLAG_CODE_UPDATEABLE, "SIGEV_FLAG_CODE_UPDATEABLE"},
		{SIGEV_FLAG_UPDATEABLE | SIGEV_FLAG_CODE_UPDATEABLE, "SIGEV_FLAG_UPDATEABLE|SIGEV_FLAG_CODE_UPDATEABLE"},
	};
	for (int k = 0; k < 3; k++)
		for (unsigned i = 0; i < sizeof upd / sizeof upd[0]; i++) {
			event(&e, 1, 0x1111, upd[i].flags, ANY);
			e.sigev_value.sival_long = 0x2222;
			e.sigev_code = 2;
			r = arm(ps[k]->in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &e);
			put(ps[k]->trig);
			printf("3.6 %s: registered with value 0x1111 code 1 and %s, then value 0x2222 code 2 written into the event before POLLARM: returned %s; pulses: %s\n",
				kindname[k], upd[i].what, r, collect(QUIET_MS));
			drain(ps[k]->in);
			unevent(&e);
		}

	/* Limits. */
	static struct sigevent evs[NREGMAX];
	int nok = 0, ferr = 0;
	for (int i = 0; i < NREGMAX; i++) {
		SIGEV_PULSE_INIT(&evs[i], coid, SIGEV_PULSE_PRIO_INHERIT, 1, i);
		if (MsgRegisterEvent(&evs[i], ANY) == -1) {
			ferr = errno;
			break;
		}
		nok++;
		if (i + 1 == NREG)
			printf("3.7 MsgRegisterEvent(ALLOW_ANY_SERVER) %d times: all succeeded, handles %#x to %#x\n",
				NREG, evs[0].sigev_handle, evs[NREG - 1].sigev_handle);
	}
	if (nok < NREG)
		printf("3.7 MsgRegisterEvent(ALLOW_ANY_SERVER): %d succeeded, then failed with %s\n", nok, errname(ferr));
	else if (nok < NREGMAX)
		printf("3.7 MsgRegisterEvent continued: %d registrations succeeded, the next failed with %s\n", nok, errname(ferr));
	else
		printf("3.7 MsgRegisterEvent continued: all %d registrations succeeded (last handle %#x)\n", nok, evs[nok - 1].sigev_handle);
	/* The event registered last is still usable. */
	r = arm(pa.in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &evs[nok - 1]);
	put(pa.trig);
	printf("3.7 the event registered last, armed on a pipe: returned %s; pulses: %s\n", r, collect(QUIET_MS));
	drain(pa.in);
	/* The scope of the limit, tried with another channel and connection,
	 * another registration scope and another thread. */
	{
		int ch2 = ChannelCreate(_NTO_CHF_PRIVATE);
		int co2 = ConnectAttach(0, 0, ch2, _NTO_SIDE_CHANNEL, _NTO_COF_CLOEXEC);
		struct sigevent x;
		memset(&x, 0, sizeof x);
		SIGEV_PULSE_INIT(&x, co2, SIGEV_PULSE_PRIO_INHERIT, 1, 0);
		int a1 = MsgRegisterEvent(&x, ANY) == -1 ? errno : 0;
		if (a1 == 0)
			MsgUnregisterEvent(&x);
		SIGEV_PULSE_INIT(&x, co2, SIGEV_PULSE_PRIO_INHERIT, 1, 0);
		int a2 = MsgRegisterEvent(&x, ta.in) == -1 ? errno : 0;
		if (a2 == 0)
			MsgUnregisterEvent(&x);
		struct sigevent sx;
		memset(&sx, 0, sizeof sx);
		SIGEV_SIGNAL_INIT(&sx, SIGUSR1);
		int a3 = MsgRegisterEvent(&sx, ANY) == -1 ? errno : 0;
		if (a3 == 0)
			MsgUnregisterEvent(&sx);
		pthread_t th;
		int a4 = 0;
		pthread_create(&th, NULL, regthread, &a4);
		pthread_join(th, NULL);
		printf("3.7 with %d registered: a pulse to another channel, coid ALLOW_ANY_SERVER: %s; the same with coid = a TCP connection: %s; a SIGEV_SIGNAL event: %s; a pulse registered by another thread: %s\n",
			nok, a1 ? errname(a1) : "ok", a2 ? errname(a2) : "ok", a3 ? errname(a3) : "ok", a4 ? errname(a4) : "ok");
		ConnectDetach(co2);
		ChannelDestroy(ch2);
	}
	int nun = 0;
	for (int i = 0; i < nok; i++)
		if (MsgUnregisterEvent(&evs[i]) != -1)
			nun++;
	printf("3.7 MsgUnregisterEvent: %d of %d succeeded\n", nun, nok);
	int nok2 = 0;
	ferr = 0;
	for (int i = 0; i < NREG; i++) {
		SIGEV_PULSE_INIT(&evs[i], coid, SIGEV_PULSE_PRIO_INHERIT, 1, i);
		if (MsgRegisterEvent(&evs[i], ta.in) == -1) {
			ferr = errno;
			break;
		}
		nok2++;
	}
	for (int i = 0; i < nok2; i++)
		MsgUnregisterEvent(&evs[i]);
	printf("3.7 with coid = a TCP connection: %d registrations succeeded%s%s\n",
		nok2, ferr ? ", the next failed with " : "", ferr ? errname(ferr) : "");
	/* After unregistering, the full number can be registered again. */
	int nok3 = 0;
	for (int i = 0; i < NREG; i++) {
		SIGEV_PULSE_INIT(&evs[i], coid, SIGEV_PULSE_PRIO_INHERIT, 1, i);
		if (MsgRegisterEvent(&evs[i], ANY) == -1)
			break;
		nok3++;
	}
	for (int i = 0; i < nok3; i++)
		MsgUnregisterEvent(&evs[i]);
	printf("3.7 after unregistering all: %d registrations succeeded again\n", nok3);

	/* Stale and re-registered events. */
	event(&e, 1, 0x38, 0, pa.in);
	unsigned h = e.sigev_handle;
	r = arm(pa.in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &e);
	MsgUnregisterEvent(&e);
	put(pa.trig);
	printf("3.8 pipe: POLLARM INPUT (0x38, handle %#x), MsgUnregisterEvent, write: returned %s; pulses: %s\n",
		h, r, collect(QUIET_MS));
	drain(pa.in);
	r = arm(pa.in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &e);
	put(pa.trig);
	printf("3.8 pipe: POLLARM INPUT with the unregistered handle: returned %s; pulses after a write: %s\n",
		r, collect(QUIET_MS));
	drain(pa.in);
	for (int k = 0; k < 3; k++) {
		event(&e, 1, 0x39, 0, ANY);
		h = e.sigev_handle;
		r = arm(ps[k]->in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &e);
		MsgUnregisterEvent(&e);
		event(&f, 1, 0x3a, 0, ANY);
		put(ps[k]->trig);
		printf("3.8 %s: POLLARM INPUT (0x39, handle %#x), MsgUnregisterEvent, MsgRegisterEvent of 0x3a (handle %#x), write: returned %s; pulses: %s\n",
			kindname[k], h, f.sigev_handle, r, collect(QUIET_MS));
		drain(ps[k]->in);
		unevent(&f);
	}
	closepair(&pa);
	closepair(&pb);
	closepair(&ta);
	closepair(&tb);
	closepair(&ua);
}

/* ---- 4. Payload ---------------------------------------------------------- */

static void payload(void) {
	static const int codes[] = {-128, -1, 0, 1, 127, 128, 255, 256};
	for (unsigned i = 0; i < sizeof codes / sizeof codes[0]; i++) {
		int r = MsgSendPulse(coid, -1, codes[i], 7);
		int e = errno;
		struct _pulse p;
		int w = precv(0, &p);
		if (r == -1)
			printf("4.1 MsgSendPulse code %d: failed, %s\n", codes[i], errname(e));
		else
			printf("4.1 MsgSendPulse code %d: ok, received %s code %d\n", codes[i], w == 1 ? "with" : "nothing,", p.code);
		flush();
	}
	static const unsigned long vals[] = {
		0, 1, 0x7fffffffUL, 0x80000000UL, 0xffffffffUL, 0x100000000UL, 0x0123456789abcdefUL,
		0xfedcba9876543210UL, 0x8000000000000000UL, 0xffffffffffffffffUL,
	};
	int same = 0;
	for (unsigned i = 0; i < sizeof vals / sizeof vals[0]; i++) {
		MsgSendPulse(coid, -1, 1, (long)vals[i]);
		struct _pulse p;
		if (precv(0, &p) == 1 && p.value.sival_ulong == vals[i])
			same++;
		else
			printf("4.2 MsgSendPulse value %#lx: received %#lx\n", vals[i], p.value.sival_ulong);
	}
	printf("4.2 MsgSendPulse: %d of %d 64-bit values (0, 1, 0x7fffffff, 0x80000000, 0xffffffff, 0x100000000, 0x0123456789abcdef, 0xfedcba9876543210, 0x8000000000000000, 0xffffffffffffffff) received unchanged (sizeof value %zu)\n",
		same, (int)(sizeof vals / sizeof vals[0]), sizeof(union sigval));

	/* Pulses delivered by servers. */
	static const struct { unsigned flags; int cond; const char *what; } var[] = {
		{0, _NOTIFY_COND_INPUT, "plain event, INPUT"},
		{SIGEV_FLAG_UPDATEABLE | SIGEV_FLAG_CODE_UPDATEABLE, _NOTIFY_COND_INPUT, "UPDATEABLE|CODE_UPDATEABLE, INPUT"},
		{0, _NOTIFY_COND_EXTEN | _NOTIFY_CONDE_RDNORM, "plain event, EXTEN|RDNORM"},
		{SIGEV_FLAG_UPDATEABLE | SIGEV_FLAG_CODE_UPDATEABLE, _NOTIFY_COND_EXTEN | _NOTIFY_CONDE_RDNORM | _NOTIFY_CONDE_HUP,
			"UPDATEABLE|CODE_UPDATEABLE, EXTEN|RDNORM|HUP"},
	};
	static const long pv[] = {0, -1, 0x0123456789abcdefL};
	static const int pc[] = {0, 127, 5};
	for (int k = 0; k <= PTY; k++) {
		struct pair pp;
		if (mkpair(k, &pp) != 0) {
			printf("4.3 %s: setup failed (%s)\n", kindname[k], errname(errno));
			continue;
		}
		for (unsigned v = 0; v < sizeof var / sizeof var[0]; v++)
			for (unsigned j = 0; j < 3; j++) {
				struct sigevent e;
				event(&e, pc[j], pv[j], var[v].flags, pp.in);
				const char *r = arm(pp.in, _NOTIFY_ACTION_POLLARM, var[v].cond, &e);
				put(pp.trig);
				struct _pulse p;
				int w = precv(QUIET_MS * MS, &p);
				char *s = buf();
				if (w == 1)
					snprintf(s, BUFSZ, "code %d, value %#lx", p.code, p.value.sival_long);
				else
					snprintf(s, BUFSZ, "none");
				printf("4.3 %s, %s: event code %d value %#lx: POLLARM returned %s; received %s\n",
					kindname[k], var[v].what, pc[j], pv[j], r, s);
				drain(pp.in);
				unevent(&e);
				flush();
			}
		closepair(&pp);
	}
}

/* ---- 5. Receiving -------------------------------------------------------- */

static volatile int hret, herr;
static int sigcoid;

static volatile int usr1seen;

static void onusr1(int s) {
	(void)s;
	usr1seen = 1;
}

static void onusr2(int s) {
	(void)s;
	int e = errno;
	hret = MsgSendPulse(sigcoid, -1, 9, 0x5157);
	herr = errno;
	errno = e;
}

struct rcvarg {
	int mode;
	int ret1, err1, ret2, err2;
};

/* receiver receives in one of these modes:
 *   0  waits forever
 *   1  waits with a 300 ms timeout
 *   2  waits with a 100 ms timeout
 *   3  arms a 200 ms timeout, then waits until a SIGUSR1 handler has run
 *      before it receives
 * All of them then wait again without arming a new timeout. */
static void *receiver(void *v) {
	struct rcvarg *a = v;
	struct _pulse p;
	if (a->mode != 0) {
		uint64_t t = (a->mode == 1 ? 300 : a->mode == 2 ? 100 : 200) * MS;
		TimerTimeout(CLOCK_MONOTONIC, _NTO_TIMEOUT_RECEIVE, NULL, &t, NULL);
	}
	if (a->mode == 3)
		while (!usr1seen)
			;
	a->ret1 = MsgReceivePulse(chid, &p, sizeof p, NULL);
	a->err1 = a->ret1 == -1 ? errno : 0;
	a->ret2 = MsgReceivePulse(chid, &p, sizeof p, NULL);
	a->err2 = a->ret2 == -1 ? errno : 0;
	return NULL;
}

static void *sleeper(void *v) {
	(void)v;
	sigset_t s;
	sigemptyset(&s);
	sigaddset(&s, SIGUSR2);
	pthread_sigmask(SIG_UNBLOCK, &s, NULL);
	struct timespec t = {2, 0};
	nanosleep(&t, NULL);
	return NULL;
}

static int prio(void) {
	struct sched_param sp;
	int pol;
	pthread_getschedparam(pthread_self(), &pol, &sp);
	return sp.sched_priority;
}

static void setprio(int pr) {
	struct sched_param sp;
	int pol;
	pthread_getschedparam(pthread_self(), &pol, &sp);
	sp.sched_priority = pr;
	pthread_setschedparam(pthread_self(), pol, &sp);
}

static void receiving(void) {
	struct _pulse p;
	int w = precv(0, &p);
	printf("5.1 TimerTimeout 0 ns, nothing queued: MsgReceivePulse %s\n",
		w == 0 ? "failed with ETIMEDOUT" : w == 1 ? "returned a pulse" : errname(-w));
	MsgSendPulse(coid, -1, 1, 0x51);
	w = precv(0, &p);
	printf("5.1 TimerTimeout 0 ns, one pulse queued: %s\n", w == 1 ? "returned it" : w == 0 ? "ETIMEDOUT" : errname(-w));

	/* A wait that ends before its timeout is counted. No duration is
	 * printed. */
	static const int64_t tmo[] = {100000, MS, 10 * MS};
	enum { NT = 200 };
	for (unsigned i = 0; i < sizeof tmo / sizeof tmo[0]; i++) {
		int nto = 0, early = 0;
		for (int j = 0; j < NT; j++) {
			int64_t s = now_ns();
			if (precv(tmo[i], &p) == 0)
				nto++;
			if (now_ns() - s < tmo[i])
				early++;
		}
		printf("5.2 TimerTimeout %lld us, nothing queued, %d waits: %d ETIMEDOUT, %d ended before the timeout\n",
			(long long)tmo[i] / 1000, NT, nto, early);
	}

	struct sigaction sa;
	memset(&sa, 0, sizeof sa);
	sa.sa_handler = onusr1;
	sigaction(SIGUSR1, &sa, NULL);
	for (int mode = 0; mode < 2; mode++) {
		struct rcvarg a = {.mode = mode};
		pthread_t th;
		pthread_create(&th, NULL, receiver, &a);
		sleep_ms(50);
		pthread_kill(th, SIGUSR1);
		sleep_ms(mode == 0 ? 50 : 1000);
		MsgSendPulse(coid, -1, 1, 0x54);
		pthread_join(th, NULL);
		flush();
		if (mode == 0)
			printf("5.3 wait without timeout, SIGUSR1 to the thread after 50 ms: MsgReceivePulse returned %d (%s); next wait: returned %d (%s) (woken by a pulse sent 50 ms after the signal)\n",
				a.ret1, errname(a.err1), a.ret2, errname(a.err2));
		else
			printf("5.3 wait with a 300 ms timeout, SIGUSR1 after 50 ms: returned %d (%s); next MsgReceivePulse without a new TimerTimeout: returned %d (%s) (a pulse was sent 1000 ms after the signal)\n",
				a.ret1, errname(a.err1), a.ret2, errname(a.err2));
	}
	{
		/* A timeout armed for a receive that does not block. */
		struct rcvarg a = {.mode = 2};
		pthread_t th;
		MsgSendPulse(coid, -1, 1, 0x53);
		pthread_create(&th, NULL, receiver, &a);
		sleep_ms(500);
		MsgSendPulse(coid, -1, 1, 0x54);
		pthread_join(th, NULL);
		flush();
		printf("5.3 a pulse queued, TimerTimeout 100 ms, MsgReceivePulse: returned %d (%s); next MsgReceivePulse without a new TimerTimeout: returned %d (%s) (a pulse was sent after 500 ms)\n",
			a.ret1, errname(a.err1), a.ret2, errname(a.err2));
	}
	{
		/* A signal handled between TimerTimeout and the receive. */
		struct rcvarg a = {.mode = 3};
		pthread_t th;
		usr1seen = 0;
		pthread_create(&th, NULL, receiver, &a);
		sleep_ms(20);
		pthread_kill(th, SIGUSR1);
		sleep_ms(1000);
		MsgSendPulse(coid, -1, 1, 0x55);
		sleep_ms(500);
		MsgSendPulse(coid, -1, 1, 0x56);
		pthread_join(th, NULL);
		flush();
		printf("5.3 TimerTimeout 200 ms, a SIGUSR1 handler runs (after 20 ms), then MsgReceivePulse: returned %d (%s) (pulses were sent after 1020 and 1520 ms)\n",
			a.ret1, errname(a.err1));
	}

	/* Many queued pulses. */
	int nsent = 0, serr = 0;
	for (int i = 0; i < NQUEUEMAX; i++) {
		if (MsgSendPulse(coid, -1, 1, i) == -1) {
			serr = errno;
			break;
		}
		nsent++;
		if (nsent == NQUEUE)
			printf("5.4 %d pulses sent to the channel with nobody receiving: all accepted\n", NQUEUE);
	}
	int nrecv = 0, inorder = 1;
	while (precv(0, &p) == 1) {
		if (p.value.sival_long != nrecv)
			inorder = 0;
		nrecv++;
	}
	if (nsent < NQUEUEMAX)
		printf("5.4 sending continued: %d accepted, the next failed with %s; %d received, %s\n",
			nsent, errname(serr), nrecv, inorder ? "in the order sent" : "not in the order sent");
	else
		printf("5.4 sending continued: all %d accepted; %d received, %s\n",
			nsent, nrecv, inorder ? "in the order sent" : "not in the order sent");

	/* Priorities. */
	int base = prio();
	const int sp[] = {base, base + 20, base + 10, base, base + 5};
	for (int fixed = 0; fixed < 2; fixed++) {
		int ch2 = ChannelCreate(_NTO_CHF_PRIVATE | (fixed ? _NTO_CHF_FIXED_PRIORITY : 0));
		int co2 = ConnectAttach(0, 0, ch2, _NTO_SIDE_CHANNEL, _NTO_COF_CLOEXEC);
		for (int i = 0; i < 5; i++)
			MsgSendPulse(co2, sp[i], 1, i);
		char *s = buf();
		s[0] = 0;
		for (int i = 0; i < 5; i++) {
			uint64_t t = 0;
			TimerTimeout(CLOCK_MONOTONIC, _NTO_TIMEOUT_RECEIVE, NULL, &t, NULL);
			if (MsgReceivePulse(ch2, &p, sizeof p, NULL) == -1)
				break;
			size_t l = strlen(s);
			snprintf(s + l, BUFSZ - l, "%s%ld (priority now %d)", i ? ", " : "", p.value.sival_long, prio());
		}
		setprio(base);
		printf("5.5 channel %s _NTO_CHF_FIXED_PRIORITY, thread priority %d: pulses 0-4 sent with priorities %d, %d, %d, %d, %d; received in the order %s\n",
			fixed ? "with" : "without", base, sp[0], sp[1], sp[2], sp[3], sp[4], s);
		/* Priority -1. */
		setprio(base + 3);
		int x = MsgSendPulse(co2, -1, 1, 5);
		setprio(base);
		uint64_t t = 0;
		TimerTimeout(CLOCK_MONOTONIC, _NTO_TIMEOUT_RECEIVE, NULL, &t, NULL);
		int y = MsgReceivePulse(ch2, &p, sizeof p, NULL);
		int after = prio();
		setprio(base);
		printf("5.5 channel %s _NTO_CHF_FIXED_PRIORITY: MsgSendPulse with priority -1 from priority %d: %s; received at priority %d: %s, priority afterwards %d\n",
			fixed ? "with" : "without", base + 3, x == -1 ? errname(errno) : "ok", base, y == -1 ? errname(errno) : "ok", after);
		ConnectDetach(co2);
		ChannelDestroy(ch2);
	}
	/* Priority after a pulse delivered by a server for a
	 * SIGEV_PULSE_PRIO_INHERIT event. */
	for (int fixed = 0; fixed < 2; fixed++) {
		int ch2 = ChannelCreate(_NTO_CHF_PRIVATE | (fixed ? _NTO_CHF_FIXED_PRIORITY : 0));
		int co2 = ConnectAttach(0, 0, ch2, _NTO_SIDE_CHANNEL, _NTO_COF_CLOEXEC);
		struct pair pp;
		mkpair(TCP, &pp);
		struct sigevent e;
		memset(&e, 0, sizeof e);
		SIGEV_PULSE_INIT(&e, co2, SIGEV_PULSE_PRIO_INHERIT, 1, 0x55);
		MsgRegisterEvent(&e, pp.in);
		setprio(base + 7);
		ionotify(pp.in, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &e);
		setprio(base);
		put(pp.trig);
		uint64_t t = WAIT_MS * MS;
		TimerTimeout(CLOCK_MONOTONIC, _NTO_TIMEOUT_RECEIVE, NULL, &t, NULL);
		int x = MsgReceivePulse(ch2, &p, sizeof p, NULL);
		int after = prio();
		setprio(base);
		printf("5.5 channel %s _NTO_CHF_FIXED_PRIORITY: TCP pulse (SIGEV_PULSE_PRIO_INHERIT, armed at priority %d) received at priority %d: %s, priority afterwards %d\n",
			fixed ? "with" : "without", base + 7, base, x == -1 ? errname(errno) : "ok", after);
		MsgUnregisterEvent(&e);
		closepair(&pp);
		ConnectDetach(co2);
		ChannelDestroy(ch2);
	}

	/* Connections to the own channel. */
	int c1 = ConnectAttach(0, 0, chid, _NTO_SIDE_CHANNEL, _NTO_COF_CLOEXEC);
	int f1 = fcntl(c1, F_GETFD);
	int e1 = errno;
	int c2 = ConnectAttach(0, 0, chid, 0, _NTO_COF_CLOEXEC);
	int f2 = fcntl(c2, F_GETFD);
	int e2 = errno;
	printf("5.6 ConnectAttach(0, 0, chid, _NTO_SIDE_CHANNEL, _NTO_COF_CLOEXEC): coid %#x, fcntl(F_GETFD) %d%s%s; with index 0 instead: coid %d, fcntl(F_GETFD) %d%s%s\n",
		c1, f1, f1 == -1 ? " " : "", f1 == -1 ? errname(e1) : "", c2, f2, f2 == -1 ? " " : "", f2 == -1 ? errname(e2) : "");
	ConnectDetach(c2);

	/* Wake-up from another thread and from a signal handler. */
	struct rcvarg a = {.mode = 0};
	pthread_t th;
	pthread_create(&th, NULL, receiver, &a);
	sleep_ms(50);
	int sr = MsgSendPulse(c1, -1, 1, 0x56);
	sleep_ms(50);
	MsgSendPulse(c1, -1, 1, 0x57);
	pthread_join(th, NULL);
	printf("5.6 thread blocked in MsgReceivePulse without timeout, MsgSendPulse on that connection from another thread: returned %d; receiver returned %d (%s)\n",
		sr, a.ret1, errname(a.err1));

	sigcoid = c1;
	memset(&sa, 0, sizeof sa);
	sa.sa_handler = onusr2;
	sigaction(SIGUSR2, &sa, NULL);
	sigset_t s2;
	sigemptyset(&s2);
	sigaddset(&s2, SIGUSR2);
	pthread_sigmask(SIG_BLOCK, &s2, NULL);
	hret = -2;
	pthread_create(&th, NULL, sleeper, NULL);
	sleep_ms(20);
	pthread_kill(th, SIGUSR2);
	w = precv(WAIT_MS * MS, &p);
	printf("5.7 MsgSendPulse called from a SIGUSR2 handler on another thread: returned %d (%s); pulse %s (value %#lx)\n",
		hret, hret == -1 ? errname(herr) : "ok", w == 1 ? "received" : "not received", w == 1 ? p.value.sival_long : 0);
	pthread_join(th, NULL);
	pthread_sigmask(SIG_UNBLOCK, &s2, NULL);
	ConnectDetach(c1);
	flush();
}

/* ---- 6. Many armed descriptors ----------------------------------------- */

/* manyarmed arms NIDLEMAX idle TCP connections with one event, arms one
 * more, and writes to one of the armed. */
static void manyarmed(void) {
	static int fa[NIDLEMAX + 1], fb[NIDLEMAX + 1];
	struct sockaddr_in sa;
	struct sigevent e;
	int l = tcplisten(&sa), n = NIDLEMAX + 1, armed = 0;
	event(&e, 1, 0x65, 0, ANY);
	for (int i = 0; i < n; i++) {
		if (tcpconn(l, &sa, &fa[i], &fb[i]) != 0) {
			n = i;
			break;
		}
		if (i < n - 1 && ionotify(fa[i], _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &e) != -1)
			armed++;
	}
	const char *r = arm(fa[n - 1], _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &e);
	put(fb[n / 2]);
	const char *got = waitfirst(WAIT_MS);
	printf("6. tcp: %d idle connections armed with POLLARM INPUT (%d arms succeeded); POLLARM on one more: returned %s; write to one of the armed: %s\n",
		n - 1, armed, r, got);
	unevent(&e);
	closefds(fa, n);
	closefds(fb, n);
	close(l);
	flush();
}

int main(void) {
	setvbuf(stdout, NULL, _IOLBF, 0);
	signal(SIGPIPE, SIG_IGN);
	struct rlimit rl = {4 * NIDLEMAX + 64, 4 * NIDLEMAX + 64};
	int rlr = setrlimit(RLIMIT_NOFILE, &rl);
	chid = ChannelCreate(_NTO_CHF_PRIVATE);
	coid = ConnectAttach(0, 0, chid, _NTO_SIDE_CHANNEL, _NTO_COF_CLOEXEC);
	if (chid == -1 || coid == -1) {
		perror("channel");
		return 1;
	}
	printf("0. channel %d (_NTO_CHF_PRIVATE), side-channel connection %#x; setrlimit(RLIMIT_NOFILE, %d): %s\n",
		chid, coid, 4 * NIDLEMAX + 64, rlr == 0 ? "ok" : errname(errno));
	kinds();
	actions(PIPE);
	actions(UNIX);
	actions(TCP);
	actions(PTY);
	race(PIPE);
	race(UNIX);
	race(TCP);
	race(PTY);
	registration();
	payload();
	receiving();
	manyarmed();
	ConnectDetach(coid);
	ChannelDestroy(chid);
	return 0;
}
