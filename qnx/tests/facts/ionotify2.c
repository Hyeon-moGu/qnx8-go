/* Facts that continue ionotify.c, cited by its step numbers as in
 * "ionotify.c 2.9". They answer three questions about the network poller
 * of the Go runtime. The poller arms each descriptor with
 * ionotify(_NOTIFY_ACTION_POLLARM) and one event registered for any
 * server. It waits with TimerTimeout and MsgReceivePulse. Steps:
 *  1. user code that calls poll() or select() of the C library on a
 *     descriptor that the process has armed itself. This runs for a pipe,
 *     a TCP connection and a pty master. ionotify.c 2.3 and 2.9 show that
 *     a second arm on the same descriptor replaces the first, and that a
 *     POLL with a NULL event clears it. This step shows what poll() and
 *     select() do.
 *     1.1 POLLARM INPUT (value 0xa), then poll() with a 10 ms timeout
 *         returns 0, then input arrives. The step shows which pulses come.
 *     1.2 the same with select()
 *     1.3 the same with poll() on a dup() of the descriptor
 *     1.4 a thread blocks in poll() with a 1 s timeout, then the arm is
 *         made, then input arrives. The step shows the result of poll()
 *         and the pulses.
 *     1.5 the arm first, then a thread blocks in poll() with a 1 s
 *         timeout, then input arrives. The step shows the result of
 *         poll() and the pulses.
 *     1.6 like 1.1, with poll() made by another thread than the arm
 *  2. a signal handled between TimerTimeout and MsgReceivePulse, by a
 *     handler that makes a kernel call. ionotify.c 5.3 shows that a
 *     handler that makes none leaves the timeout armed. Here the handler
 *     does one of these:
 *       - no call, as the control
 *       - sem_post on a semaphore
 *       - write on a pipe
 *       - MsgSendPulse to another channel
 *       - clock_gettime
 *     The receiving thread arms TimerTimeout with 200 ms, and then with 0.
 *     It spins without a kernel call until the handler has run. The
 *     signal comes from another thread 20 ms later. Then the receiving
 *     thread calls MsgReceivePulse on an empty channel. The step shows
 *     whether that call fails with ETIMEDOUT on time, or waits for the
 *     pulse that is sent 1000 ms after the signal.
 *  3. arms of one descriptor made by different threads, for a pipe and a
 *     TCP connection that are empty when armed. ionotify.c 2.3 shows that
 *     a second arm replaces the first when one thread makes both. Facts:
 *     3.1 Thread A arms with 0xa, then thread B arms with 0xb. One write
 *         delivers two pulses, 0xb and 0xa. Each thread holds a separate
 *         arm.
 *     3.2 An arm outlives the thread that made it. A arms and exits, and
 *         a write still delivers 0xa.
 *     3.3 Arms are told apart by thread ID. A arms and exits, and B gets
 *         the same thread ID. B's arm replaces A's, so a write delivers
 *         0xb only. 3.6 is the same with B exiting too.
 *     3.4 A arms and exits, then thread S takes A's thread ID and does not
 *         arm, then B arms with a new ID. A write delivers 0xb and 0xa.
 *     3.5 A arms and keeps running, then B arms and exits. A write
 *         delivers 0xb and 0xa.
 *     The program exits 1 when the pulses of a step differ from these.
 * Pulses go to a private channel through a side-channel connection. The
 * event is registered once for any server and is updateable, like the
 * event of the runtime. Output lines start with the number of the step. */
#include <arpa/inet.h>
#include <errno.h>
#include <fcntl.h>
#include <netinet/in.h>
#include <netinet/tcp.h>
#include <poll.h>
#include <pthread.h>
#include <semaphore.h>
#include <signal.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/iomgr.h>
#include <sys/neutrino.h>
#include <sys/select.h>
#include <sys/socket.h>
#include <time.h>
#include <unistd.h>

#define MS		1000000LL
#define QUIET_MS	100	/* wait that shows that no pulse comes */
#define NBUF		16
#define BUFSZ		256

static int chid, coid;		/* the channel and the connection to it */
static struct sigevent ev;	/* registered for any server, updateable */

static int64_t now_ns(void) {
	struct timespec t;
	clock_gettime(CLOCK_MONOTONIC, &t);
	return t.tv_sec * 1000000000LL + t.tv_nsec;
}

static char *buf(void) {
	static char b[NBUF][BUFSZ];
	static int i;
	return b[i++ % NBUF];
}

