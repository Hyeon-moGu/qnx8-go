/* Facts about the configuration strings _CS_RESOLVE and _CS_DOMAIN and the
 * stub resolver in libsocket.so.4 (res_ninit). The Go resolver of net
 * reads the same strings (dnsconfig_qnx.go).
 *  - With _CS_RESOLVE set, res_ninit takes the string in place of
 *    /etc/resolv.conf. It does not read the file, whether the file exists
 *    or not. The two are not merged (2, 11).
 *  - The string is the text of a resolv.conf. Entries are separated by
 *    newlines. Every underscore in the string stands for a space. A tab
 *    is accepted as it is (3, 5).
 *  - A configuration string cannot hold a space. The process manager
 *    refuses it with EINVAL (18).
 *  - There is no other separator between entries. A second entry that
 *    follows an underscore or a semicolon is not seen (4, 6).
 *  - A string that is set and empty still takes the place of the file.
 *    The name server is then the default, 127.0.0.1 (7).
 *  - _CS_DOMAIN is the local domain. With it set, the domain and search
 *    entries of _CS_RESOLVE and of the file are ignored. The name servers
 *    still come from _CS_RESOLVE or the file (8, 9, 10). Without it, a
 *    domain entry in _CS_RESOLVE counts (12).
 *  - The search list made from a local domain holds the domain and then
 *    its parents that have two labels or more. This holds for _CS_DOMAIN
 *    and for a domain entry (8, 12).
 *  - A _CS_DOMAIN that is set and empty also makes the domain and search
 *    entries ignored. The search list is then empty (13).
 *  - The environment variable LOCALDOMAIN goes before _CS_DOMAIN and
 *    before the search entry of _CS_RESOLVE. RES_OPTIONS is applied after
 *    the options entry of _CS_RESOLVE (14, 15, 16).
 *  - A query goes to the name server that _CS_RESOLVE names (17).
 *  - A string set with sysmgr_confstr_set and a command without
 *    _CONF_STICKY is seen by every process, and it is gone when the
 *    process that set it has ended. confstr then returns 0 for it again
 *    (1, 19). The program sets its strings this way, each case in a child
 *    process. So it leaves both strings as it found them, however it
 *    ends.
 * A string set with setconf or confstr(_CS_SET_RESOLVE) has _CONF_STICKY.
 * It can be replaced and not removed. The program sets no such string.
 *
 * The program needs root, and both strings must be unset when it starts.
 * Otherwise it reports "not run" and exits 2. It prints one PASS or FAIL
 * line for each case and exits 1 when a case fails. Case 17 needs
 * 127.0.0.1 port 53 free and is reported as not run without it.
 *
 * Usage: resolvcs [hold RESOLVE DOMAIN COMMAND [ARG...]]
 * With hold, the program sets _CS_RESOLVE to RESOLVE and _CS_DOMAIN to
 * DOMAIN the same way, runs COMMAND and exits with its status. "-" leaves
 * a string unset, and \n in an argument stands for a newline. This shows
 * another program, for example one built with Go, a system whose
 * resolver is configured with the strings. */
#include <arpa/inet.h>
#include <arpa/nameser.h>
#include <confname.h>
#include <errno.h>
#include <limits.h>
#include <netdb.h>
#include <netinet/in.h>
#include <resolv.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/conf.h>
#include <sys/pathmgr.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/sysmgr.h>
#include <sys/types.h>
#include <sys/wait.h>
#include <time.h>
#include <unistd.h>

/* DEFAULT_NS is the IPv4 name server that res_ninit takes when the
 * configuration names none. */
#define DEFAULT_NS "127.0.0.1"

/* A kase is one resolver configuration and what res_ninit must make of
 * it. A NULL string is left unset. */
struct kase {
	int n;
	const char *resolve;     /* _CS_RESOLVE */
	const char *domain;      /* _CS_DOMAIN */
	const char *localdomain; /* LOCALDOMAIN */
	const char *resoptions;  /* RES_OPTIONS */
	int newroot;             /* run under a new root without etc/resolv.conf */
	const char *servers;     /* expected IPv4 name servers, NULL for those of the system */
	const char *search;      /* expected search list, NULL for that of the system */
	int ndots, retrans, retry; /* expected values, -1 for those of the system */
	const char *fact;
};

