/* Fact: QNX has no SA_RESTART. Calls that are messages to a resource
 * manager can fail with EINTR when a signal arrives while the caller
 * waits for the reply. A second thread signals the process with kill,
 * like SIGCHLD from an exiting child, or the calling thread with
 * pthread_kill. It signals as fast as it can for 2 s per operation, and
 * the program counts the EINTR failures. The file and directory are in
 * the current directory, a qnx6 file system under /data on the test
 * target. The tests of Go meet EINTR on that file system.
 *
 * The calls measured first:
 *   - fstat on a file and on a directory, open, openat and lseek, which
 *     are file system calls
 *   - mmap of 64 KB of anonymous memory, and munmap of such a mapping
 *   - mmap with MAP_FIXED over part of a PROT_NONE reservation and back
 *     to PROT_NONE, with each call counted
 *   - posix_madvise(POSIX_MADV_DISCARD_NP) on a touched 64 KB range,
 *     which returns the error number
 *   - mprotect toggling a 64 KB range
 *   - pipe2, a message to the pipe resource manager, and getgroups
 * The Go runtime makes mmap, munmap, posix_madvise and pipe2 calls
 * without retrying on EINTR. So any EINTR here is a failure the port
 * must handle. Failures with another errno are counted too, and printed
 * only when there are any.
 *
 * Then come the socket calls, which are messages to io-sock. They run
 * under the same signal load, process-directed and thread-directed, on
 * loopback:
 *   - socket, bind and listen on a new TCP socket each time
 *   - getsockname, getpeername, and setsockopt and getsockopt of
 *     TCP_NODELAY, on one connected TCP socket
 *   - shutdown(SHUT_WR) of a new connection each time
 *   - socketpair with AF_UNIX
 *   - sendto and recvfrom of an 8-byte datagram on a UDP socket bound to
 *     127.0.0.1 that sends to itself. The socket is non-blocking, like
 *     the sockets of Go. The datagram for recvfrom is sent before the
 *     counted call.
 *   - connect of a blocking and of a non-blocking TCP socket to a
 *     listener. For the non-blocking socket, EINPROGRESS is success. Go
 *     connects that way.
 *   - accept on a non-blocking listener with a pending connection
 * Every call of the measured operation is counted, including retries
 * after EINTR or ECONNABORTED. The calls that prepare it are retried on
 * EINTR and not counted. They make a socket, a connection made the way
 * Go makes it, or a datagram. Failed preparations are printed when there
 * are any. Closed connections are reset (SO_LINGER 0) so that no port is
 * left in TIME_WAIT. */
#include <arpa/inet.h>
#include <errno.h>
#include <fcntl.h>
#include <netinet/in.h>
#include <netinet/tcp.h>
#include <poll.h>
#include <pthread.h>
#include <signal.h>
#include <stdio.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <time.h>
#include <unistd.h>

#define CHUNK	(64 << 10)	/* size of the mappings and ranges used */
#define RW	(PROT_READ | PROT_WRITE)
#define ANON	(MAP_ANON | MAP_PRIVATE)

static volatile int stop, directed;
static pthread_t victim;

static void h(int s) { (void)s; }

static void *killer(void *a) {
	while (!stop) {
		if (directed)
			pthread_kill(victim, SIGUSR1);
		else
			kill(getpid(), SIGUSR1);
	}
	return a;
}

static double now(void) {
	struct timespec t;
	clock_gettime(CLOCK_MONOTONIC, &t);
	return t.tv_sec + t.tv_nsec / 1e9;
}

static const char *errname(int e) {
	switch (e) {
	case EINVAL: return "EINVAL";
	case ENOMEM: return "ENOMEM";
	case EAGAIN: return "EAGAIN";
	case ENOSYS: return "ENOSYS";
	case EACCES: return "EACCES";
	case EPERM: return "EPERM";
	case EFAULT: return "EFAULT";
	case EBADF: return "EBADF";
	case EMFILE: return "EMFILE";
	case ENFILE: return "ENFILE";
	case ENOENT: return "ENOENT";
	case ENOTSUP: return "ENOTSUP";
	case EADDRINUSE: return "EADDRINUSE";
	case EADDRNOTAVAIL: return "EADDRNOTAVAIL";
	case ECONNREFUSED: return "ECONNREFUSED";
	case ECONNRESET: return "ECONNRESET";
	case ECONNABORTED: return "ECONNABORTED";
	case ETIMEDOUT: return "ETIMEDOUT";
	case EINPROGRESS: return "EINPROGRESS";
	case EALREADY: return "EALREADY";
	case EISCONN: return "EISCONN";
	case ENOTCONN: return "ENOTCONN";
	case ENOBUFS: return "ENOBUFS";
	default: return "other errno";
	}
}

