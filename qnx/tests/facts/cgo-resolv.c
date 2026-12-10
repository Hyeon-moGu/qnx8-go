/* Facts about the stub resolver in libsocket.so.4, that is res_ninit and
 * res_nsearch. The cgo resolver of net calls it (cgo_unix_cgo_resn.go).
 *  - res_ninit on a zeroed struct __res_state returns 0 and sets
 *    RES_INIT, but it leaves errno at ESRCH when no local domain is
 *    configured. No local domain means that neither LOCALDOMAIN nor the
 *    _CS_DOMAIN configuration string is set. With LOCALDOMAIN set, errno
 *    stays 0. So only its result tells whether it failed.
 *  - It reads /etc/resolv.conf at every res_ninit. It honours the
 *    environment variables RES_OPTIONS and LOCALDOMAIN, per process.
 *    RES_OPTIONS sets ndots, timeout and attempts.
 *  - In a process whose root was changed with chroot, it reads the
 *    resolv.conf under the new root. With no such file, its first name
 *    server is 127.0.0.1 port 53. nscount is then 2, and the second entry
 *    is not an IPv4 address.
 *  - socket() under a changed root fails with EAFNOSUPPORT. It opens
 *    /dev/socket/FAMILY, which the new root does not have. A path manager
 *    link from NEWROOT/dev/socket to /dev/socket, as ln -sP makes, gives
 *    the process its sockets again. res_nsearch then reaches a server
 *    named in the resolv.conf of the new root. So a process can use a
 *    separate DNS server without a change to the system's configuration.
 * The chroot parts need root. Without root, they are reported as not run.
 * The program exits 1 when an observation differs from these facts. */
#include <arpa/inet.h>
#include <arpa/nameser.h>
#include <errno.h>
#include <limits.h>
#include <netdb.h>
#include <netinet/in.h>
#include <resolv.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/pathmgr.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/types.h>
#include <sys/wait.h>
#include <unistd.h>

static int bad;

static void fail(const char *what) {
	printf("  FACT DIFFERS: %s\n", what);
	bad = 1;
}

/* init runs res_ninit on a zeroed state, prints what it found and returns
 * the state. The caller frees it with res_nclose and free. */
static struct __res_state *init(const char *what, int *ret, int *err) {
	struct __res_state *st = calloc(1, sizeof *st);
	int i;
	errno = 0;
	*ret = res_ninit(st);
	*err = errno;
	printf("%s: res_ninit = %d, errno %d (%s), RES_INIT %d, nscount %d, retrans %d, retry %d, ndots %d\n",
	    what, *ret, *err, *err ? strerror(*err) : "none", (st->options & RES_INIT) != 0,
	    st->nscount, st->retrans, st->retry, st->ndots);
	for (i = 0; i < st->nscount && i < MAXNS; i++)
		printf("  nsaddr_list[%d]: family %d, %s port %d\n", i, st->nsaddr_list[i].sin_family,
		    inet_ntoa(st->nsaddr_list[i].sin_addr), ntohs(st->nsaddr_list[i].sin_port));
	for (i = 0; i < MAXDNSRCH && st->dnsrch[i] != NULL; i++)
		printf("  dnsrch[%d]: \"%s\"\n", i, st->dnsrch[i]);
	return st;
}

static void done(struct __res_state *st) {
	res_nclose(st);
	free(st);
}

/* serve runs a DNS server on socket s, bound to 127.0.0.1:53, in a child
 * process. It answers one query with the address 192.0.2.1. The query
 * must have one question and nothing else. */
static pid_t serve(int s) {
	pid_t p = fork();
	if (p == 0) {
		static const unsigned char a[] = {0xc0, 12, 0, T_A, 0, C_IN, 0, 0, 0, 60, 0, 4, 192, 0, 2, 1};
		unsigned char buf[512];
		struct sockaddr_in from;
		socklen_t fl = sizeof from;
		ssize_t n = recvfrom(s, buf, sizeof buf - sizeof a, 0, (struct sockaddr *)&from, &fl);
		if (n < 12)
			_exit(1);
		buf[2] |= 0x80; /* QR */
		buf[3] = 0x80;  /* RA, NOERROR */
		buf[6] = 0;     /* one answer */
		buf[7] = 1;
		memset(buf + 8, 0, 4);
		memcpy(buf + n, a, sizeof a);
		sendto(s, buf, n + sizeof a, 0, (struct sockaddr *)&from, fl);
		_exit(0);
	}
	return p;
}