static const struct kase kases[] = {
	{2, "nameserver_192.0.2.1", NULL, NULL, NULL, 0, "192.0.2.1", NULL, -1, -1, -1,
	    "_CS_RESOLVE takes the place of /etc/resolv.conf"},
	{3, "nameserver_192.0.2.1\nnameserver_192.0.2.2\nsearch_a.test_b.test\noptions_ndots:3_timeout:2_attempts:1", NULL,
	    NULL, NULL, 0, "192.0.2.1,192.0.2.2", "a.test,b.test", 3, 2, 1,
	    "entries are separated by newlines, and an underscore stands for a space"},
	{4, "nameserver_192.0.2.1_nameserver_192.0.2.2", NULL, NULL, NULL, 0, "192.0.2.1", NULL, -1, -1, -1,
	    "an underscore does not separate entries"},
	{5, "nameserver\t192.0.2.1\nnameserver\t192.0.2.2", NULL, NULL, NULL, 0, "192.0.2.1,192.0.2.2", NULL, -1, -1, -1,
	    "a tab in the string is accepted"},
	{6, "nameserver_192.0.2.1;nameserver_192.0.2.2", NULL, NULL, NULL, 0, "192.0.2.1", NULL, -1, -1, -1,
	    "a semicolon does not separate entries"},
	{7, "", NULL, NULL, NULL, 0, DEFAULT_NS, NULL, -1, -1, -1,
	    "an empty _CS_RESOLVE takes the place of /etc/resolv.conf"},
	{8, NULL, "b.dom.test", NULL, NULL, 0, NULL, "b.dom.test,dom.test", -1, -1, -1,
	    "_CS_DOMAIN makes the search list, and the name servers come from the file"},
	{9, "nameserver_192.0.2.1\nsearch_a.test", "dom.test", NULL, NULL, 0, "192.0.2.1", "dom.test", -1, -1, -1,
	    "_CS_DOMAIN goes before the search entry of _CS_RESOLVE"},
	{10, "nameserver_192.0.2.1\ndomain_a.test", "dom.test", NULL, NULL, 0, "192.0.2.1", "dom.test", -1, -1, -1,
	    "_CS_DOMAIN goes before the domain entry of _CS_RESOLVE"},
	{11, "nameserver_192.0.2.1", NULL, NULL, NULL, 1, "192.0.2.1", NULL, -1, -1, -1,
	    "_CS_RESOLVE is used when there is no /etc/resolv.conf"},
	{12, "nameserver_192.0.2.1\ndomain_c.b.a.test", NULL, NULL, NULL, 0, "192.0.2.1", "c.b.a.test,b.a.test,a.test", -1,
	    -1, -1, "without _CS_DOMAIN, a domain entry in _CS_RESOLVE counts"},
	{13, "nameserver_192.0.2.1\nsearch_a.test", "", NULL, NULL, 0, "192.0.2.1", "", -1, -1, -1,
	    "an empty _CS_DOMAIN makes the search entry ignored"},
	{14, NULL, "dom.test", "env.test", NULL, 0, NULL, "env.test", -1, -1, -1, "LOCALDOMAIN goes before _CS_DOMAIN"},
	{15, "nameserver_192.0.2.1\nsearch_a.test", NULL, "env.test", NULL, 0, "192.0.2.1", "env.test", -1, -1, -1,
	    "LOCALDOMAIN goes before the search entry of _CS_RESOLVE"},
	{16, "nameserver_192.0.2.1\noptions_ndots:3_timeout:2_attempts:1", NULL, NULL, "ndots:4", 0, "192.0.2.1", NULL, 4, 2,
	    1, "RES_OPTIONS is applied after the options of _CS_RESOLVE"},
};

static int bad;

/* A conf is what res_ninit found. */
struct conf {
	int ret;
	char servers[128];
	char search[512];
	int ndots, retrans, retry;
};

static struct conf sys; /* with no string set, read by the parent */

/* quote prints s with its newlines and tabs escaped, or "unset". */
static void quote(const char *s) {
	if (s == NULL) {
		printf("unset");
		return;
	}
	putchar('"');
	for (; *s; s++) {
		if (*s == '\n')
			printf("\\n");
		else if (*s == '\t')
			printf("\\t");
		else
			putchar(*s);
	}
	putchar('"');
}

/* getstr returns the configuration string name in a static buffer, or
 * NULL when confstr returns 0. */
static const char *getstr(int name) {
	static char buf[2][1024];
	char *b = buf[name == _CS_DOMAIN];
	if (confstr(name, b, sizeof buf[0]) == 0)
		return NULL;
	return b;
}

/* hold sets the configuration string name for as long as this process
 * lives. */
