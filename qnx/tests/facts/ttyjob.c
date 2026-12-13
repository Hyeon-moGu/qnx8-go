/* Facts about controlling terminals and job control on QNX, for the fork
 * path of Go's syscall.StartProcess (the SysProcAttr fields Setsid,
 * Setctty, Ctty, Foreground, Noctty and Chroot) and for the tests that use
 * them: TestForeground and TestForegroundSignal of syscall,
 * TestTerminalSignal of os/signal. The program opens its own pty, so it
 * does not need a terminal of its own. A child that is the leader of a new
 * session takes the pty slave as its controlling terminal, as Go's Setsid
 * and Setctty do, and runs steps 1 to 5. Step 6 needs root. Each fact line
 * says PASS when the target does what the line states, and FAIL
 * otherwise. The facts are what POSIX specifies, except 3.3, 5.1 and 5.4,
 * which state what QNX 8.0 does in its place. Lines without PASS or FAIL
 * show values. The program exits 0 only when every fact holds. Every
 * child waits for a go-ahead from its parent, so that the parent can move
 * the foreground group first.
 *  1. setsid(), then ioctl(TIOCSCTTY) on the slave. Then open("/dev/tty")
 *     works, tcgetsid gives the session and tcgetpgrp the leader's group.
 *  2. tcsetpgrp and ioctl(TIOCSPGRP) move the foreground group. They are
 *     called from the foreground group, from a background group that
 *     ignores or blocks SIGTTOU, which POSIX allows, and from a background
 *     group with the default action, which POSIX stops with SIGTTOU.
 *  3. the default termios of the slave. kill(SIGTSTP) stops a child,
 *     waitpid(WUNTRACED) reports it, SIGCONT continues it and
 *     waitpid(WCONTINUED) reports that. On QNX waitpid(WCONTINUED) also
 *     reports a SIGCONT that finds the child running (3.3). The VSUSP
 *     character written to the master stops the foreground group with
 *     SIGTSTP, in the sequence of TestTerminalSignal. A handler for
 *     SIGTSTP runs for it.
 *     The VINTR character kills the foreground group with SIGINT.
 *  4. a read from a background group stops it with SIGTTIN. A write stops
 *     it with SIGTTOU when TOSTOP is set and succeeds when it is clear.
 *  5. ioctl(TIOCNOTTY) on /dev/tty gives up the controlling terminal in
 *     the session leader. On QNX a process that is not the session leader
 *     gets EPERM and keeps the terminal (5.1, Go's Noctty without Setsid).
 *     After the leader gave the terminal up, tcgetsid on QNX returns 0
 *     and does not fail with ENOTTY (5.4). Also what TIOCNOTTY returns in
 *     the leader of a new session without a terminal (Go's Setsid with
 *     Noctty).
 *  6. chroot() in a child and what the child then sees.
 * Line 0.1 shows which of SIGTSTP, SIGTTIN and SIGTTOU the program
 * inherited ignored. The children here set the default action themselves.
 * The parent sends SIGCONT to a stopped child only when the process
 * manager reports the child stopped (3.2, 3.5), so that each step starts
 * from a known state.
 * Every wait has a time limit, long enough for the emulated aarch64le
 * target, and a wait that runs out is a FAIL. A child counts as gone only
 * when waitpid no longer knows it. Every other child is killed and
 * reaped. The children write to /dev/null, so none of them holds the
 * output of the program open. A watchdog in the first process kills every
 * child and ends the program with a FAIL line when it runs too long. */
#include <devctl.h>
#include <errno.h>
#include <fcntl.h>
#include <limits.h>
#include <poll.h>
#include <signal.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/ioctl.h>
#include <sys/neutrino.h>
#include <sys/procfs.h>
#include <sys/stat.h>
#include <sys/wait.h>
#include <termios.h>
#include <time.h>
#include <unistd.h>

/* Time limits. A wait for an event that must come gets EVENT_MS
 * milliseconds. The watchdog ends the program after WATCHDOG_S seconds. */
#define EVENT_MS 30000
#define EVENT_TEXT "30 s"
#define WATCHDOG_S 280
#define WATCHDOG_TEXT "280 s"

#define E(x) {x, #x}
static const struct {
	int e;
	const char *name;
} errs[] = {E(EPERM), E(ENOENT), E(ESRCH), E(EINTR), E(EIO), E(ENXIO), E(EBADF), E(ECHILD), E(EAGAIN),
	    E(EACCES), E(EINVAL), E(ENOTTY), E(ENOTDIR), E(ENOSYS), E(ELIBACC), E(EOPNOTSUPP), E(ENOTSUP)};

static const char *ename(int e) {
	static char buf[32];
	for (size_t i = 0; i < sizeof errs / sizeof errs[0]; i++)
		if (errs[i].e == e)
			return errs[i].name;
	snprintf(buf, sizeof buf, "errno %d", e);
	return buf;
}

#define S(x) {x, #x}
static const struct {
	int sig;
	const char *name;
} sigs[] = {S(SIGHUP), S(SIGINT), S(SIGQUIT), S(SIGABRT), S(SIGKILL), S(SIGSEGV), S(SIGALRM), S(SIGTERM),
	    S(SIGCHLD), S(SIGSTOP), S(SIGTSTP), S(SIGCONT), S(SIGTTIN), S(SIGTTOU)};

static const char *signame(int sig) {
	static char buf[32];
	for (size_t i = 0; i < sizeof sigs / sizeof sigs[0]; i++)
		if (sigs[i].sig == sig)
			return sigs[i].name;
	snprintf(buf, sizeof buf, "signal %d", sig);
	return buf;
}

/* Rotating buffers for the helpers that format a value. */
static char *rbuf(void) {
	static char b[16][96];
	static int k;
	return b[k++ % 16];
}

/* ret formats the result of a call: the value, or -1 and errno. */
static const char *ret(int r, int e) {
	char *b = rbuf();
	if (r < 0)
		snprintf(b, 96, "-1 %s", ename(e));
	else
		snprintf(b, 96, "%d", r);
	return b;
}

