/* Facts: IPv6 works on the loopback interface of the target image.
 *  - lo0 carries ::1 with prefix length 128 and fe80::1 in its link-local
 *    scope. The image needs no address configured for it.
 *  - A TCP connection over [::1] is set up and carries data both ways.
 *  - An AF_INET6 socket with IPV6_V6ONLY 0 binds ::ffff:127.0.0.1.
 * So the probe of ::1 in net/ipsock_posix.go succeeds, and Go's net tests
 * run their cases on [::1]. Their skips with "IPv6 is required" come from
 * the -ipv6 flag of the net tests, which is off by default on every
 * system.
 *
 * Steps:
 *  1. An AF_INET6 stream socket with IPV6_V6ONLY 1 binds [::1]:0, listens,
 *     and a second AF_INET6 socket connects to the port that getsockname
 *     reports. The accepted connection and the client exchange one byte
 *     each way. The step prints each call and the errno of the first one
 *     that fails.
 *  2. An AF_INET6 stream socket with IPV6_V6ONLY 0 binds the IPv4-mapped
 *     address ::ffff:127.0.0.1. This is the second probe of
 *     ipStackCapabilities.probe in net/ipsock_posix.go.
 *  3. getifaddrs lists the IPv6 addresses of lo0.
 * Output lines start with the number of the step. The program exits 1
 * when an observation differs from the facts. */
#include <arpa/inet.h>
#include <errno.h>
#include <ifaddrs.h>
#include <netinet/in.h>
#include <stdio.h>
#include <string.h>
#include <sys/socket.h>
#include <unistd.h>

static int bad;

static const char *errname(int e) {
	static char b[64];
	switch (e) {
	case 0: return "no error";
	case EADDRNOTAVAIL: return "EADDRNOTAVAIL";
	case EAFNOSUPPORT: return "EAFNOSUPPORT";
	case EPROTONOSUPPORT: return "EPROTONOSUPPORT";
	case EINVAL: return "EINVAL";
	case ECONNREFUSED: return "ECONNREFUSED";
	case ENETUNREACH: return "ENETUNREACH";
	case EHOSTUNREACH: return "EHOSTUNREACH";
	case ETIMEDOUT: return "ETIMEDOUT";
	case EACCES: return "EACCES";
	case EPERM: return "EPERM";
	default:
		snprintf(b, sizeof b, "errno %d", e);
		return b;
	}
}

/* ok prints the result of one call of step and returns whether it
 * succeeded. */
static int ok(const char *step, const char *call, int r) {
	if (r < 0) {
		printf("%s %s: -1 (%s)\n", step, call, errname(errno));
		return 0;
	}
	printf("%s %s: %d\n", step, call, r);
	return 1;
}

/* loop runs step 1 and returns the name of the first call that fails, or
 * "none". */
static const char *loop(void) {
	struct sockaddr_in6 sa;
	socklen_t sl = sizeof sa;
	char a[INET6_ADDRSTRLEN], c = 'x';
	int one = 1, l, s, d;
	memset(&sa, 0, sizeof sa);
	sa.sin6_len = sizeof sa;
	sa.sin6_family = AF_INET6;
	sa.sin6_addr = in6addr_loopback;
	if (!ok("1", "socket(AF_INET6, SOCK_STREAM)", l = socket(AF_INET6, SOCK_STREAM, 0)))
		return "socket";
	if (!ok("1", "setsockopt(IPV6_V6ONLY, 1)", setsockopt(l, IPPROTO_IPV6, IPV6_V6ONLY, &one, sizeof one)))
		return "setsockopt";
	if (!ok("1", "bind([::1]:0)", bind(l, (struct sockaddr *)&sa, sizeof sa)))
		return "bind";
	if (!ok("1", "listen", listen(l, 4)))
		return "listen";
	if (!ok("1", "getsockname", getsockname(l, (struct sockaddr *)&sa, &sl)))
		return "getsockname";
	printf("1 listening on [%s]:%d\n", inet_ntop(AF_INET6, &sa.sin6_addr, a, sizeof a), ntohs(sa.sin6_port));
	if (!ok("1", "socket(AF_INET6, SOCK_STREAM)", s = socket(AF_INET6, SOCK_STREAM, 0)))
		return "socket";
	if (!ok("1", "connect", connect(s, (struct sockaddr *)&sa, sizeof sa)))
		return "connect";
	if (!ok("1", "accept", d = accept(l, NULL, NULL)))
		return "accept";
	if (!ok("1", "write on the client", write(s, &c, 1)))
		return "write";
	if (!ok("1", "read on the server", read(d, &c, 1)))
		return "read";
	if (!ok("1", "write on the server", write(d, &c, 1)))
		return "write";
	if (!ok("1", "read on the client", read(s, &c, 1)))
		return "read";
	close(d);
	close(s);
	close(l);
	return "none";
}

