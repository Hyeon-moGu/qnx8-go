/* Facts about the behaviour of the socket API that makes the port adapt
 * some net and syscall tests of Go. libsocket provides the API and io-sock
 * serves it. Socket files are created in the current directory and
 * removed again.
 *  1. Unix datagram sockets:
 *       - the default SO_RCVBUF and SO_SNDBUF
 *       - whether a small datagram fits a receive buffer of 1, 2, 4 or 8 KB
 *       - the largest datagram the default buffers take
 *  2. whether recvmsg(MSG_CMSG_CLOEXEC) sets FD_CLOEXEC on descriptors
 *     received with SCM_RIGHTS. The net package of Go passes the flag
 *     where it exists, so that child processes do not inherit received
 *     descriptors.
 *  3. which path getsockname returns for a Unix socket bound through a
 *     symbolic link.
 *  4. whether SOCK_CLOEXEC and SOCK_NONBLOCK work on socket() and
 *     accept4(). The socket and accept paths of Go use them.
 *  5. the listen backlog limit kern.ipc.somaxconn. Go reads it for its
 *     listen backlog. */
#include <errno.h>
#include <fcntl.h>
#include <netinet/in.h>
#include <arpa/inet.h>
#include <stddef.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/sysctl.h>
#include <sys/time.h>
#include <sys/un.h>
#include <time.h>
#include <unistd.h>

#define E(x) {x, #x}
static const struct {
	int e;
	const char *name;
} errs[] = {E(EPERM), E(ENOENT), E(EBADF), E(EAGAIN), E(ENOMEM), E(EACCES), E(EFAULT), E(EEXIST),
	    E(ENOTDIR), E(EINVAL), E(EMFILE), E(ENOTSUP), E(ENAMETOOLONG), E(ENOSYS), E(EOPNOTSUPP),
	    E(ENOTSOCK), E(EMSGSIZE), E(ENOPROTOOPT), E(EPROTONOSUPPORT), E(EADDRINUSE), E(ENOBUFS),
	    E(ENOTCONN), E(ECONNREFUSED), E(ETIMEDOUT)};

static const char *ename(int e) {
	static char buf[32];
	for (size_t i = 0; i < sizeof errs / sizeof errs[0]; i++)
		if (errs[i].e == e)
			return errs[i].name;
	snprintf(buf, sizeof buf, "errno %d", e);
	return buf;
}

static const char *res(long r) {
	static char buf[4][96];
	static int k;
	k = (k + 1) % 4;
	if (r >= 0)
		return "ok";
	snprintf(buf[k], sizeof buf[k], "failed, %s (%s)", ename(errno), strerror(errno));
	return buf[k];
}

static double now(void) {
	struct timespec t;
	clock_gettime(CLOCK_MONOTONIC, &t);
	return t.tv_sec + t.tv_nsec / 1e9;
}

static socklen_t unaddr(struct sockaddr_un *a, const char *path) {
	memset(a, 0, sizeof *a);
	a->sun_family = AF_UNIX;
	strncpy(a->sun_path, path, sizeof a->sun_path - 1);
	socklen_t len = offsetof(struct sockaddr_un, sun_path) + strlen(a->sun_path) + 1;
	a->sun_len = len;
	return len;
}

static int getint(int s, int opt) {
	int v = -1;
	socklen_t l = sizeof v;
	if (getsockopt(s, SOL_SOCKET, opt, &v, &l) < 0)
		return -1;
	return v;
}

static void drain(int s) {
	static char buf[300 << 10];
	while (recv(s, buf, sizeof buf, MSG_DONTWAIT) >= 0)
		;
}

/* The receiver and sender of part 1. The sender gives up after 2 s. */
static int dgpair(const char *path, struct sockaddr_un *ra, socklen_t *rl, int *ss) {
	unlink(path);
	int rs = socket(AF_UNIX, SOCK_DGRAM, 0);
	*rl = unaddr(ra, path);
	if (rs < 0 || bind(rs, (struct sockaddr *)ra, *rl) < 0) {
		printf("1. Unix datagram receiver at \"%s\": %s\n", path, res(-1));
		return -1;
	}
	*ss = socket(AF_UNIX, SOCK_DGRAM, 0);
	struct timeval tv = {2, 0};
	setsockopt(*ss, SOL_SOCKET, SO_SNDTIMEO, &tv, sizeof tv);
	return rs;
}