static const char *desc(int st) {
	char *b = rbuf();
	if (WIFCONTINUED(st))
		snprintf(b, 96, "continued (status 0x%x)", st);
	else if (WIFEXITED(st))
		snprintf(b, 96, "exited %d", WEXITSTATUS(st));
	else if (WIFSIGNALED(st))
		snprintf(b, 96, "killed by %s", signame(WTERMSIG(st)));
	else if (WIFSTOPPED(st))
		snprintf(b, 96, "stopped by %s", signame(WSTOPSIG(st)));
	else
		snprintf(b, 96, "status 0x%x", st);
	return b;
}

/* Names of process groups for the output. */
static struct {
	pid_t pid;
	const char *name;
} names[64];
static int nnames;

static void addname(pid_t pid, const char *name) {
	if (nnames < 64) {
		names[nnames].pid = pid;
		names[nnames].name = name;
		nnames++;
	}
}

/* grp formats a process group ID that a call returned. */
static const char *grp(pid_t p, int e) {
	if (p < 0)
		return ret(p, e);
	for (int i = 0; i < nnames; i++)
		if (names[i].pid == p) {
			char *b = rbuf();
			snprintf(b, 96, "%s", names[i].name);
			return b;
		}
	char *b = rbuf();
	snprintf(b, 96, "pid %d", (int)p);
	return b;
}

static int nfail;

static void fact(const char *num, int ok, const char *fmt, ...) {
	char buf[1024];
	va_list ap;
	va_start(ap, fmt);
	vsnprintf(buf, sizeof buf, fmt, ap);
	va_end(ap);
	printf("%s %s %s\n", num, ok ? "PASS" : "FAIL", buf);
	if (!ok)
		nfail++;
}

static void msleep(int ms) {
	struct timespec ts = {ms / 1000, (ms % 1000) * 1000000L};
	while (nanosleep(&ts, &ts) < 0 && errno == EINTR)
		;
}

static long long now_ms(void) {
	struct timespec ts;
	clock_gettime(CLOCK_MONOTONIC, &ts);
	return ts.tv_sec * 1000LL + ts.tv_nsec / 1000000;
}

static pid_t L;       /* the session leader */
static int m = -1;    /* pty master */
static int s = -1;    /* pty slave */
static int pidw = -1; /* the leader sends the pid of each child here */
static int resw = -1; /* a child's end of its result pipe */

/* quiet points stdin, stdout and stderr at /dev/null. A child that
 * outlives the program then does not hold its output open. */
static void quiet(void) {
	int fd = open("/dev/null", O_RDWR);
	if (fd < 0)
		return;
	dup2(fd, 0);
	dup2(fd, 1);
	dup2(fd, 2);
	if (fd > 2)
		close(fd);
}

/* Records that a child sends to its parent: a tag, a result and an errno
 * or a value. */
static void say(int tag, int r, int e) {
	int rec[3] = {tag, r, e};
	write(resw, rec, sizeof rec);
}

/* hear reads the next record from fd within ms milliseconds. It returns 1
 * when it read one, 0 when none came in time and -1 at the end of the
 * pipe. */
static int hear(int fd, int rec[3], int ms) {
	long long end = now_ms() + ms;
	for (;;) {
		long long left = end - now_ms();
		struct pollfd p = {fd, POLLIN, 0};
		int r = poll(&p, 1, left > 0 ? (int)left : 0);
		if (r < 0 && errno == EINTR)
			continue;
		if (r <= 0)
			return 0;
		ssize_t n = read(fd, rec, 3 * sizeof(int));
		if (n == (ssize_t)(3 * sizeof(int)))
			return 1;
		if (n < 0 && errno == EINTR)
			continue;
		return -1;
	}
}

/* hearTag reads records from fd until one with tag arrives, within ms
 * milliseconds. With ms 0 it reads only the records that are there. */
static int hearTag(int fd, int tag, int rec[3], int ms) {
	long long end = now_ms() + ms;
	for (;;) {
		long long left = end - now_ms();
		if (hear(fd, rec, left > 0 ? (int)left : 0) != 1)
			return 0;
		if (rec[0] == tag)
			return 1;
	}
}

struct kid {
	pid_t pid;
	int rfd;    /* the child's records */
	int gofd;   /* the go-ahead */
	int reaped; /* waitpid no longer knows it */
};

/* child starts fn in a new child. With ownpgrp the child gets a process
 * group of its own. The child sets the default action for SIGINT,
 * SIGTSTP, SIGTTIN and SIGTTOU, unblocks every signal, and then waits until
 * release is called before it runs fn. */
static struct kid child(const char *name, int ownpgrp, void (*fn)(void)) {
	struct kid k = {0, -1, -1, 0};
	int p[2], g[2];
	if (pipe(p) < 0 || pipe(g) < 0) {
		perror("pipe");
		exit(2);
	}
	pid_t pid = fork();
	if (pid < 0) {
		perror("fork");
		exit(2);
	}
	if (pid == 0) {
		quiet();
		if (pidw >= 0)
			close(pidw);
		pidw = -1;
		close(p[0]);
		close(g[1]);
		resw = p[1];
		if (ownpgrp)
			setpgid(0, 0);
		int dfl[] = {SIGINT, SIGTSTP, SIGTTIN, SIGTTOU};
		for (size_t i = 0; i < sizeof dfl / sizeof dfl[0]; i++)
			signal(dfl[i], SIG_DFL);
		sigset_t none;
		sigemptyset(&none);
		sigprocmask(SIG_SETMASK, &none, NULL);
		char c;
		while (read(g[0], &c, 1) < 0 && errno == EINTR)
			;
		close(g[0]);
		fn();
		_exit(0);
	}
	close(p[1]);
	close(g[0]);
	if (ownpgrp)
		setpgid(pid, pid);
	if (pidw >= 0)
		write(pidw, &pid, sizeof pid);
	addname(pid, name);
	k.pid = pid;
	k.rfd = p[0];
	k.gofd = g[1];
	return k;
}

static void release(struct kid *k) {
	write(k->gofd, "g", 1);
	close(k->gofd);
	k->gofd = -1;
}

/* gone tells whether pid is no longer a child of this process. It is
 * asked after waitpid reported the end of pid. */