/* addrs runs step 3 and returns the number of IPv6 addresses of lo0 that
 * getifaddrs reports. It sets *has1 when ::1 is one of them. */
static int addrs(int *has1) {
	struct ifaddrs *ifa, *p;
	char a[INET6_ADDRSTRLEN];
	int n = 0;
	*has1 = 0;
	if (getifaddrs(&ifa) != 0) {
		printf("3 getifaddrs: -1 (%s)\n", errname(errno));
		return 0;
	}
	for (p = ifa; p != NULL; p = p->ifa_next) {
		const struct sockaddr_in6 *s6 = (const struct sockaddr_in6 *)p->ifa_addr;
		if (s6 == NULL || s6->sin6_family != AF_INET6 || strcmp(p->ifa_name, "lo0") != 0)
			continue;
		inet_ntop(AF_INET6, &s6->sin6_addr, a, sizeof a);
		printf("3 lo0 has %s (scope id %u)\n", a, (unsigned)s6->sin6_scope_id);
		if (IN6_IS_ADDR_LOOPBACK(&s6->sin6_addr))
			*has1 = 1;
		n++;
	}
	freeifaddrs(ifa);
	return n;
}

/* mapped runs step 2 and returns the errno of bind, or 0. */
static int mapped(void) {
	struct sockaddr_in6 sa;
	int zero = 0, s, e;
	memset(&sa, 0, sizeof sa);
	sa.sin6_len = sizeof sa;
	sa.sin6_family = AF_INET6;
	inet_pton(AF_INET6, "::ffff:127.0.0.1", &sa.sin6_addr);
	if (!ok("2", "socket(AF_INET6, SOCK_STREAM)", s = socket(AF_INET6, SOCK_STREAM, 0)))
		return errno;
	ok("2", "setsockopt(IPV6_V6ONLY, 0)", setsockopt(s, IPPROTO_IPV6, IPV6_V6ONLY, &zero, sizeof zero));
	e = bind(s, (struct sockaddr *)&sa, sizeof sa) == 0 ? 0 : errno;
	errno = e;
	ok("2", "bind([::ffff:127.0.0.1]:0)", e ? -1 : 0);
	close(s);
	return e;
}

int main(void) {
	const char *got;
	int has1;
	setvbuf(stdout, NULL, _IOLBF, 0);
	got = loop();
	printf("1 first call that fails: %s\n", got);
	if (strcmp(got, "none") != 0) {
		printf("  FACT DIFFERS: %s fails\n", got);
		bad = 1;
	}
	if (mapped() != 0) {
		printf("  FACT DIFFERS: the IPv4-mapped bind fails\n");
		bad = 1;
	}
	addrs(&has1);
	if (!has1) {
		printf("  FACT DIFFERS: lo0 has no ::1\n");
		bad = 1;
	}
	printf("%s\n", bad ? "observations differ from the stated facts" : "ok");
	return bad;
}