static const char *errname(int e) {
	switch (e) {
	case 0: return "no error";
	case EINTR: return "EINTR";
	case EBADF: return "EBADF";
	case EAGAIN: return "EAGAIN";
	case EINVAL: return "EINVAL";
	case ENOSYS: return "ENOSYS";
	case ETIMEDOUT: return "ETIMEDOUT";
	default: {
		char *s = buf();
		snprintf(s, BUFSZ, "errno %d", e);
		return s;
	}
	}
}

static void sleep_ms(int ms) {
	struct timespec t = {ms / 1000, (ms % 1000) * MS};
	while (nanosleep(&t, &t) != 0 && errno == EINTR)
		;
}

/* precv waits up to ns nanoseconds for a pulse. It returns 1 with the
 * pulse in *p, 0 on timeout, or -errno. */
static int precv(int64_t ns, struct _pulse *p) {
	uint64_t t = ns;
	TimerTimeout(CLOCK_MONOTONIC, _NTO_TIMEOUT_RECEIVE, NULL, &t, NULL);
	if (MsgReceivePulse(chid, p, sizeof *p, NULL) != -1)
		return 1;
	return errno == ETIMEDOUT ? 0 : -errno;
}

/* collect receives pulses until none comes for ms milliseconds and lists
 * their values. */
static const char *collect(int ms) {
	char *s = buf();
	struct _pulse p;
	int n = 0;
	s[0] = 0;
	while (n < 6 && precv(ms * MS, &p) == 1) {
		size_t l = strlen(s);
		snprintf(s + l, BUFSZ - l, "%s%#lx", n ? ", " : "", p.value.sival_long);
		n++;
	}
	return n ? s : "none";
}

/* arm arms fd for input with the registered event carrying value v and
 * formats the result. */