static int gone(pid_t pid) {
	for (int i = 0; i < 8; i++) {
		int st;
		pid_t r = waitpid(pid, &st, WNOHANG);
		if (r < 0 && errno == ECHILD)
			return 1;
		if (r == 0)
			return 0;
	}
	return 0;
}

/* waitkid waits up to ms milliseconds for k to change state as flags
 * select (WUNTRACED, WCONTINUED, or 0 for its end). It returns 0 when
 * waitpid reported nothing in time, and 1 when it reported a change and
 * set *st. It returns 2 when waitpid reported an end but the child is
 * still there. With ms 0 it asks once. */
static int waitkid(struct kid *k, int flags, int *st, int ms) {
	long long end = now_ms() + ms;
	for (;;) {
		*st = 0x7f7f7f7f;
		pid_t r = waitpid(k->pid, st, flags | WNOHANG);
		if (r == k->pid) {
			if (WIFSTOPPED(*st) || WIFCONTINUED(*st))
				return 1;
			if (!gone(k->pid))
				return 2;
			k->reaped = 1;
			return 1;
		}
		if (r < 0 && errno == ECHILD) {
			k->reaped = 1;
			return 0;
		}
		if (r < 0 && errno != EINTR)
			return 0;
		if (now_ms() >= end)
			return 0;
		msleep(5);
	}
}

/* said formats what waitkid returned. */
static const char *said(int got, int st, const char *none) {
	if (got == 0)
		return none;
	if (got == 1)
		return desc(st);
	char *b = rbuf();
	snprintf(b, 96, "%s (status 0x%x), yet the child is still there", desc(st), st);
	return b;
}

/* finish kills k unless it is gone, and reaps it. It then tells the
 * first process that k is gone. */
static void finish(struct kid *k) {
	for (int i = 0; i < 3 && !k->reaped; i++) {
		kill(k->pid, SIGKILL);
		int st;
		waitkid(k, 0, &st, EVENT_MS);
	}
	if (k->reaped) {
		pid_t gonepid = -k->pid;
		if (pidw >= 0)
			write(pidw, &gonepid, sizeof gonepid);
	} else {
		printf("FAIL child %d did not end after SIGKILL\n", (int)k->pid);
		nfail++;
	}
	if (k->rfd >= 0)
		close(k->rfd);
	if (k->gofd >= 0)
		close(k->gofd);
	k->rfd = k->gofd = -1;
}

/* procstate waits up to EVENT_MS milliseconds until the process manager
 * reports pid stopped (stopped 1) or not stopped (stopped 0). It asks
 * with the devctl DCMD_PROC_INFO on /proc/pid/as. */
static int procstate(pid_t pid, int stopped) {
	char path[64];
	snprintf(path, sizeof path, "/proc/%d/as", (int)pid);
	long long end = now_ms() + EVENT_MS;
	for (;;) {
		int fd = open(path, O_RDONLY);
		if (fd < 0)
			return 0;
		procfs_info info;
		memset(&info, 0, sizeof info);
		int r = devctl(fd, DCMD_PROC_INFO, &info, sizeof info, NULL);
		close(fd);
		if (r != EOK)
			return 0;
		if (((info.flags & _NTO_PF_STOPPED) != 0) == stopped)
			return 1;
		if (now_ms() >= end)
			return 0;
		msleep(5);
	}
}

/* drain reads and discards what the master has to read: echoes and
 * the children's output. */
static void drain(void) {
	char buf[256];
	struct pollfd p = {m, POLLIN, 0};
	while (poll(&p, 1, 20) > 0 && (p.revents & POLLIN))
		if (read(m, buf, sizeof buf) <= 0)
			break;
}

/* fg makes the leader's group the foreground group again. The leader
 * ignores SIGTTOU. */
static void fg(void) {
	tcsetpgrp(s, L);
	tcflush(s, TCIOFLUSH);
	drain();
}

/* The children. */

static void waiter(void) {
	say('R', 0, 0);
	for (;;)
		pause();
}

/* reader reports that it is ready and reads one byte from the slave. */
static void reader(void) {
	char c = 0;
	say('R', 0, 0);
	ssize_t n = read(s, &c, 1);
	say('D', (int)n, n < 0 ? errno : c);
	_exit(n == 1 && c == '\n' ? 0 : 1);
}

static void writer(void) {
	ssize_t n = write(s, "x", 1);
	say('W', (int)n, n < 0 ? errno : 0);
	_exit(n == 1 ? 0 : 1);
}

static void ontstp(int sig) {
	(void)sig;
	say('T', 0, 0);
}

static void tstpreader(void) {
	struct sigaction sa;
	memset(&sa, 0, sizeof sa);
	sa.sa_handler = ontstp;
	sigaction(SIGTSTP, &sa, NULL);
	reader();
}

enum { TTOU_IGNORE, TTOU_BLOCK, TTOU_DEFAULT };
static int ttoumode;

/* setfg makes the child's own group the foreground group, with SIGTTOU as
 * ttoumode says. It then unblocks SIGTTOU. A pending SIGTTOU is delivered
 * before sigprocmask returns, and stops it. */
static void setfg(void) {
	sigset_t ttou;
	sigemptyset(&ttou);
	sigaddset(&ttou, SIGTTOU);
	if (ttoumode == TTOU_IGNORE)
		signal(SIGTTOU, SIG_IGN);
	if (ttoumode == TTOU_BLOCK)
		sigprocmask(SIG_BLOCK, &ttou, NULL);
	int pg = getpgrp();
	int r = ioctl(s, TIOCSPGRP, &pg);
	int e = errno;
	pid_t g = tcgetpgrp(s);
	say('S', r, e);
	say('G', g, errno);
	sigprocmask(SIG_UNBLOCK, &ttou, NULL);
	_exit(0);
}

/* notty opens /dev/tty, gives it up with TIOCNOTTY and opens it again. */
static void notty(void) {
	int t = open("/dev/tty", O_RDWR);
	say('O', t < 0 ? -1 : 0, errno);
	errno = 0;
	int r = ioctl(t, TIOCNOTTY, 0);
	say('N', r, errno);
	errno = 0;
	r = tcsetsid(-1, getpid());
	say('Q', r, errno);
	int t2 = open("/dev/tty", O_RDWR);
	say('P', t2 < 0 ? -1 : 0, errno);
	pid_t sid = tcgetsid(s);
	say('I', sid, errno);
	_exit(0);
}