/* Counts for the operation being measured. */
static long calls, intr, other;
static int othererr, othermixed;

/* Count one call. failed says whether it failed, and err is its error. */
static void count(int failed, int err) {
	calls++;
	if (!failed)
		return;
	if (err == EINTR) {
		intr++;
		return;
	}
	if (other++ == 0)
		othererr = err;
	else if (err != othererr)
		othermixed = 1;
}

/* Unmap outside the counted calls, retrying only on EINTR. */
static void unmap(void *m) {
	while (munmap(m, CHUNK) != 0 && errno == EINTR)
		;
}

static void touch(char *p) {
	for (int off = 0; off < CHUNK; off += 4096)
		p[off] = 1;
}

/* ---- Socket calls ---- */

/* Run a preparing call, retrying it while it fails with EINTR. */
#define RETRY(r, call) do { (r) = (call); } while ((r) < 0 && errno == EINTR)

static void die(const char *what) {
	fflush(stdout);
	perror(what);
	_exit(1);
}

/* Failed preparations of the operation being measured (dial). */
static long prepfail;
static int preperr;

static int tcpsock(void) {
	int s;
	RETRY(s, socket(AF_INET, SOCK_STREAM, 0));
	if (s < 0)
		die("socket");
	return s;
}

static void loopback(struct sockaddr_in *sin) {
	memset(sin, 0, sizeof *sin);
	sin->sin_len = sizeof *sin;
	sin->sin_family = AF_INET;
	sin->sin_addr.s_addr = htonl(INADDR_LOOPBACK);
}

/* Close a connected socket with a reset, so that it leaves no TIME_WAIT. */
static void closerst(int s) {
	struct linger lg = {1, 0};
	int r;
	RETRY(r, setsockopt(s, SOL_SOCKET, SO_LINGER, &lg, sizeof lg));
	close(s);
}

static void nonblock(int s) {
	int fl, r;
	RETRY(fl, fcntl(s, F_GETFL));
	RETRY(r, fcntl(s, F_SETFL, fl | O_NONBLOCK));
	if (fl < 0 || r < 0)
		die("fcntl");
}

/* Wait until a connect that did not complete immediately has completed.
 * Such a connect returned EINPROGRESS or EINTR. After EINTR the
 * connection goes on, as POSIX says. Returns 0 if it succeeded. */
static int connectwait(int s) {
	struct pollfd p = {s, POLLOUT, 0};
	int r, err;
	socklen_t len = sizeof err;
	RETRY(r, poll(&p, 1, 5000));
	if (r == 0)
		errno = ETIMEDOUT;
	if (r <= 0)
		return -1;
	RETRY(r, getsockopt(s, SOL_SOCKET, SO_ERROR, &err, &len));
	if (r < 0)
		return -1;
	if (err != 0) {
		errno = err;
		return -1;
	}
	return 0;
}

/* Connect a new non-blocking socket to the listener and wait for the
 * connection, as Go does. This is a preparation and is not counted. On
 * failure, the socket is closed and the failure is counted in prepfail.
 * dial then returns -1. */
static int dial(const struct sockaddr_in *lsin) {
	int s = tcpsock();
	nonblock(s);
	if (connect(s, (const struct sockaddr *)lsin, sizeof *lsin) < 0 &&
	    ((errno != EINPROGRESS && errno != EINTR) || connectwait(s) < 0)) {
		if (prepfail++ == 0)
			preperr = errno;
		closerst(s);
		return -1;
	}
	return s;
}

/* Wait until the (non-blocking) listener has a connection to accept. */
static void acceptwait(int l) {
	struct pollfd p = {l, POLLIN, 0};
	int r;
	RETRY(r, poll(&p, 1, 5000));
	if (r == 0)
		errno = ETIMEDOUT;
	if (r <= 0)
		die("poll (listener)");
}