static const char *arm(int fd, long v) {
	struct sigevent e = ev;
	e.sigev_value.sival_long = v;
	int r = ionotify(fd, _NOTIFY_ACTION_POLLARM, _NOTIFY_COND_INPUT, &e);
	char *s = buf();
	if (r == -1)
		snprintf(s, BUFSZ, "-1 (%s)", errname(errno));
	else
		snprintf(s, BUFSZ, "%#x", (unsigned)r);
	return s;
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

/* ---- 1. poll() and select() on an armed descriptor --------------------- */

enum { PIPE, TCP, PTY, NKINDS };
static const char *kindname[NKINDS] = {"pipe", "tcp", "pty"};

/* A pair. in is armed and polled, and trig is written to make in
 * readable. */
struct pair {
	int in, trig, other;
};

static int mkpair(int kind, struct pair *pp) {
	int f[2], one = 1;
	struct sockaddr_in sa;
	socklen_t sl = sizeof sa;
	pp->other = -1;
	switch (kind) {
	case PIPE:
		if (pipe2(f, O_NONBLOCK) != 0)
			return -1;
		pp->in = f[0];
		pp->trig = f[1];
		return 0;
	case PTY:
		pp->in = posix_openpt(O_RDWR | O_NOCTTY);
		if (pp->in < 0 || grantpt(pp->in) != 0 || unlockpt(pp->in) != 0 || ptsname(pp->in) == NULL)
			return -1;
		pp->trig = open(ptsname(pp->in), O_RDWR | O_NOCTTY);
		if (pp->trig < 0)
			return -1;
		nb(pp->in);
		nb(pp->trig);
		return 0;
	default:
		pp->other = socket(AF_INET, SOCK_STREAM, 0);
		memset(&sa, 0, sizeof sa);
		sa.sin_family = AF_INET;
		sa.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
		if (pp->other < 0 || bind(pp->other, (struct sockaddr *)&sa, sizeof sa) != 0 ||
			listen(pp->other, 8) != 0 || getsockname(pp->other, (struct sockaddr *)&sa, &sl) != 0)
			return -1;
		pp->trig = socket(AF_INET, SOCK_STREAM, 0);
		if (pp->trig < 0 || connect(pp->trig, (struct sockaddr *)&sa, sizeof sa) != 0)
			return -1;
		pp->in = accept(pp->other, NULL, NULL);
		if (pp->in < 0)
			return -1;
		nb(pp->in);
		nb(pp->trig);
		setsockopt(pp->in, IPPROTO_TCP, TCP_NODELAY, &one, sizeof one);
		setsockopt(pp->trig, IPPROTO_TCP, TCP_NODELAY, &one, sizeof one);
		return 0;
	}
}

static void closepair(struct pair *pp) {
	close(pp->in);
	close(pp->trig);
	if (pp->other >= 0)
		close(pp->other);
	struct _pulse p;
	while (precv(0, &p) == 1)
		;
}

struct pollarg {
	int fd, ms;
	int ret, err, revents;
	int64_t el;
};

static void *poller(void *v) {
	struct pollarg *a = v;
	struct pollfd pf = {a->fd, POLLIN, 0};
	int64_t t0 = now_ns();
	a->ret = poll(&pf, 1, a->ms);
	a->err = a->ret == -1 ? errno : 0;
	a->revents = pf.revents;
	a->el = now_ns() - t0;
	return NULL;
}

static const char *pollres(struct pollarg *a) {
	char *s = buf();
	if (a->ret == -1)
		snprintf(s, BUFSZ, "-1 (%s) after %lld ms", errname(a->err), (long long)a->el / MS);
	else
		snprintf(s, BUFSZ, "%d, revents %#x, after %lld ms", a->ret, a->revents, (long long)a->el / MS);
	return s;
}

static void polling(void) {
	for (int k = 0; k < NKINDS; k++) {
		struct pair pp;
		const char *kn = kindname[k];
		if (mkpair(k, &pp) != 0) {
			printf("1 %s: setup failed, %s\n", kn, errname(errno));
			continue;
		}
		drain(pp.in);

		const char *r = arm(pp.in, 0xa);
		struct pollfd pf = {pp.in, POLLIN, 0};
		int pr = poll(&pf, 1, 10);
		put(pp.trig);
		printf("1.1 %s: POLLARM INPUT (0xa) returned %s, then poll(POLLIN, 10 ms) returned %d; pulses after a write: %s\n",
			kn, r, pr, collect(QUIET_MS));
		drain(pp.in);

		r = arm(pp.in, 0xa);
		fd_set rf;
		FD_ZERO(&rf);
		FD_SET(pp.in, &rf);
		struct timeval tv = {0, 10000};
		int sr = select(pp.in + 1, &rf, NULL, NULL, &tv);
		put(pp.trig);
		printf("1.2 %s: POLLARM INPUT (0xa) returned %s, then select(read, 10 ms) returned %d; pulses after a write: %s\n",
			kn, r, sr, collect(QUIET_MS));
		drain(pp.in);

		int d = dup(pp.in);
		r = arm(pp.in, 0xa);
		struct pollfd pd = {d, POLLIN, 0};
		pr = poll(&pd, 1, 10);
		put(pp.trig);
		printf("1.3 %s: POLLARM INPUT (0xa) returned %s, then poll(POLLIN, 10 ms) on a dup() of the descriptor returned %d; pulses after a write: %s\n",
			kn, r, pr, collect(QUIET_MS));
		close(d);
		drain(pp.in);

		struct pollarg a = {.fd = pp.in, .ms = 1000};
		pthread_t th;
		pthread_create(&th, NULL, poller, &a);
		sleep_ms(50);
		r = arm(pp.in, 0xa);
		sleep_ms(50);
		put(pp.trig);
		const char *pulses = collect(QUIET_MS);
		pthread_join(th, NULL);
		printf("1.4 %s: a thread in poll(POLLIN, 1 s), then POLLARM INPUT (0xa) returned %s, then a write: pulses %s; poll() returned %s\n",
			kn, r, pulses, pollres(&a));
		drain(pp.in);

		struct pollarg b = {.fd = pp.in, .ms = 1000};
		r = arm(pp.in, 0xa);
		pthread_create(&th, NULL, poller, &b);
		sleep_ms(50);
		put(pp.trig);
		pulses = collect(QUIET_MS);
		pthread_join(th, NULL);
		printf("1.5 %s: POLLARM INPUT (0xa) returned %s, then a thread in poll(POLLIN, 1 s), then a write: pulses %s; poll() returned %s\n",
			kn, r, pulses, pollres(&b));
		drain(pp.in);

		struct pollarg c = {.fd = pp.in, .ms = 10};
		r = arm(pp.in, 0xa);
		pthread_create(&th, NULL, poller, &c);
		pthread_join(th, NULL);
		put(pp.trig);
		printf("1.6 %s: POLLARM INPUT (0xa) returned %s, then poll(POLLIN, 10 ms) in another thread returned %s; pulses after a write: %s\n",
			kn, r, pollres(&c), collect(QUIET_MS));
		drain(pp.in);
		closepair(&pp);
	}
}

/* ---- 2. A kernel call in a signal handler between TimerTimeout and the
 *         receive ------------------------------------------------------ */

enum { H_NONE, H_SEMPOST, H_WRITE, H_PULSE, H_CLOCK, NHANDLERS };
static const char *hname[NHANDLERS] = {
	"no kernel call", "sem_post on a semaphore", "write of 1 byte to a pipe",
	"MsgSendPulse to another channel", "clock_gettime",
};

static volatile int hmode, hret, herr;
static volatile int usr1seen;
static sem_t hsem;
static int hpipe[2];
static int hchid, hcoid;

static void onusr1(int s) {
	(void)s;
	int e = errno;
	struct timespec t;
	switch (hmode) {
	case H_SEMPOST:
		hret = sem_post(&hsem);
		break;
	case H_WRITE:
		hret = write(hpipe[1], "x", 1);
		break;
	case H_PULSE:
		hret = MsgSendPulse(hcoid, -1, 2, 0x77);
		break;
	case H_CLOCK:
		hret = clock_gettime(CLOCK_MONOTONIC, &t);
		break;
	default:
		hret = 0;
	}
	herr = hret == -1 ? errno : 0;
	errno = e;
	usr1seen = 1;
}

struct rcvarg {
	uint64_t timeout;
	int ret, err;
	int64_t el;
};

/* receiver arms the timeout, spins until the SIGUSR1 handler has run,
 * then receives on the (empty) channel. */
static void *receiver(void *v) {
	struct rcvarg *a = v;
	struct _pulse p;
	uint64_t t = a->timeout;
	int64_t t0 = now_ns();
	TimerTimeout(CLOCK_MONOTONIC, _NTO_TIMEOUT_RECEIVE, NULL, &t, NULL);
	while (!usr1seen)
		;
	a->ret = MsgReceivePulse(chid, &p, sizeof p, NULL);
	a->err = a->ret == -1 ? errno : 0;
	a->el = now_ns() - t0;
	return NULL;
}

static void handlers(void) {
	struct sigaction sa;
	memset(&sa, 0, sizeof sa);
	sa.sa_handler = onusr1;
	sigaction(SIGUSR1, &sa, NULL);
	sem_init(&hsem, 0, 0);
	if (pipe(hpipe) != 0)
		printf("2 pipe failed, %s\n", errname(errno));
	hchid = ChannelCreate(_NTO_CHF_PRIVATE);
	hcoid = ConnectAttach(0, 0, hchid, _NTO_SIDE_CHANNEL, 0);
	static const uint64_t tmo[] = {200 * MS, 0};
	for (unsigned i = 0; i < sizeof tmo / sizeof tmo[0]; i++)
		for (int h = 0; h < NHANDLERS; h++) {
			struct rcvarg a = {.timeout = tmo[i]};
			pthread_t th;
			hmode = h;
			usr1seen = 0;
			hret = 0;
			herr = 0;
			pthread_create(&th, NULL, receiver, &a);
			sleep_ms(20);
			pthread_kill(th, SIGUSR1);
			sleep_ms(1000);
			MsgSendPulse(coid, -1, 1, 0x55);
			pthread_join(th, NULL);
			struct _pulse p;
			while (precv(0, &p) == 1)
				;
			printf("2 TimerTimeout %lld ms, then a SIGUSR1 handler (%s, returned %d%s%s) runs before MsgReceivePulse: returned %d (%s) %lld ms after the TimerTimeout (a pulse was sent 1020 ms after it)\n",
				(long long)(tmo[i] / MS), hname[h], hret, herr ? ", " : "", herr ? errname(herr) : "",
				a.ret, errname(a.err), (long long)(a.el / MS));
		}
}

/* ---- 3. Arms made by different threads --------------------------------- */

static int bad;

/* armarg describes one thread of step 3. The thread arms fd for input
 * with value v, unless fd is -1, and posts armed. Then it exits. With stay
 * set, it waits for release first. */
struct armarg {
	int fd, stay, tid;
	long v;
	const char *ret;
	sem_t armed, release;
	pthread_t th;
};

static void *armer(void *p) {
	struct armarg *a = p;
	a->tid = (int)pthread_self();
	a->ret = a->fd >= 0 ? arm(a->fd, a->v) : "";
	sem_post(&a->armed);
	if (a->stay)
		while (sem_wait(&a->release) != 0 && errno == EINTR)
			;
	return NULL;
}

/* startarm starts an arming thread and returns once it has armed. */
static void startarm(struct armarg *a, int fd, long v, int stay) {
	a->fd = fd;
	a->v = v;
	a->stay = stay;
	sem_init(&a->armed, 0, 0);
	sem_init(&a->release, 0, 0);
	pthread_create(&a->th, NULL, armer, a);
	while (sem_wait(&a->armed) != 0 && errno == EINTR)
		;
	if (!stay)
		pthread_join(a->th, NULL);
}

/* endarm lets a thread started with stay exit and joins it. */
static void endarm(struct armarg *a) {
	sem_post(&a->release);
	pthread_join(a->th, NULL);
}

/* A step of 3 is a sequence of threads, each started after the previous
 * one has armed. In ops, a letter names a thread. A arms with 0xa, B arms
 * with 0xb, and S does not arm. A lower-case letter keeps the thread
 * running until the pulses are collected. An upper-case letter lets it
 * exit, and it is joined before the next thread starts. Then one write
 * makes the descriptor readable. exp lists the pulses that come. */
static const struct {
	const char *step, *ops, *exp;
} steps3[] = {
	{"3.1", "ab", "0xb, 0xa"},
	{"3.2", "A", "0xa"},
	{"3.3", "Ab", "0xb"},
	{"3.4", "Asb", "0xb, 0xa"},
	{"3.5", "aB", "0xb, 0xa"},
	{"3.6", "AB", "0xb"},
};

static void threads(void) {
	static const int kinds[] = {PIPE, TCP};
	for (unsigned k = 0; k < sizeof kinds / sizeof kinds[0]; k++)
		for (unsigned i = 0; i < sizeof steps3 / sizeof steps3[0]; i++) {
			const char *kn = kindname[kinds[k]], *ops = steps3[i].ops, *pulses;
			struct armarg t[4];
			struct pair pp;
			char desc[BUFSZ];
			int n = strlen(ops), j;
			size_t l;

			if (mkpair(kinds[k], &pp) != 0) {
				printf("%s %s: setup failed, %s\n", steps3[i].step, kn, errname(errno));
				bad = 1;
				continue;
			}
			drain(pp.in);
			desc[0] = 0;
			for (j = 0; j < n; j++) {
				char c = ops[j] | 0x20;
				int stay = ops[j] == c;
				startarm(&t[j], c == 's' ? -1 : pp.in, c == 'a' ? 0xa : 0xb, stay);
				l = strlen(desc);
				if (c == 's')
					snprintf(desc + l, sizeof desc - l, "%s%c (tid %d) runs", j ? ", then " : "", ops[j] & ~0x20,
						 t[j].tid);
				else
					snprintf(desc + l, sizeof desc - l, "%s%c (tid %d) arms INPUT with %#lx (returned %s)%s",
						 j ? ", then " : "", ops[j] & ~0x20, t[j].tid, t[j].v, t[j].ret,
						 stay ? " and runs" : " and exits");
			}
			put(pp.trig);
			pulses = collect(QUIET_MS);
			for (j = 0; j < n; j++)
				if (t[j].stay)
					endarm(&t[j]);
			printf("%s %s: %s; pulses after a write: %s\n", steps3[i].step, kn, desc, pulses);
			if (strcmp(pulses, steps3[i].exp) != 0) {
				printf("%s %s: FACT DIFFERS: pulses %s, expected %s\n", steps3[i].step, kn, pulses,
				       steps3[i].exp);
				bad = 1;
			}
			closepair(&pp);
		}
}

int main(void) {
	setvbuf(stdout, NULL, _IOLBF, 0);
	chid = ChannelCreate(_NTO_CHF_PRIVATE | _NTO_CHF_FIXED_PRIORITY);
	coid = ConnectAttach(0, 0, chid, _NTO_SIDE_CHANNEL, _NTO_COF_CLOEXEC);
	if (chid == -1 || coid == -1) {
		printf("channel: %s\n", errname(errno));
		return 1;
	}
	SIGEV_PULSE_INIT(&ev, coid, SIGEV_PULSE_PRIO_INHERIT, 1, 0);
	ev.sigev_notify |= SIGEV_FLAG_UPDATEABLE;
	if (MsgRegisterEvent(&ev, _NTO_REGEVENT_ALLOW_ANY_SERVER) == -1) {
		printf("MsgRegisterEvent: %s\n", errname(errno));
		return 1;
	}
	polling();
	handlers();
	threads();
	return bad;
}