/* thief is the leader of a new session and asks for the slave, which is
 * the controlling terminal of the first session. */
static void thief(void) {
	setsid();
	errno = 0;
	int r = ioctl(s, TIOCSCTTY, 0);
	say('C', r, errno);
	errno = 0;
	pid_t sid = tcgetsid(s);
	say('I', sid, errno);
	_exit(0);
}

/* newsession is the leader of a new session without a terminal, and gives
 * up the terminal it does not have. */
static void newsession(void) {
	pid_t sid = setsid();
	say('S', sid == getpid() ? 0 : -1, errno);
	errno = 0;
	int r = ioctl(s, TIOCNOTTY, 0);
	say('N', r, errno);
	_exit(0);
}

/* Step 1: the controlling terminal. */
static void step1(void) {
	errno = 0;
	pid_t sid = setsid();
	int esid = errno;
	addname(L, "the leader's group");
	int t0 = open("/dev/tty", O_RDWR);
	int e0 = errno;
	if (t0 >= 0)
		close(t0);
	errno = 0;
	int r = ioctl(s, TIOCSCTTY, 0);
	int er = errno;
	int t = open("/dev/tty", O_RDWR);
	int et = errno;
	if (t >= 0)
		close(t);
	pid_t gs = tcgetsid(s);
	int egs = errno;
	pid_t gp = tcgetpgrp(s);
	int egp = errno;
	printf("1.0 in a child: setsid() = %s, then open(\"/dev/tty\") = %s\n",
	       sid == L ? "its pid" : ret(sid, esid), t0 >= 0 ? "ok" : ret(-1, e0));
	fact("1.1", r == 0 && t >= 0 && gs == L && gp == L,
	     "ioctl(slave, TIOCSCTTY) = %s, then open(\"/dev/tty\") = %s, tcgetsid(slave) = %s, tcgetpgrp(slave) = %s",
	     ret(r, er), t >= 0 ? "ok" : ret(-1, et), gs == L ? "the leader's pid" : ret(gs, egs), grp(gp, egp));

	int rec[3], st;
	int cr = -2, ce = 0, ci = -2, cie = 0;
	struct kid c = child("the child's group", 0, thief);
	release(&c);
	if (hearTag(c.rfd, 'C', rec, EVENT_MS)) {
		cr = rec[1];
		ce = rec[2];
	}
	if (hearTag(c.rfd, 'I', rec, EVENT_MS)) {
		ci = rec[1];
		cie = rec[2];
	}
	waitkid(&c, 0, &st, EVENT_MS);
	finish(&c);
	errno = 0;
	gs = tcgetsid(s);
	egs = errno;
	fact("1.2", cr == -1 && ce == EPERM && gs == L,
	     "a child that leads a second session: ioctl(slave, TIOCSCTTY) = %s, tcgetsid(slave) in it = %s, then "
	     "tcgetsid(slave) in the leader = %s",
	     ret(cr, ce), ci == L ? "the leader's pid" : ci == c.pid ? "its own pid" : ret(ci, cie),
	     gs == L ? "the leader's pid" : ret(gs, egs));
	/* Take the terminal back if the second session took it. */
	if (gs != L)
		ioctl(s, TIOCSCTTY, 0);
}

/* Step 2: moving the foreground group. */
static void step2(void) {
	int st, rec[3];
	struct kid c = child("the child's group", 1, waiter);
	release(&c);
	errno = 0;
	int r = tcsetpgrp(s, c.pid);
	int e = errno;
	pid_t g = tcgetpgrp(s);
	fact("2.1", r == 0 && g == c.pid, "tcsetpgrp(slave, a child's group) from the foreground group = %s, then tcgetpgrp = %s",
	     ret(r, e), grp(g, errno));

	errno = 0;
	r = tcsetpgrp(s, L);
	e = errno;
	g = tcgetpgrp(s);
	fact("2.2", r == 0 && g == L,
	     "tcsetpgrp(slave, own group) from a background group that ignores SIGTTOU = %s, then tcgetpgrp = %s", ret(r, e),
	     grp(g, errno));

	int pg = c.pid;
	errno = 0;
	r = ioctl(s, TIOCSPGRP, &pg);
	e = errno;
	g = tcgetpgrp(s);
	int gi = -1;
	int egi = 0;
	errno = 0;
	if (ioctl(s, TIOCGPGRP, &gi) < 0)
		egi = errno;
	fact("2.3", r == 0 && g == c.pid && gi == c.pid,
	     "ioctl(slave, TIOCSPGRP, a child's group) from the foreground group = %s, then tcgetpgrp = %s, ioctl(TIOCGPGRP) = %s",
	     ret(r, e), grp(g, errno), egi ? ret(-1, egi) : grp(gi, 0));
	fg();
	finish(&c);

	/* What Go's Foreground does in the child: a new group, then
	 * TIOCSPGRP with signals blocked. */
	ttoumode = TTOU_BLOCK;
	c = child("the child's group", 1, setfg);
	release(&c);
	int gotS = hearTag(c.rfd, 'S', rec, EVENT_MS);
	int sr = rec[1], se = rec[2];
	int gotG = gotS && hearTag(c.rfd, 'G', rec, EVENT_MS);
	int got = waitkid(&c, WUNTRACED, &st, EVENT_MS);
	fact("2.4", gotS && sr == 0 && gotG && rec[1] == c.pid && got == 1 && WIFEXITED(st) && WEXITSTATUS(st) == 0,
	     "in a child in a new background group with SIGTTOU blocked: ioctl(TIOCSPGRP, own group) = %s, then tcgetpgrp = %s. "
	     "After it unblocks SIGTTOU the child %s",
	     gotS ? ret(sr, se) : "no answer", gotG ? grp(rec[1], rec[2]) : "no answer",
	     said(got, st, "did not end in " EVENT_TEXT));
	finish(&c);
	fg();

	/* The child writes its records before it stops or ends, so they are
	 * in the pipe when waitpid reports it. */
	ttoumode = TTOU_DEFAULT;
	c = child("the child's group", 1, setfg);
	release(&c);
	got = waitkid(&c, WUNTRACED, &st, EVENT_MS);
	gotS = hearTag(c.rfd, 'S', rec, 0);
	g = tcgetpgrp(s);
	fact("2.5", got == 1 && WIFSTOPPED(st) && WSTOPSIG(st) == SIGTTOU && !gotS && g == L,
	     "in a child in a new background group with the default action for SIGTTOU: ioctl(TIOCSPGRP, own group): the child "
	     "%s%s%s, then tcgetpgrp = %s",
	     said(got, st, "did not stop or end in " EVENT_TEXT), gotS ? ", the call returned " : "",
	     gotS ? ret(rec[1], rec[2]) : "", grp(g, errno));
	finish(&c);
	fg();
}