static void chrootcheck(void) {
	char tmpl[] = "./cgo-resolv.XXXXXX", root[PATH_MAX], path[PATH_MAX + 64];
	int r, e, s, status;
	struct __res_state *st;
	struct sockaddr_in sin;
	pid_t p, srv;
	FILE *f;

	if (geteuid() != 0) {
		printf("not run: chroot facts: need root\n");
		return;
	}
	if (mkdtemp(tmpl) == NULL || realpath(tmpl, root) == NULL) {
		perror("mkdtemp");
		bad = 1;
		return;
	}

	/* No resolv.conf under the new root. */
	fflush(stdout);
	p = fork();
	if (p == 0) {
		if (chroot(root) != 0 || chdir("/") != 0) {
			perror("chroot");
			_exit(2);
		}
		st = init("chroot, no /etc/resolv.conf", &r, &e);
		if (r != 0 || st->nscount < 1 || st->nsaddr_list[0].sin_family != AF_INET ||
		    st->nsaddr_list[0].sin_addr.s_addr != htonl(INADDR_LOOPBACK) || ntohs(st->nsaddr_list[0].sin_port) != 53)
			fail("without a resolv.conf, the first name server is 127.0.0.1 port 53");
		errno = 0;
		s = socket(AF_INET, SOCK_DGRAM, 0);
		printf("chroot, no dev/socket: socket(AF_INET) = %d, errno %d (%s)\n", s, errno, strerror(errno));
		if (s >= 0 || errno != EAFNOSUPPORT)
			fail("socket() under a new root without dev/socket fails with EAFNOSUPPORT");
		done(st);
		fflush(stdout);
		_exit(bad);
	}
	waitpid(p, &status, 0);
	if (!WIFEXITED(status) || WEXITSTATUS(status) != 0)
		bad = 1;

	/* A resolv.conf naming a server on 127.0.0.1, and the socket link. */
	snprintf(path, sizeof path, "%s/etc", root);
	mkdir(path, 0755);
	snprintf(path, sizeof path, "%s/etc/resolv.conf", root);
	f = fopen(path, "w");
	fprintf(f, "nameserver 127.0.0.1\nsearch a.test\noptions ndots:2 timeout:2 attempts:1\n");
	fclose(f);
	snprintf(path, sizeof path, "%s/dev/socket", root);
	if (pathmgr_symlink("/dev/socket", path) != 0) {
		perror("pathmgr_symlink");
		bad = 1;
		goto out;
	}
	s = socket(AF_INET, SOCK_DGRAM, 0);
	memset(&sin, 0, sizeof sin);
	sin.sin_len = sizeof sin;
	sin.sin_family = AF_INET;
	sin.sin_port = htons(53);
	sin.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
	if (s < 0 || bind(s, (struct sockaddr *)&sin, sizeof sin) != 0) {
		printf("not run: res_nsearch under the new root: cannot bind 127.0.0.1:53: %s\n", strerror(errno));
		srv = -1;
	} else
		srv = serve(s);

	fflush(stdout);
	p = fork();
	if (p == 0) {
		unsigned char ans[512];
		if (chroot(root) != 0 || chdir("/") != 0) {
			perror("chroot");
			_exit(2);
		}
		st = init("chroot, own /etc/resolv.conf and dev/socket link", &r, &e);
		if (r != 0 || st->nscount != 1 || st->nsaddr_list[0].sin_addr.s_addr != htonl(INADDR_LOOPBACK) ||
		    st->ndots != 2 || st->dnsrch[0] == NULL || strcmp(st->dnsrch[0], "a.test") != 0)
			fail("res_ninit reads the resolv.conf under the new root");
		errno = 0;
		s = socket(AF_INET, SOCK_DGRAM, 0);
		printf("chroot, dev/socket link: socket(AF_INET) = %d, errno %d\n", s, errno);
		if (s < 0)
			fail("socket() works under a new root with a dev/socket link");
		else
			close(s);
		if (srv > 0) {
			errno = 0;
			r = res_nsearch(st, "x.cgo-resolv.test.", C_IN, T_A, ans, sizeof ans);
			printf("chroot: res_nsearch(\"x.cgo-resolv.test.\", A) = %d, errno %d\n", r, errno);
			if (r < 12)
				fail("res_nsearch gets the answer of the server named in the new root's resolv.conf");
		}
		done(st);
		fflush(stdout);
		_exit(bad);
	}
	waitpid(p, &status, 0);
	if (!WIFEXITED(status) || WEXITSTATUS(status) != 0)
		bad = 1;
	if (srv > 0) {
		kill(srv, SIGKILL);
		waitpid(srv, NULL, 0);
	}
	if (s >= 0)
		close(s);
	pathmgr_unlink(path);
out:
	snprintf(path, sizeof path, "%s/etc/resolv.conf", root);
	unlink(path);
	snprintf(path, sizeof path, "%s/etc", root);
	rmdir(path);
	rmdir(root);
}

int main(void) {
	char buf[256];
	struct __res_state *st;
	int r, e;
	size_t n;

	printf("sizeof(struct __res_state) = %zu\n", sizeof(struct __res_state));
	n = confstr(_CS_DOMAIN, buf, sizeof buf);
	printf("confstr(_CS_DOMAIN) = %zu \"%s\"\n", n, n ? buf : "");
	n = confstr(_CS_RESOLVE, buf, sizeof buf);
	printf("confstr(_CS_RESOLVE) = %zu\n", n);
	unsetenv("LOCALDOMAIN");
	unsetenv("RES_OPTIONS");

	st = init("system configuration", &r, &e);
	if (r != 0 || !(st->options & RES_INIT) || st->nscount < 1)
		fail("res_ninit returns 0, sets RES_INIT and finds a name server");
	if (confstr(_CS_DOMAIN, NULL, 0) == 0 && e != ESRCH)
		fail("with no local domain configured, res_ninit leaves errno at ESRCH");
	done(st);

	setenv("LOCALDOMAIN", "example.test", 1);
	setenv("RES_OPTIONS", "ndots:3 timeout:1 attempts:1", 1);
	st = init("LOCALDOMAIN=example.test RES_OPTIONS=\"ndots:3 timeout:1 attempts:1\"", &r, &e);
	if (r != 0 || e != 0)
		fail("with LOCALDOMAIN set, res_ninit returns 0 and leaves errno 0");
	if (st->ndots != 3 || st->retrans != 1 || st->retry != 1)
		fail("RES_OPTIONS sets ndots, timeout and attempts");
	if (st->dnsrch[0] == NULL || strcmp(st->dnsrch[0], "example.test") != 0)
		fail("LOCALDOMAIN sets the search list");
	done(st);
	unsetenv("LOCALDOMAIN");
	unsetenv("RES_OPTIONS");

	chrootcheck();
	return bad;
}