static void dgram(void) {
	struct sockaddr_un ra;
	socklen_t rl;
	int ss, rs = dgpair("sockfacts.r", &ra, &rl, &ss);
	if (rs < 0)
		return;
	printf("1. Unix datagram defaults: receiver SO_RCVBUF %d bytes, SO_SNDBUF %d bytes; sender SO_RCVBUF %d bytes, SO_SNDBUF %d bytes\n",
	       getint(rs, SO_RCVBUF), getint(rs, SO_SNDBUF), getint(ss, SO_RCVBUF), getint(ss, SO_SNDBUF));
	int sizes[] = {1024, 2048, 4096, 8192};
	for (int i = 0; i < 4; i++) {
		int v = sizes[i];
		int r = setsockopt(rs, SOL_SOCKET, SO_RCVBUF, &v, sizeof v);
		const char *sr = res(r);
		double t0 = now();
		long n = sendto(ss, "hello, world\n", 13, 0, (struct sockaddr *)&ra, rl);
		double el = now() - t0;
		printf("1. receiver setsockopt(SO_RCVBUF, %d) %s, reads back %d; sendto of a 13-byte datagram: %s%s\n",
		       sizes[i], sr, getint(rs, SO_RCVBUF), n == 13 ? "ok" : res(n),
		       el > 0.1 ? " (after waiting for the 2 s SO_SNDTIMEO)" : "");
		drain(rs);
	}
	close(rs);
	close(ss);
	unlink("sockfacts.r");

	rs = dgpair("sockfacts.r", &ra, &rl, &ss);
	if (rs < 0)
		return;
	static char big[(256 << 10) + 1];
	memset(big, 'x', sizeof big);
	long lo = 0, hi = 256 << 10;
	int e = 0;
	while (lo < hi) {
		long mid = (lo + hi + 1) / 2;
		if (sendto(ss, big, mid, 0, (struct sockaddr *)&ra, rl) == mid) {
			lo = mid;
		} else {
			e = errno;
			hi = mid - 1;
		}
		drain(rs);
	}
	if (lo == 256 << 10)
		printf("1. largest Unix datagram sendto accepts with the default buffers: at least %ld bytes (search stopped there)\n", lo);
	else {
		long n = sendto(ss, big, lo + 1, 0, (struct sockaddr *)&ra, rl);
		e = n < 0 ? errno : 0;
		drain(rs);
		printf("1. largest Unix datagram sendto accepts with the default buffers: %ld bytes; %ld bytes %s%s%s\n",
		       lo, lo + 1, e ? "fail with " : "succeed", e ? ename(e) : "", e ? "" : " on retry");
	}
	close(rs);
	close(ss);
	unlink("sockfacts.r");

	const char *names[] = {"net.local.dgram.maxdgram", "net.local.dgram.recvspace"};
	for (int i = 0; i < 2; i++) {
		union {
			unsigned long l;
			unsigned u;
		} v = {0};
		size_t len = sizeof v;
		int r = sysctlbyname(names[i], &v, &len, NULL, 0);
		if (r < 0)
			printf("1. sysctlbyname(\"%s\"): %s\n", names[i], res(r));
		else
			printf("1. sysctlbyname(\"%s\"): %lu (%zu bytes)\n", names[i],
			       len == sizeof v.u ? (unsigned long)v.u : v.l, len);
	}
}