/* Step 3: stop and continue, and the characters VSUSP and VINTR. */
static void step3(void) {
	struct termios ti;
	if (tcgetattr(s, &ti) < 0) {
		fact("3.1", 0, "tcgetattr(slave) = %s", ret(-1, errno));
		return;
	}
	tcflag_t lf = ti.c_lflag;
	fact("3.1", (lf & ISIG) && ti.c_cc[VINTR] == 3 && ti.c_cc[VSUSP] == 26,
	     "default termios of the slave: c_lflag 0x%x (ISIG %s, ICANON %s, ECHO %s, IEXTEN %s, TOSTOP %s), c_cc[VINTR] 0x%02x, "
	     "c_cc[VSUSP] 0x%02x. TestTerminalSignal needs ISIG and VSUSP 0x1a",
	     (unsigned)lf, lf & ISIG ? "on" : "off", lf & ICANON ? "on" : "off", lf & ECHO ? "on" : "off",
	     lf & IEXTEN ? "on" : "off", lf & TOSTOP ? "on" : "off", ti.c_cc[VINTR], ti.c_cc[VSUSP]);
	cc_t vsusp = ti.c_cc[VSUSP] ? ti.c_cc[VSUSP] : 26;
	cc_t vintr = ti.c_cc[VINTR] ? ti.c_cc[VINTR] : 3;

	int st, st2, rec[3];
	struct kid c = child("the child's group", 1, waiter);
	release(&c);
	int ready = hearTag(c.rfd, 'R', rec, EVENT_MS);
	kill(c.pid, SIGTSTP);
	int got = waitkid(&c, WUNTRACED, &st, EVENT_MS);
	int stopped = got == 1 && WIFSTOPPED(st) && procstate(c.pid, 1);
	kill(c.pid, SIGCONT);
	int got2 = waitkid(&c, WCONTINUED, &st2, EVENT_MS);
	fact("3.2", ready && got == 1 && WIFSTOPPED(st) && WSTOPSIG(st) == SIGTSTP && stopped && got2 == 1 && WIFCONTINUED(st2),
	     "kill(child, SIGTSTP): waitpid(WUNTRACED) says %s%s. kill(child, SIGCONT): waitpid(WCONTINUED) says %s",
	     said(got, st, "nothing in " EVENT_TEXT),
	     stopped || got != 1 || !WIFSTOPPED(st) ? "" : ", the process manager does not report it stopped",
	     said(got2, st2, "nothing in " EVENT_TEXT));
	/* The reports of 3.2 are taken, so a single waitpid shows whether
	 * another one is pending. */
	int running = procstate(c.pid, 0);
	got = waitkid(&c, WUNTRACED | WCONTINUED, &st, 0);
	kill(c.pid, SIGCONT);
	got2 = waitkid(&c, WUNTRACED | WCONTINUED, &st2, EVENT_MS);
	fact("3.3", !got && got2 && WIFCONTINUED(st2),
	     "the child runs%s. waitpid(WUNTRACED|WCONTINUED) says %s. kill(child, SIGCONT) again: waitpid(WUNTRACED|WCONTINUED) "
	     "says %s",
	     running ? "" : " (the process manager does not report it running)", said(got, st, "nothing"),
	     said(got2, st2, "nothing in " EVENT_TEXT));
	finish(&c);

	/* The sequence of TestTerminalSignal. The terminal sends SIGTSTP and
	 * SIGINT to the foreground group when the character arrives, so the
	 * child gets them whether or not it is in read() yet. */
	c = child("the reader's group", 1, reader);
	int r = tcsetpgrp(s, c.pid);
	int e = errno;
	release(&c);
	ready = hearTag(c.rfd, 'R', rec, EVENT_MS);
	write(m, &vsusp, 1);
	got = waitkid(&c, WUNTRACED, &st, EVENT_MS);
	fact("3.4", r == 0 && ready && got == 1 && WIFSTOPPED(st) && WSTOPSIG(st) == SIGTSTP,
	     "a child in the foreground group reads the slave (tcsetpgrp = %s, %s). 0x%02x written to the master: "
	     "waitpid(WUNTRACED) says %s",
	     ret(r, e), ready ? "ready" : "did not report", vsusp, said(got, st, "nothing in " EVENT_TEXT));
	if (got == 1 && WIFSTOPPED(st)) {
		int r1 = tcsetpgrp(s, L);
		int e1 = errno;
		int r2 = tcsetpgrp(s, c.pid);
		int e2 = errno;
		stopped = procstate(c.pid, 1);
		kill(c.pid, SIGCONT);
		got2 = waitkid(&c, WCONTINUED, &st2, EVENT_MS);
		write(m, "\n", 1);
		int st3;
		int got3 = waitkid(&c, 0, &st3, EVENT_MS);
		int gotD = hearTag(c.rfd, 'D', rec, 0);
		fact("3.5",
		     r1 == 0 && r2 == 0 && stopped && got2 == 1 && WIFCONTINUED(st2) && got3 == 1 && WIFEXITED(st3) &&
			 WEXITSTATUS(st3) == 0,
		     "then the leader takes the terminal (%s) and gives it back (%s), SIGCONT%s: waitpid(WCONTINUED) says %s. "
		     "A newline to the master: the child %s, its read returned %s%s",
		     ret(r1, e1), ret(r2, e2), stopped ? "" : " (the process manager does not report the child stopped)",
		     said(got2, st2, "nothing in " EVENT_TEXT), said(got3, st3, "did not end in " EVENT_TEXT),
		     gotD ? ret(rec[1], rec[2]) : "nothing", gotD && rec[1] == 1 && rec[2] == '\n' ? " (the newline)" : "");
	} else {
		fact("3.5", 0, "not run, the child did not stop");
	}
	finish(&c);
	fg();

	c = child("the reader's group", 1, tstpreader);
	r = tcsetpgrp(s, c.pid);
	e = errno;
	release(&c);
	ready = hearTag(c.rfd, 'R', rec, EVENT_MS);
	write(m, &vsusp, 1);
	int gotT = hearTag(c.rfd, 'T', rec, EVENT_MS);
	fact("3.6", r == 0 && ready && gotT,
	     "a child in the foreground group with a handler for SIGTSTP reads the slave. 0x%02x written to the master: %s",
	     vsusp, gotT ? "the handler ran" : "the handler did not run in " EVENT_TEXT);
	finish(&c);
	fg();

	c = child("the reader's group", 1, reader);
	r = tcsetpgrp(s, c.pid);
	e = errno;
	release(&c);
	ready = hearTag(c.rfd, 'R', rec, EVENT_MS);
	write(m, &vintr, 1);
	got = waitkid(&c, 0, &st, EVENT_MS);
	fact("3.7", r == 0 && ready && got == 1 && WIFSIGNALED(st) && WTERMSIG(st) == SIGINT,
	     "a child in the foreground group reads the slave. 0x%02x written to the master: the child %s", vintr,
	     said(got, st, "did not end in " EVENT_TEXT));
	finish(&c);
	fg();
}