static int hold(int name, const char *s) {
	return s == NULL ? 0 : sysmgr_confstr_set(0, name, s);
}

/* resinit runs res_ninit on a zeroed state and fills c. It lists the IPv4
 * name servers and the search list, each joined with commas. The second
 * name server of the default pair is not an IPv4 address and is left
 * out. Empty search entries are left out. */
static void resinit(struct conf *c) {
	struct __res_state *st = calloc(1, sizeof *st);
	int i;
	memset(c, 0, sizeof *c);
	c->ret = res_ninit(st);
	for (i = 0; i < st->nscount && i < MAXNS; i++) {
		if (st->nsaddr_list[i].sin_family != AF_INET)
			continue;
		if (c->servers[0])
			strlcat(c->servers, ",", sizeof c->servers);
		strlcat(c->servers, inet_ntoa(st->nsaddr_list[i].sin_addr), sizeof c->servers);
	}
	for (i = 0; i < MAXDNSRCH && st->dnsrch[i] != NULL; i++) {
		if (st->dnsrch[i][0] == 0)
			continue;
		if (c->search[0])
			strlcat(c->search, ",", sizeof c->search);
		strlcat(c->search, st->dnsrch[i], sizeof c->search);
	}
	c->ndots = st->ndots;
	c->retrans = st->retrans;
	c->retry = st->retry;
	res_nclose(st);
	free(st);
}

static void show(const struct conf *c) {
	printf("  res_ninit = %d: servers %s, search \"%s\", ndots %d, retrans %d, retry %d\n", c->ret, c->servers, c->search,
	    c->ndots, c->retrans, c->retry);
}

static void verdict(int n, int ok, const char *fact) {
	printf("%s %d: %s\n", ok ? "PASS" : "FAIL", n, fact);
	fflush(stdout);
	if (!ok)
		bad = 1;
}

/* settle waits until both strings are unset again after a child that
 * held them has ended. It returns 0 when they are still set after 2 s. */
static int settle(void) {
	struct timespec t = {0, 10000000};
	int i;
	for (i = 0; i < 200; i++) {
		if (confstr(_CS_RESOLVE, NULL, 0) == 0 && confstr(_CS_DOMAIN, NULL, 0) == 0)
			return 1;
		nanosleep(&t, NULL);
	}
	return 0;
}

/* inchild runs k in the calling process, which is a child of the
 * program, and returns whether res_ninit found what k expects. */
static int inchild(const struct kase *k, const char *root) {
	struct conf c;
	if (root != NULL && (chroot(root) != 0 || chdir("/") != 0)) {
		printf("  chroot: %s\n", strerror(errno));
		return 0;
	}
	if (hold(_CS_RESOLVE, k->resolve) != 0 || hold(_CS_DOMAIN, k->domain) != 0) {
		printf("  sysmgr_confstr_set: %s\n", strerror(errno));
		return 0;
	}
	if (k->localdomain != NULL)
		setenv("LOCALDOMAIN", k->localdomain, 1);
	if (k->resoptions != NULL)
		setenv("RES_OPTIONS", k->resoptions, 1);
	resinit(&c);
	show(&c);
	return c.ret == 0 && strcmp(c.servers, k->servers ? k->servers : sys.servers) == 0 &&
	    strcmp(c.search, k->search ? k->search : sys.search) == 0 && c.ndots == (k->ndots < 0 ? sys.ndots : k->ndots) &&
	    c.retrans == (k->retrans < 0 ? sys.retrans : k->retrans) && c.retry == (k->retry < 0 ? sys.retry : k->retry);
}

static void run(const struct kase *k) {
	char tmpl[] = "./resolvcs.XXXXXX", root[PATH_MAX];
	int status, ok;
	pid_t p;

	printf("%d _CS_RESOLVE ", k->n);
	quote(k->resolve);
	printf(", _CS_DOMAIN ");
	quote(k->domain);
	if (k->localdomain != NULL)
		printf(", LOCALDOMAIN=%s", k->localdomain);
	if (k->resoptions != NULL)
		printf(", RES_OPTIONS=%s", k->resoptions);
	if (k->newroot)
		printf(", new root without etc/resolv.conf");
	printf("\n");
	if (k->newroot && (mkdtemp(tmpl) == NULL || realpath(tmpl, root) == NULL)) {
		printf("  mkdtemp: %s\n", strerror(errno));
		verdict(k->n, 0, k->fact);
		return;
	}
	fflush(stdout);
	p = fork();
	if (p == 0) {
		ok = inchild(k, k->newroot ? root : NULL);
		fflush(stdout);
		_exit(ok ? 0 : 1);
	}
	ok = p > 0 && waitpid(p, &status, 0) == p && WIFEXITED(status) && WEXITSTATUS(status) == 0;
	if (k->newroot)
		rmdir(root);
	if (!settle()) {
		printf("  a string is still set after the process that held it ended\n");
		ok = 0;
	}
	verdict(k->n, ok, k->fact);
}