/* Pass a descriptor over a stream socketpair and receive it with flags. */
static void passfd(int flags, const char *what) {
	int sv[2];
	if (socketpair(AF_UNIX, SOCK_STREAM, 0, sv) < 0) {
		printf("2. socketpair(AF_UNIX, SOCK_STREAM): %s\n", res(-1));
		return;
	}
	int fd = open("/dev/null", O_RDONLY);
	char c = 'x';
	struct iovec iov;
	iov.iov_base = &c;
	iov.iov_len = 1;
	union {
		struct cmsghdr h;
		char buf[CMSG_SPACE(sizeof(int))];
	} u, u2;
	memset(&u, 0, sizeof u);
	struct msghdr m;
	memset(&m, 0, sizeof m);
	m.msg_iov = &iov;
	m.msg_iovlen = 1;
	m.msg_control = u.buf;
	m.msg_controllen = sizeof u.buf;
	struct cmsghdr *h = CMSG_FIRSTHDR(&m);
	h->cmsg_level = SOL_SOCKET;
	h->cmsg_type = SCM_RIGHTS;
	h->cmsg_len = CMSG_LEN(sizeof(int));
	memcpy(CMSG_DATA(h), &fd, sizeof fd);
	long r = sendmsg(sv[0], &m, 0);
	if (r < 0) {
		printf("2. sendmsg with SCM_RIGHTS: %s\n", res(r));
		goto out;
	}
	memset(&u2, 0, sizeof u2);
	memset(&m, 0, sizeof m);
	m.msg_iov = &iov;
	m.msg_iovlen = 1;
	m.msg_control = u2.buf;
	m.msg_controllen = sizeof u2.buf;
	r = recvmsg(sv[1], &m, flags);
	h = CMSG_FIRSTHDR(&m);
	if (r < 0 || !h || h->cmsg_type != SCM_RIGHTS) {
		printf("2. recvmsg(%s): %s, %s\n", what, res(r), h ? "control message is not SCM_RIGHTS" : "no control message");
		goto out;
	}
	int nfd;
	memcpy(&nfd, CMSG_DATA(h), sizeof nfd);
	int fl = fcntl(nfd, F_GETFD);
	printf("2. descriptor (FD_CLOEXEC clear) sent with SCM_RIGHTS, received with recvmsg(%s): fcntl(F_GETFD) %d, FD_CLOEXEC %s\n",
	       what, fl, fl < 0 ? "unknown" : fl & FD_CLOEXEC ? "set" : "not set");
	close(nfd);
out:
	close(fd);
	close(sv[0]);
	close(sv[1]);
}

static void cmsgcloexec(void) {
#ifdef MSG_CMSG_CLOEXEC
	printf("2. MSG_CMSG_CLOEXEC is defined in <sys/socket.h> as %#x\n", MSG_CMSG_CLOEXEC);
	passfd(MSG_CMSG_CLOEXEC, "MSG_CMSG_CLOEXEC");
#else
	printf("2. MSG_CMSG_CLOEXEC is not defined in <sys/socket.h>\n");
#endif
	passfd(0, "flags 0");
}

static void linkname(void) {
	char cwd[1024];
	if (!getcwd(cwd, sizeof cwd))
		cwd[0] = 0;
	mkdir("real", 0755);
	symlink("real", "link");
	struct sockaddr_un a, got;
	socklen_t l = unaddr(&a, "link/s");
	int s = socket(AF_UNIX, SOCK_STREAM, 0);
	int r = bind(s, (struct sockaddr *)&a, l);
	printf("3. bind(\"link/s\") with link -> real (a directory): %s\n", res(r));
	if (r == 0) {
		memset(&got, 0, sizeof got);
		socklen_t gl = sizeof got;
		r = getsockname(s, (struct sockaddr *)&got, &gl);
		if (r < 0) {
			printf("3. getsockname: %s\n", res(r));
		} else {
			size_t max = gl > offsetof(struct sockaddr_un, sun_path) ? gl - offsetof(struct sockaddr_un, sun_path) : 0;
			if (max > sizeof got.sun_path)
				max = sizeof got.sun_path;
			int n = (int)strnlen(got.sun_path, max);
			char rel[1100], abs_real[1100], abs_link[1100];
			snprintf(rel, sizeof rel, "%.*s", n, got.sun_path);
			snprintf(abs_real, sizeof abs_real, "%s/real/s", cwd);
			snprintf(abs_link, sizeof abs_link, "%s/link/s", cwd);
			const char *kind = strcmp(rel, "link/s") == 0 ? "the path given to bind" :
			                   strcmp(rel, "real/s") == 0 ? "relative, symbolic link resolved" :
			                   strcmp(rel, abs_real) == 0 ? "the current directory + \"/real/s\": absolute, symbolic link resolved" :
			                   strcmp(rel, abs_link) == 0 ? "the current directory + \"/link/s\": absolute, symbolic link kept" :
			                   "none of link/s, real/s, <cwd>/real/s, <cwd>/link/s";
			printf("3. getsockname: returned length %u, sun_len %u, sun_family %u, sun_path \"%s\" (%d characters; %s)\n",
			       (unsigned)gl, (unsigned)got.sun_len, (unsigned)got.sun_family, rel, n, kind);
		}
		struct stat st;
		printf("3. after the bind, real/s %s\n", lstat("real/s", &st) < 0 ? "does not exist" : S_ISSOCK(st.st_mode) ? "is a socket" : "exists but is not a socket");
	}
	close(s);
	unlink("real/s");
	unlink("link");
	rmdir("real");
}