/* Step 4: reads and writes from a background group. */
static void step4(void) {
	/* A child writes its record before it ends, so the record is in the
	 * pipe when waitpid reports the child. */
	int st, rec[3];
	struct kid c = child("the reader's group", 1, reader);
	release(&c);
	int got = waitkid(&c, WUNTRACED, &st, EVENT_MS);
	int gotD = hearTag(c.rfd, 'D', rec, 0);
	fact("4.1", got == 1 && WIFSTOPPED(st) && WSTOPSIG(st) == SIGTTIN,
	     "a child in a background group reads the slave: the child %s%s%s",
	     said(got, st, "did not stop or end in " EVENT_TEXT), gotD ? ", its read returned " : "",
	     gotD ? ret(rec[1], rec[2]) : "");
	finish(&c);
	fg();

	struct termios ti, t2;
	tcgetattr(s, &ti);
	t2 = ti;
	t2.c_lflag |= TOSTOP;
	int r = tcsetattr(s, TCSANOW, &t2);
	int e = errno;
	c = child("the writer's group", 1, writer);
	release(&c);
	got = waitkid(&c, WUNTRACED, &st, EVENT_MS);
	int gotW = hearTag(c.rfd, 'W', rec, 0);
	fact("4.2", r == 0 && got == 1 && WIFSTOPPED(st) && WSTOPSIG(st) == SIGTTOU,
	     "TOSTOP set (tcsetattr = %s). A child in a background group writes to the slave: the child %s%s%s", ret(r, e),
	     said(got, st, "did not stop or end in " EVENT_TEXT), gotW ? ", its write returned " : "",
	     gotW ? ret(rec[1], rec[2]) : "");
	finish(&c);
	fg();

	t2.c_lflag &= ~TOSTOP;
	r = tcsetattr(s, TCSANOW, &t2);
	e = errno;
	c = child("the writer's group", 1, writer);
	release(&c);
	got = waitkid(&c, WUNTRACED, &st, EVENT_MS);
	gotW = hearTag(c.rfd, 'W', rec, 0);
	fact("4.3", r == 0 && got == 1 && WIFEXITED(st) && WEXITSTATUS(st) == 0 && gotW && rec[1] == 1,
	     "TOSTOP clear. A child in a background group writes to the slave: the child %s, its write returned %s",
	     said(got, st, "did not end in " EVENT_TEXT), gotW ? ret(rec[1], rec[2]) : "nothing");
	finish(&c);
	tcsetattr(s, TCSANOW, &ti);
	fg();
}

/* Step 5: giving up the controlling terminal. */
static void step5(void) {
	int st, rec[3];
	int o = -2, oe = 0, n = -2, ne = 0, q = -2, qe = 0, p = -2, pe = 0, i = -2, ie = 0;
	struct kid c = child("the leader's group", 0, notty);
	release(&c);
	if (hearTag(c.rfd, 'O', rec, EVENT_MS)) {
		o = rec[1];
		oe = rec[2];
	}
	if (hearTag(c.rfd, 'N', rec, EVENT_MS)) {
		n = rec[1];
		ne = rec[2];
	}
	if (hearTag(c.rfd, 'Q', rec, EVENT_MS)) {
		q = rec[1];
		qe = rec[2];
	}
	if (hearTag(c.rfd, 'P', rec, EVENT_MS)) {
		p = rec[1];
		pe = rec[2];
	}
	if (hearTag(c.rfd, 'I', rec, EVENT_MS)) {
		i = rec[1];
		ie = rec[2];
	}
	int got = waitkid(&c, 0, &st, EVENT_MS);
	fact("5.1", o == 0 && n == -1 && ne == EPERM && q == -1 && qe == EPERM && p == 0 && i == L,
	     "a child in the leader's session, not its leader: open(\"/dev/tty\") = %s, ioctl(tty, TIOCNOTTY) = %s, "
	     "tcsetsid(-1, getpid()) = %s, then open(\"/dev/tty\") = %s, tcgetsid(slave) = %s. The child %s",
	     o == 0 ? "ok" : ret(o, oe), ret(n, ne), ret(q, qe), p == 0 ? "ok" : ret(p, pe),
	     i == L ? "the leader's pid" : ret(i, ie), said(got, st, "did not end in " EVENT_TEXT));
	finish(&c);

	int t = open("/dev/tty", O_RDWR);
	int et = errno;
	pid_t sid = tcgetsid(s);
	int esid = errno;
	fact("5.2", t >= 0 && sid == L, "then in the leader: open(\"/dev/tty\") = %s, tcgetsid(slave) = %s",
	     t >= 0 ? "ok" : ret(-1, et), sid == L ? "the leader's pid" : ret(sid, esid));
	if (t >= 0) {
		errno = 0;
		int r = ioctl(t, TIOCNOTTY, 0);
		int e = errno;
		close(t);
		int t2 = open("/dev/tty", O_RDWR);
		int et2 = errno;
		if (t2 >= 0)
			close(t2);
		errno = 0;
		sid = tcgetsid(s);
		esid = errno;
		fact("5.3", r == 0 && t2 < 0 && et2 == ENXIO,
		     "the leader: ioctl(tty, TIOCNOTTY) = %s, then open(\"/dev/tty\") = %s", ret(r, e), t2 >= 0 ? "ok" : ret(-1, et2));
		fact("5.4", sid == 0 && esid == 0, "then tcgetsid(slave) = %s%s",
		     sid == L ? "the leader's pid" : ret(sid, esid), sid == 0 ? " (errno 0)" : "");
	} else {
		fact("5.3", 0, "not run, the leader cannot open /dev/tty");
	}

	c = child("the child's group", 0, newsession);
	release(&c);
	int ss = -2, sse = 0;
	n = -2;
	ne = 0;
	if (hearTag(c.rfd, 'S', rec, EVENT_MS)) {
		ss = rec[1];
		sse = rec[2];
	}
	if (hearTag(c.rfd, 'N', rec, EVENT_MS)) {
		n = rec[1];
		ne = rec[2];
	}
	printf("5.5 a child: setsid() = %s, it has no terminal. ioctl(slave, TIOCNOTTY) = %s\n", ss == 0 ? "its pid" : ret(ss, sse),
	       ret(n, ne));
	finish(&c);
}