/* serve runs a DNS server on socket s in a child process. It answers one
 * query with the address 192.0.2.1. */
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

/* query checks that res_nsearch asks the name server of _CS_RESOLVE. The
 * string names 127.0.0.1, where the program runs a server of its own. */
static void query(void) {
	static const char resolve[] = "nameserver_127.0.0.1\noptions_timeout:2_attempts:1";
	struct sockaddr_in sin;
	int s, status, ok;
	pid_t p, srv;

	printf("17 _CS_RESOLVE ");
	quote(resolve);
	printf(", a name server of the program on 127.0.0.1 port 53\n");
	if (strcmp(sys.servers, "127.0.0.1") == 0) {
		printf("not run 17: the name server of the system is 127.0.0.1\n");
		return;
	}
	s = socket(AF_INET, SOCK_DGRAM, 0);
	memset(&sin, 0, sizeof sin);
	sin.sin_len = sizeof sin;
	sin.sin_family = AF_INET;
	sin.sin_port = htons(53);
	sin.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
	if (s < 0 || bind(s, (struct sockaddr *)&sin, sizeof sin) != 0) {
		printf("not run 17: cannot bind 127.0.0.1 port 53: %s\n", strerror(errno));
		if (s >= 0)
			close(s);
		return;
	}
	fflush(stdout);
	srv = serve(s);
	p = fork();
	if (p == 0) {
		struct __res_state *st = calloc(1, sizeof *st);
		unsigned char ans[512];
		int r = -1;
		close(s);
		if (hold(_CS_RESOLVE, resolve) != 0)
			printf("  sysmgr_confstr_set: %s\n", strerror(errno));
		else if (res_ninit(st) == 0) {
			r = res_nsearch(st, "x.resolvcs.test.", C_IN, T_A, ans, sizeof ans);
			printf("  res_nsearch(\"x.resolvcs.test.\", A) = %d\n", r);
		}
		fflush(stdout);
		_exit(r >= 12 ? 0 : 1);
	}
	ok = p > 0 && waitpid(p, &status, 0) == p && WIFEXITED(status) && WEXITSTATUS(status) == 0;
	if (srv > 0) {
		kill(srv, SIGKILL);
		waitpid(srv, NULL, 0);
	}
	close(s);
	if (!settle())
		ok = 0;
	verdict(17, ok, "a query goes to the name server of _CS_RESOLVE");
}

/* seen checks that a held string is seen by another process and is gone
 * when its holder has ended. The holder is a child. A second child, which
 * the holder starts, reads the string. */
static void seen(void) {
	static const char v[] = "nameserver_192.0.2.7";
	int status, ok;
	pid_t p, q;

	printf("1 a child holds _CS_RESOLVE ");
	quote(v);
	printf(", its own child reads the string, then both end\n");
	fflush(stdout);
	p = fork();
	if (p == 0) {
		const char *s;
		if (hold(_CS_RESOLVE, v) != 0) {
			printf("  sysmgr_confstr_set: %s\n", strerror(errno));
			fflush(stdout);
			_exit(1);
		}
		q = fork();
		if (q == 0) {
			s = getstr(_CS_RESOLVE);
			printf("  another process: confstr(_CS_RESOLVE) = ");
			quote(s);
			printf("\n");
			fflush(stdout);
			_exit(s != NULL && strcmp(s, v) == 0 ? 0 : 1);
		}
		ok = q > 0 && waitpid(q, &status, 0) == q && WIFEXITED(status) && WEXITSTATUS(status) == 0;
		_exit(ok ? 0 : 1);
	}
	ok = p > 0 && waitpid(p, &status, 0) == p && WIFEXITED(status) && WEXITSTATUS(status) == 0;
	if (!settle())
		ok = 0;
	printf("  after the holder ended: confstr(_CS_RESOLVE, NULL, 0) = %zu\n", confstr(_CS_RESOLVE, NULL, 0));
	verdict(1, ok, "a held string is seen by other processes and is gone when its holder has ended");
}