static void flags(int fd, char *buf, size_t n) {
	int fd_fl = fcntl(fd, F_GETFD), fl = fcntl(fd, F_GETFL);
	snprintf(buf, n, "FD_CLOEXEC %s, O_NONBLOCK %s", fd_fl < 0 ? "unknown" : fd_fl & FD_CLOEXEC ? "set" : "not set",
	         fl < 0 ? "unknown" : fl & O_NONBLOCK ? "set" : "not set");
}

static void sockflags(void) {
	int t[] = {0, SOCK_CLOEXEC, SOCK_NONBLOCK, SOCK_CLOEXEC | SOCK_NONBLOCK};
	const char *tn[] = {"no flags", "SOCK_CLOEXEC", "SOCK_NONBLOCK", "SOCK_CLOEXEC|SOCK_NONBLOCK"};
	char buf[96];
	for (int i = 0; i < 4; i++) {
		int s = socket(AF_INET, SOCK_STREAM | t[i], 0);
		if (s < 0) {
			printf("4. socket(AF_INET, SOCK_STREAM with %s): %s\n", tn[i], res(-1));
			continue;
		}
		flags(s, buf, sizeof buf);
		printf("4. socket(AF_INET, SOCK_STREAM with %s): %s\n", tn[i], buf);
		close(s);
	}
	int l = socket(AF_INET, SOCK_STREAM, 0);
	struct sockaddr_in a;
	memset(&a, 0, sizeof a);
	a.sin_len = sizeof a;
	a.sin_family = AF_INET;
	a.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
	socklen_t al = sizeof a;
	if (l < 0 || bind(l, (struct sockaddr *)&a, sizeof a) < 0 || listen(l, 8) < 0 ||
	    getsockname(l, (struct sockaddr *)&a, &al) < 0) {
		printf("4. TCP listener on 127.0.0.1 with an ephemeral port: %s\n", res(-1));
		if (l >= 0)
			close(l);
		return;
	}
	flags(l, buf, sizeof buf);
	printf("4. listener on 127.0.0.1, ephemeral port, created without flags: %s\n", buf);
	for (int i = 0; i < 4; i++) {
		int c = socket(AF_INET, SOCK_STREAM, 0);
		if (connect(c, (struct sockaddr *)&a, sizeof a) < 0) {
			printf("4. connect to the listener: %s\n", res(-1));
			close(c);
			continue;
		}
		int s = accept4(l, NULL, NULL, t[i]);
		if (s < 0) {
			printf("4. accept4(listener, %s): %s\n", i ? tn[i] : "0", res(-1));
		} else {
			flags(s, buf, sizeof buf);
			printf("4. accept4(listener, %s): %s\n", i ? tn[i] : "0", buf);
			close(s);
		}
		close(c);
	}
	close(l);
}

static void somaxconn(void) {
	const char *names[] = {"kern.ipc.somaxconn", "kern.ipc.soacceptqueue"};
	for (int i = 0; i < 2; i++) {
		int v = -1;
		size_t len = sizeof v;
		int r = sysctlbyname(names[i], &v, &len, NULL, 0);
		if (r < 0)
			printf("5. sysctlbyname(\"%s\"): %s\n", names[i], res(r));
		else
			printf("5. sysctlbyname(\"%s\"): %d (%zu bytes)\n", names[i], v, len);
	}
}

int main(void) {
	dgram();
	cmsgcloexec();
	linkname();
	sockflags();
	somaxconn();
	return 0;
}