static int session(void) {
	L = getpid();
	/* The leader never stops: its group is orphaned, and it takes the
	 * terminal back from the background. */
	signal(SIGTTOU, SIG_IGN);
	signal(SIGTTIN, SIG_IGN);
	signal(SIGTSTP, SIG_IGN);
	signal(SIGINT, SIG_IGN);
	step1();
	step2();
	step3();
	step4();
	step5();
	return nfail;
}

/* The first process keeps what its watchdog needs: the leader, the pipe
 * on which the leader sends the pid of each new child and minus the pid of
 * each child that is gone, the children that are not gone, and the child
 * of step 6. */
static pid_t lpid;
static int pidr = -1;
static pid_t live[256];
static int nlive;
static pid_t rootkid;

static void track(void) {
	pid_t k;
	while (read(pidr, &k, sizeof k) == (ssize_t)sizeof k) {
		if (k > 0 && nlive < 256)
			live[nlive++] = k;
		for (int i = 0; k < 0 && i < nlive; i++)
			if (live[i] == -k) {
				live[i] = live[--nlive];
				break;
			}
	}
}

static void rootclean(void) {
	unlink("ttyjob.root/ttyjob");
	unlink("ttyjob.root/marker");
	rmdir("ttyjob.root");
}

/* watchdog runs when the program has run WATCHDOG_S seconds. It kills the
 * leader and every child that is not gone, and ends the program. */
static void watchdog(int sig) {
	(void)sig;
	static const char msg[] = "FAIL the program did not finish in " WATCHDOG_TEXT ". Its children were killed\n";
	if (lpid > 0)
		kill(lpid, SIGKILL);
	if (pidr >= 0)
		track();
	for (int i = 0; i < nlive; i++)
		kill(live[i], SIGKILL);
	if (rootkid > 0)
		kill(rootkid, SIGKILL);
	rootclean();
	write(1, msg, sizeof msg - 1);
	_exit(1);
}

/* Step 6: chroot. */
static void inroot(int fd, const char *where) {
	struct stat sb;
	resw = fd;
	int r = stat("/marker", &sb);
	say(where[0] == 'i' ? 'Y' : 'X', r, errno);
	_exit(0);
}