/* Accept a pending connection, as a preparation that is not counted.
 * ECONNABORTED means that its client reset the connection at the head of
 * the queue before it was accepted. A failed connect left it there. It is
 * counted in prepfail, and the next one is taken. */
static int acceptone(int l) {
	for (;;) {
		int a;
		acceptwait(l);
		RETRY(a, accept(l, NULL, NULL));
		if (a >= 0)
			return a;
		if (errno == ECONNABORTED) {
			if (prepfail++ == 0)
				preperr = errno;
		} else if (errno != EAGAIN)
			die("accept (preparation)");
	}
}

/* Accept and close every connection the listener holds. This is not
 * counted. */
static void drain(int l) {
	for (;;) {
		int a = accept(l, NULL, NULL);
		if (a >= 0)
			close(a);
		else if (errno != EINTR && errno != ECONNABORTED)
			return;
	}
}

static void sockets(void) {
	struct sockaddr_in lsin, usin, sin;
	socklen_t len;
	int r, one = 1;

	/* A listener, one connection, and a UDP socket bound to 127.0.0.1. */
	int l = tcpsock();
	loopback(&lsin);
	RETRY(r, bind(l, (struct sockaddr *)&lsin, sizeof lsin));
	if (r < 0)
		die("bind (listener)");
	RETRY(r, listen(l, 128));
	if (r < 0)
		die("listen (listener)");
	len = sizeof lsin;
	RETRY(r, getsockname(l, (struct sockaddr *)&lsin, &len));
	if (r < 0)
		die("getsockname (listener)");
	nonblock(l);
	int c = dial(&lsin);
	if (c < 0)
		die("connect (preparation)");
	int ca = acceptone(l);
	int u;
	RETRY(u, socket(AF_INET, SOCK_DGRAM, 0));
	if (u < 0)
		die("socket (udp)");
	loopback(&usin);
	RETRY(r, bind(u, (struct sockaddr *)&usin, sizeof usin));
	if (r < 0)
		die("bind (udp)");
	len = sizeof usin;
	RETRY(r, getsockname(u, (struct sockaddr *)&usin, &len));
	if (r < 0)
		die("getsockname (udp)");
	nonblock(u);
	char dgram[8] = "datagram", rbuf[64];

	const char *ops[] = {"socket", "bind", "listen", "getsockname", "getpeername", "setsockopt",
		"getsockopt", "shutdown", "socketpair", "sendto(udp)", "recvfrom(udp)", "connect",
		"connect(nb)", "accept"};
	const int nops = sizeof ops / sizeof ops[0];
	for (directed = 0; directed < 2; directed++) {
		printf("socket calls on loopback (io-sock), signals sent with %s:\n",
			directed ? "pthread_kill(main thread)" : "kill(getpid())");
		for (int op = 0; op < nops; op++) {
			calls = intr = other = prepfail = 0;
			othererr = othermixed = 0;
			for (double t0 = now(); now() - t0 < 2;) {
				int s, a, v, sv[2];
				ssize_t n;
				switch (op) {
				case 0:
					s = socket(AF_INET, SOCK_STREAM, 0);
					count(s < 0, errno);
					if (s >= 0)
						close(s);
					break;
				case 1:
					s = tcpsock();
					loopback(&sin);
					r = bind(s, (struct sockaddr *)&sin, sizeof sin);
					count(r < 0, errno);
					close(s);
					break;
				case 2:
					s = tcpsock();
					loopback(&sin);
					RETRY(r, bind(s, (struct sockaddr *)&sin, sizeof sin));
					if (r < 0)
						die("bind (preparation)");
					r = listen(s, 8);
					count(r < 0, errno);
					close(s);
					break;
				case 3:
					len = sizeof sin;
					r = getsockname(c, (struct sockaddr *)&sin, &len);
					count(r < 0, errno);
					break;
				case 4:
					len = sizeof sin;
					r = getpeername(c, (struct sockaddr *)&sin, &len);
					count(r < 0, errno);
					break;
				case 5:
					one = !one;
					r = setsockopt(c, IPPROTO_TCP, TCP_NODELAY, &one, sizeof one);
					count(r < 0, errno);
					break;
				case 6:
					len = sizeof v;
					r = getsockopt(c, IPPROTO_TCP, TCP_NODELAY, &v, &len);
					count(r < 0, errno);
					break;
				case 7:
					if ((s = dial(&lsin)) < 0)
						break;
					a = acceptone(l);
					r = shutdown(s, SHUT_WR);
					count(r < 0, errno);
					closerst(s);
					close(a);
					break;
				case 8:
					r = socketpair(AF_UNIX, SOCK_STREAM, 0, sv);
					count(r < 0, errno);
					if (r == 0) {
						close(sv[0]);
						close(sv[1]);
					}
					break;
				case 9:
					n = sendto(u, dgram, sizeof dgram, 0, (struct sockaddr *)&usin, sizeof usin);
					count(n < 0, errno);
					/* Drain (not counted). */
					do
						n = recvfrom(u, rbuf, sizeof rbuf, 0, NULL, NULL);
					while (n >= 0 || errno == EINTR);
					break;
				case 10:
					RETRY(n, sendto(u, dgram, sizeof dgram, 0, (struct sockaddr *)&usin, sizeof usin));
					if (n < 0)
						die("sendto (preparation)");
					len = sizeof sin;
					n = recvfrom(u, rbuf, sizeof rbuf, 0, (struct sockaddr *)&sin, &len);
					count(n < 0, errno);
					break;
				case 11:
					/* A blocking connect. */
					s = tcpsock();
					r = connect(s, (struct sockaddr *)&lsin, sizeof lsin);
					count(r < 0, errno);
					if (r == 0 || (errno == EINTR && connectwait(s) == 0)) {
						a = acceptone(l);
						closerst(s);
						close(a);
					} else {
						closerst(s);
						drain(l);
					}
					break;
				case 12:
					/* A non-blocking connect, as Go makes it.
					 * EINPROGRESS is its success. */
					s = tcpsock();
					nonblock(s);
					r = connect(s, (struct sockaddr *)&lsin, sizeof lsin);
					count(r < 0 && errno != EINPROGRESS, errno);
					if ((r == 0 || ((errno == EINPROGRESS || errno == EINTR) &&
						connectwait(s) == 0))) {
						a = acceptone(l);
						closerst(s);
						close(a);
					} else {
						closerst(s);
						drain(l);
					}
					break;
				default:
					/* An accept that fails with ECONNABORTED
					 * dequeued a connection that a failed
					 * preparation reset. This one is still
					 * there. */
					if ((s = dial(&lsin)) < 0)
						break;
					acceptwait(l);
					do {
						a = accept(l, NULL, NULL);
						count(a < 0, errno);
					} while (a < 0 && (errno == EINTR || errno == ECONNABORTED));
					if (a < 0 && errno == EAGAIN)
						a = acceptone(l);
					closerst(s);
					if (a >= 0)
						close(a);
					break;
				}
			}
			printf("  %-13s %8ld calls, %6ld failed with EINTR", ops[op], calls, intr);
			if (other)
				printf(", %ld other errors (%s%s)", other, errname(othererr),
					othermixed ? " and others" : "");
			if (prepfail)
				printf(", %ld failed preparations (%s first)", prepfail, errname(preperr));
			printf("\n");
		}
	}
	closerst(c);
	close(ca);
	close(u);
	close(l);
}