/* refused checks that a string with a space cannot be set. */
static void refused(void) {
	static const char v[] = "nameserver 192.0.2.1";
	int status, ok;
	pid_t p;

	printf("18 _CS_RESOLVE ");
	quote(v);
	printf("\n");
	fflush(stdout);
	p = fork();
	if (p == 0) {
		int r, e;
		errno = 0;
		r = hold(_CS_RESOLVE, v);
		e = errno;
		printf("  sysmgr_confstr_set = %d, errno %d (%s)\n", r, e, strerror(e));
		fflush(stdout);
		_exit(r == -1 && e == EINVAL ? 0 : 1);
	}
	ok = p > 0 && waitpid(p, &status, 0) == p && WIFEXITED(status) && WEXITSTATUS(status) == 0;
	if (!settle())
		ok = 0;
	verdict(18, ok, "a string with a space is refused with EINVAL");
}

/* unescape turns each \n in s into a newline, in place. */
static char *unescape(char *s) {
	char *r = s, *w = s;
	for (; *r; r++, w++) {
		if (r[0] == '\\' && r[1] == 'n') {
			*w = '\n';
			r++;
		} else
			*w = *r;
	}
	*w = 0;
	return s;
}

/* holdrun holds the two strings, runs the command argv and returns its
 * exit status. */
static int holdrun(char *resolve, char *domain, char **argv) {
	int status;
	pid_t p;

	if (strcmp(resolve, "-") != 0 && hold(_CS_RESOLVE, unescape(resolve)) != 0) {
		fprintf(stderr, "resolvcs: _CS_RESOLVE: %s\n", strerror(errno));
		return 2;
	}
	if (strcmp(domain, "-") != 0 && hold(_CS_DOMAIN, unescape(domain)) != 0) {
		fprintf(stderr, "resolvcs: _CS_DOMAIN: %s\n", strerror(errno));
		return 2;
	}
	p = fork();
	if (p == 0) {
		execvp(argv[0], argv);
		fprintf(stderr, "resolvcs: %s: %s\n", argv[0], strerror(errno));
		_exit(127);
	}
	if (p < 0 || waitpid(p, &status, 0) != p)
		return 2;
	return WIFEXITED(status) ? WEXITSTATUS(status) : 128 + WTERMSIG(status);
}

int main(int argc, char **argv) {
	struct stat sb;
	size_t i;
	int ok;

	if (argc >= 5 && strcmp(argv[1], "hold") == 0)
		return holdrun(argv[2], argv[3], argv + 4);
	if (argc != 1) {
		fprintf(stderr, "usage: resolvcs [hold RESOLVE DOMAIN COMMAND [ARG...]]\n");
		return 2;
	}
	setvbuf(stdout, NULL, _IOLBF, 0);
	printf("at the start: confstr(_CS_RESOLVE, NULL, 0) = %zu, confstr(_CS_DOMAIN, NULL, 0) = %zu, /etc/resolv.conf %s\n",
	    confstr(_CS_RESOLVE, NULL, 0), confstr(_CS_DOMAIN, NULL, 0), stat("/etc/resolv.conf", &sb) == 0 ? "exists" : "is missing");
	if (confstr(_CS_RESOLVE, NULL, 0) != 0 || confstr(_CS_DOMAIN, NULL, 0) != 0) {
		printf("not run: a configuration string is set on this system\n");
		return 2;
	}
	if (geteuid() != 0) {
		printf("not run: need root\n");
		return 2;
	}
	unsetenv("LOCALDOMAIN");
	unsetenv("RES_OPTIONS");
	resinit(&sys);
	printf("no string set\n");
	show(&sys);
	if (sys.ret != 0 || sys.servers[0] == 0 || strcmp(sys.servers, "192.0.2.1") == 0) {
		printf("not run: the system has no name server of its own\n");
		return 2;
	}

	seen();
	for (i = 0; i < sizeof kases / sizeof kases[0]; i++)
		run(&kases[i]);
	query();
	refused();

	ok = confstr(_CS_RESOLVE, NULL, 0) == 0 && confstr(_CS_DOMAIN, NULL, 0) == 0;
	printf("at the end: confstr(_CS_RESOLVE, NULL, 0) = %zu, confstr(_CS_DOMAIN, NULL, 0) = %zu\n",
	    confstr(_CS_RESOLVE, NULL, 0), confstr(_CS_DOMAIN, NULL, 0));
	verdict(19, ok, "both strings are unset again");
	printf("%s\n", bad ? "observations differ from the stated facts" : "ok");
	return bad;
}