static void step6(const char *self) {
	if (geteuid() != 0) {
		fact("6.1", 0, "not run, chroot needs root");
		return;
	}
	const char *dir = "ttyjob.root";
	char abs[PATH_MAX], cwd[PATH_MAX];
	if (realpath(self, abs) == NULL || getcwd(cwd, sizeof cwd) == NULL) {
		fact("6.1", 0, "realpath or getcwd failed: %s", ename(errno));
		return;
	}
	mkdir(dir, 0755);
	int f = open("ttyjob.root/marker", O_WRONLY | O_CREAT | O_TRUNC, 0644);
	if (f >= 0)
		close(f);
	int linked = link(self, "ttyjob.root/ttyjob") == 0;

	int p[2];
	if (pipe(p) < 0) {
		fact("6.1", 0, "pipe failed: %s", ename(errno));
		rootclean();
		return;
	}
	pid_t pid = fork();
	if (pid == 0) {
		char fdarg[16];
		struct stat sb;
		quiet();
		close(p[0]);
		resw = p[1];
		/* SAY reads errno after the call. */
#define SAY(tag, call) \
	do { \
		int r_ = (call); \
		say(tag, r_, errno); \
	} while (0)
		SAY('C', chroot(dir));
		SAY('M', stat("/marker", &sb));
		SAY('U', stat("/../marker", &sb));
		SAY('W', stat(cwd, &sb));
		SAY('N', open("/dev/null", O_RDWR) < 0 ? -1 : 0);
		SAY('P', stat("/proc/self", &sb));
		chdir("/");
		SAY('D', chdir(".."));
		SAY('E', stat("marker", &sb));
#undef SAY
		snprintf(fdarg, sizeof fdarg, "%d", p[1]);
		execl(abs, abs, "-inroot", fdarg, "outside", (char *)NULL);
		say('O', -1, errno);
		execl("/ttyjob", "/ttyjob", "-inroot", fdarg, "inside", (char *)NULL);
		say('I', -1, errno);
		_exit(0);
	}
	close(p[1]);
	if (pid < 0) {
		fact("6.1", 0, "fork failed: %s", ename(errno));
		close(p[0]);
		rootclean();
		return;
	}
	rootkid = pid;
	/* The records end when the child and the programs it runs have
	 * closed the pipe. */
	int v[128][2];
	memset(v, 0x7f, sizeof v);
	int rec[3];
	long long end = now_ms() + EVENT_MS;
	for (;;) {
		long long left = end - now_ms();
		if (hear(p[0], rec, left > 0 ? (int)left : 0) != 1)
			break;
		if (rec[0] > 0 && rec[0] < 128) {
			v[rec[0]][0] = rec[1];
			v[rec[0]][1] = rec[2];
		}
	}
	struct kid k = {pid, p[0], -1, 0};
	int st;
	int got = waitkid(&k, 0, &st, EVENT_MS);
	finish(&k);
	if (k.reaped)
		rootkid = 0;
#define R(t) (v[t][0] == 0x7f7f7f7f ? "nothing" : ret(v[t][0], v[t][1]))
	fact("6.1", v['C'][0] == 0, "chroot(\"%s\") in a child = %s", dir, R('C'));
	fact("6.2", v['M'][0] == 0 && v['U'][0] == 0 && v['W'][0] == -1 && v['W'][1] == ENOENT,
	     "then in the child: stat(\"/marker\") = %s, stat(\"/../marker\") = %s, stat(the old working directory by its "
	     "absolute path) = %s",
	     R('M'), R('U'), R('W'));
	fact("6.3", v['D'][0] == 0 && v['E'][0] == 0, "chdir(\"/\") then chdir(\"..\") = %s, then stat(\"marker\") = %s", R('D'),
	     R('E'));
	fact("6.4", v['N'][0] == -1 && v['N'][1] == ENOENT && v['P'][0] == -1 && v['P'][1] == ENOENT,
	     "open(\"/dev/null\") = %s, stat(\"/proc/self\") = %s. The new root holds neither", R('N'), R('P'));
	fact("6.5", v['O'][0] == -1 && v['O'][1] == ENOENT && v['X'][0] == 0x7f7f7f7f,
	     "execl(this program by its absolute path outside the new root) = %s%s", v['X'][0] == 0x7f7f7f7f ? R('O') : "ran",
	     v['X'][0] == 0x7f7f7f7f ? "" : ", it is not confined");
	printf("6.6 execl(a link to this program inside the new root, which holds no shared libraries)%s: %s\n",
	       linked ? "" : " (link failed)", v['Y'][0] != 0x7f7f7f7f ? "ran" : R('I'));
	printf("6.7 the child %s\n", said(got, st, "did not end in " EVENT_TEXT));
#undef R
	rootclean();
}

int main(int argc, char **argv) {
	setvbuf(stdout, NULL, _IONBF, 0);
	if (argc == 4 && strcmp(argv[1], "-inroot") == 0)
		inroot(atoi(argv[2]), argv[3]);

	struct sigaction sa;
	memset(&sa, 0, sizeof sa);
	sa.sa_handler = watchdog;
	sigaction(SIGALRM, &sa, NULL);
	alarm(WATCHDOG_S);

	m = posix_openpt(O_RDWR | O_NOCTTY);
	if (m < 0 || grantpt(m) < 0 || unlockpt(m) < 0) {
		printf("pty: %s\n", ename(errno));
		return 1;
	}
	char name[64];
	if (ptsname_r(m, name, sizeof name) != 0) {
		printf("ptsname_r: %s\n", ename(errno));
		return 1;
	}
	s = open(name, O_RDWR | O_NOCTTY);
	if (s < 0) {
		printf("open %s: %s\n", name, ename(errno));
		return 1;
	}
	int t = open("/dev/tty", O_RDWR);
	printf("0.0 pty %s. This process: uid %d, open(\"/dev/tty\") = %s\n", name, (int)geteuid(),
	       t >= 0 ? "ok" : ename(errno));
	if (t >= 0)
		close(t);

	/* The actions this process was started with. A program started from
	 * an ssh session without a terminal has them from sshd, which has them
	 * from the boot script. */
	struct sigaction inh[3];
	sigaction(SIGTSTP, NULL, &inh[0]);
	sigaction(SIGTTIN, NULL, &inh[1]);
	sigaction(SIGTTOU, NULL, &inh[2]);
	printf("0.1 actions inherited at the start: SIGTSTP %s, SIGTTIN %s, SIGTTOU %s\n",
	       inh[0].sa_handler == SIG_IGN ? "ignored" : "default", inh[1].sa_handler == SIG_IGN ? "ignored" : "default",
	       inh[2].sa_handler == SIG_IGN ? "ignored" : "default");

	int pp[2];
	if (pipe(pp) < 0) {
		printf("pipe: %s\n", ename(errno));
		return 1;
	}
	fcntl(pp[0], F_SETFL, O_NONBLOCK);
	pidr = pp[0];
	pid_t lp = fork();
	if (lp == 0) {
		close(pp[0]);
		pidr = -1;
		pidw = pp[1];
		_exit(session());
	}
	close(pp[1]);
	if (lp < 0) {
		printf("fork: %s\n", ename(errno));
		return 1;
	}
	lpid = lp;
	int st;
	pid_t r;
	while ((r = waitpid(lp, &st, 0)) < 0 && errno == EINTR)
		;
	int ew = errno;
	/* Children of the leader that are not gone are killed here. SIGALRM
	 * is blocked while the list changes. */
	sigset_t alrm, old;
	sigemptyset(&alrm);
	sigaddset(&alrm, SIGALRM);
	sigprocmask(SIG_BLOCK, &alrm, &old);
	lpid = 0;
	track();
	for (int i = 0; i < nlive; i++) {
		printf("FAIL child %d of the session leader was still there and was killed\n", (int)live[i]);
		kill(live[i], SIGKILL);
		nfail++;
	}
	nlive = 0;
	pidr = -1;
	close(pp[0]);
	sigprocmask(SIG_SETMASK, &old, NULL);
	if (r != lp) {
		printf("FAIL waitpid(the session leader) = %s\n", ret(-1, ew));
		nfail++;
	} else if (WIFEXITED(st)) {
		nfail += WEXITSTATUS(st);
	} else {
		printf("FAIL the session leader %s\n", desc(st));
		nfail++;
	}

	step6(argv[0]);
	alarm(0);
	printf("facts that do not hold: %d\n", nfail);
	return nfail ? 1 : 0;
}