int main(void) {
#ifdef SA_RESTART
	printf("SA_RESTART is defined (%#x)\n", SA_RESTART);
#else
	printf("SA_RESTART is not defined in <signal.h>\n");
#endif
	struct sigaction sa;
	memset(&sa, 0, sizeof sa);
	sa.sa_handler = h;
	sigaction(SIGUSR1, &sa, NULL);

	/* Only the main thread may take the signal. */
	sigset_t usr1;
	sigemptyset(&usr1);
	sigaddset(&usr1, SIGUSR1);
	pthread_sigmask(SIG_BLOCK, &usr1, NULL);
	victim = pthread_self();
	pthread_t k;
	pthread_create(&k, NULL, killer, NULL);
	pthread_sigmask(SIG_UNBLOCK, &usr1, NULL);

	mkdir("eintr.d", 0755);
	int fd = open("eintr.f", O_CREAT | O_RDWR, 0644);
	write(fd, "data", 4);
	int dfd = open("eintr.d", O_RDONLY | O_DIRECTORY);

	/* Memory for the memory calls, set up before the signals matter. */
	char *res = mmap(NULL, 16 * CHUNK, PROT_NONE, ANON, -1, 0);
	char *prot = mmap(NULL, CHUNK, RW, ANON, -1, 0);
	char *disc = mmap(NULL, CHUNK, RW, ANON, -1, 0);
	if (fd < 0 || dfd < 0 || res == MAP_FAILED || prot == MAP_FAILED || disc == MAP_FAILED) {
		perror("setup");
		return 1;
	}
	char *fixed = res + 4 * CHUNK;
	void *pending = NULL;	/* mapping the munmap test still has to unmap */
	int protnone = 0;

	const char *ops[] = {"fstat(file)", "fstat(dir)", "open(file)", "openat(dir)", "lseek(file)",
		"mmap(anon)", "munmap", "mmap(fixed)", "posix_madvise", "mprotect", "pipe2", "getgroups"};
	const int nops = sizeof ops / sizeof ops[0];
	for (directed = 0; directed < 2; directed++) {
		printf("signals sent with %s:\n", directed ? "pthread_kill(main thread)" : "kill(getpid())");
		for (int op = 0; op < nops; op++) {
			calls = intr = other = 0;
			othererr = othermixed = 0;
			for (double t0 = now(); now() - t0 < 2;) {
				struct stat st;
				int r, fds[2];
				void *m;
				switch (op) {
				case 0: r = fstat(fd, &st); count(r < 0, errno); break;
				case 1: r = fstat(dfd, &st); count(r < 0, errno); break;
				case 2: r = open("eintr.f", O_RDONLY); count(r < 0, errno); if (r >= 0) close(r); break;
				case 3: r = openat(dfd, ".", O_RDONLY | O_DIRECTORY); count(r < 0, errno); if (r >= 0) close(r); break;
				case 4: r = lseek(fd, 0, SEEK_SET); count(r < 0, errno); break;
				case 5:
					m = mmap(NULL, CHUNK, RW, ANON, -1, 0);
					count(m == MAP_FAILED, errno);
					if (m != MAP_FAILED)
						unmap(m);
					break;
				case 6:
					/* The mapping is made outside the counted call. A
					 * failed munmap is retried on the next iteration. */
					while (pending == NULL)
						if ((m = mmap(NULL, CHUNK, RW, ANON, -1, 0)) != MAP_FAILED)
							pending = m;
					r = munmap(pending, CHUNK);
					count(r != 0, errno);
					if (r == 0)
						pending = NULL;
					break;
				case 7:
					m = mmap(fixed, CHUNK, RW, ANON | MAP_FIXED, -1, 0);
					count(m == MAP_FAILED, errno);
					do {
						m = mmap(fixed, CHUNK, PROT_NONE, ANON | MAP_FIXED, -1, 0);
						count(m == MAP_FAILED, errno);
					} while (m == MAP_FAILED && errno == EINTR);
					break;
				case 8:
					touch(disc);
					r = posix_madvise(disc, CHUNK, POSIX_MADV_DISCARD_NP);
					count(r != 0, r);
					break;
				case 9:
					r = mprotect(prot, CHUNK, protnone ? RW : PROT_NONE);
					count(r != 0, errno);
					if (r == 0)
						protnone = !protnone;
					break;
				case 10:
					r = pipe2(fds, O_CLOEXEC);
					count(r != 0, errno);
					if (r == 0) {
						close(fds[0]);
						close(fds[1]);
					}
					break;
				default: r = getgroups(0, NULL); count(r < 0, errno); break;
				}
			}
			printf("  %-13s %8ld calls, %6ld failed with EINTR", ops[op], calls, intr);
			if (other)
				printf(", %ld other errors (%s%s)", other, errname(othererr),
					othermixed ? " and others" : "");
			printf("\n");
		}
	}
	sockets();
	stop = 1;
	pthread_join(k, NULL);
	if (pending != NULL)
		unmap(pending);
	munmap(res, 16 * CHUNK);
	munmap(prot, CHUNK);
	munmap(disc, CHUNK);
	close(dfd);
	close(fd);
	unlink("eintr.f");
	rmdir("eintr.d");
	return 0;
}
