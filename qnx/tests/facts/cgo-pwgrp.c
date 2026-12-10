/* Facts about the user and group database functions of the C library,
 * which os/user calls when it is built with cgo:
 *  - uid_t and gid_t are signed 32-bit integers, so (uid_t)-1 and
 *    (gid_t)-1 are negative. A passwd entry with uid 4294967294 and gid
 *    4294967293 reads back from getpwnam_r as -2 and -3.
 *  - getpwnam_r, getpwuid_r, getgrnam_r and getgrgid_r return 0 and set
 *    the result pointer to NULL for an entry that does not exist.
 *  - They return ERANGE, with the result pointer NULL, when the buffer is
 *    too small for the entry. Once it is large enough, they return 0 with
 *    the result pointing to the caller's struct. A group with 700 members
 *    does not fit the buffer size that sysconf(_SC_GETGR_R_SIZE_MAX)
 *    suggests, and getgrnam_r returns ERANGE with that size.
 *  - getgrouplist with a buffer that is too small returns -1. It leaves
 *    the count at the buffer size, not at the number of groups needed.
 *    With a buffer that is large enough, it returns 0 and the count. The
 *    base group comes first. A base group that is also one of the
 *    supplementary groups is listed once. The program shows this for a
 *    user in 300 supplementary groups and a base group outside them, 301
 *    groups in all.
 *  - getgrouplist does not fail when it cannot read the group file. It
 *    returns 0 and a count of 1, the base group alone, and leaves errno
 *    set. The program shows this in four cases:
 *      - no file descriptor is left (EMFILE)
 *      - the file is unreadable for the caller (EACCES)
 *      - the file is missing (ENOENT)
 *      - the file is a directory (EISDIR)
 *    Of the cases here, only a buffer that is too small makes it return
 *    -1.
 * The entries other than those of root are not in the system's files. A
 * child process changes its root directory to a scratch directory that
 * holds a separate etc/passwd and etc/group, removed afterwards. So the
 * system's configuration is not touched. That part needs root. Without
 * root, it is reported as not run.
 * The program exits 1 when an observation differs from these facts. */
#include <errno.h>
#include <fcntl.h>
#include <grp.h>
#include <limits.h>
#include <pwd.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/resource.h>
#include <sys/stat.h>
#include <sys/wait.h>
#include <unistd.h>

static int bad;

static void fail(const char *what) {
	printf("  FACT DIFFERS: %s\n", what);
	bad = 1;
}

static const char *errname(int e) {
	static char buf[64];
	switch (e) {
	case 0:
		return "0";
	case ERANGE:
		return "ERANGE";
	case ENOENT:
		return "ENOENT";
	case ESRCH:
		return "ESRCH";
	case EINVAL:
		return "EINVAL";
	}
	snprintf(buf, sizeof buf, "%d (%s)", e, strerror(e));
	return buf;
}

static char big[65536];

/* Missing entries give 0 and a NULL result. */
static void missing(void) {
	struct passwd pw, *pr;
	struct group gr, *gp;
	int r;

	pr = &pw;
	r = getpwnam_r("cgo-pwgrp-no-such-user", &pw, big, sizeof big, &pr);
	printf("getpwnam_r(\"cgo-pwgrp-no-such-user\") = %s, result %s\n", errname(r), pr ? "set" : "NULL");
	if (r != 0 || pr != NULL)
		fail("getpwnam_r of a missing user returns 0 with a NULL result");
	pr = &pw;
	r = getpwuid_r(123456, &pw, big, sizeof big, &pr);
	printf("getpwuid_r(123456) = %s, result %s\n", errname(r), pr ? "set" : "NULL");
	if (r != 0 || pr != NULL)
		fail("getpwuid_r of a missing uid returns 0 with a NULL result");
	gp = &gr;
	r = getgrnam_r("cgo-pwgrp-no-such-group", &gr, big, sizeof big, &gp);
	printf("getgrnam_r(\"cgo-pwgrp-no-such-group\") = %s, result %s\n", errname(r), gp ? "set" : "NULL");
	if (r != 0 || gp != NULL)
		fail("getgrnam_r of a missing group returns 0 with a NULL result");
	gp = &gr;
	r = getgrgid_r(123456, &gr, big, sizeof big, &gp);
	printf("getgrgid_r(123456) = %s, result %s\n", errname(r), gp ? "set" : "NULL");
	if (r != 0 || gp != NULL)
		fail("getgrgid_r of a missing gid returns 0 with a NULL result");
}

/* small calls four functions with buffer sizes 1, 2, 4 and so on. They
 * are getpwuid_r and getpwnam_r for root, and getgrgid_r and getgrnam_r
 * for the group root. Each returns ERANGE with a NULL result until the
 * entry fits, then 0 with the result set. */
static void small(void) {
	struct passwd pw, *pr;
	struct group gr, *gp;
	int which;

	for (which = 0; which < 4; which++) {
		static const char *const names[] = {"getpwuid_r(0)", "getpwnam_r(\"root\")", "getgrgid_r(0)",
						    "getgrnam_r(\"root\")"};
		size_t n, fit = 0, nerange = 0, other = 0;
		for (n = 1; n <= sizeof big; n *= 2) {
			int r;
			void *res;
			switch (which) {
			case 0:
				pr = &pw;
				r = getpwuid_r(0, &pw, big, n, &pr);
				res = pr;
				break;
			case 1:
				pr = &pw;
				r = getpwnam_r("root", &pw, big, n, &pr);
				res = pr;
				break;
			case 2:
				gp = &gr;
				r = getgrgid_r(0, &gr, big, n, &gp);
				res = gp;
				break;
			default:
				gp = &gr;
				r = getgrnam_r("root", &gr, big, n, &gp);
				res = gp;
				break;
			}
			if (r == ERANGE && res == NULL) {
				nerange++;
				continue;
			}
			if (r == 0 && (res == &pw || res == &gr))
				fit = n;
			else
				other++;
			break;
		}
		printf("%s with buffers of 1, 2, 4, ... bytes: ERANGE with a NULL result %zu times, then %s\n",
		       names[which], nerange, fit ? "0 with the result set" : "something else");
		if (fit)
			printf("  first size that fits: %zu bytes\n", fit);
		if (nerange == 0 || fit == 0 || other != 0)
			fail("a buffer that is too small gives ERANGE and a NULL result; a large enough one 0 and the result");
	}
}

/* The rest runs under a changed root. */
static const char *const passwd =
	"root:x:0:0:root:/:/bin/sh\n"
	"bignum:x:4294967294:4294967293:big ids:/:/bin/sh\n"
	"manygroups:x:2002:2002:many groups:/:/bin/sh\n";

static int writefile(const char *root, const char *name, const char *data) {
	char path[PATH_MAX + 64];
	FILE *f;
	snprintf(path, sizeof path, "%s/%s", root, name);
	if ((f = fopen(path, "w")) == NULL)
		return -1;
	fputs(data, f);
	return fclose(f);
}

static char *groupfile(void) {
	size_t cap = 65536, len = 0;
	char *s = malloc(cap);
	int i;
	len += snprintf(s + len, cap - len, "root::0:root\nbigid::4294967293:bignum\nmanygroups::2002:\nbiggroup::3000:");
	for (i = 0; i < 700; i++)
		len += snprintf(s + len, cap - len, "%sm%04d", i ? "," : "", i);
	len += snprintf(s + len, cap - len, "\n");
	for (i = 0; i < 300; i++)
		len += snprintf(s + len, cap - len, "g%03d::%d:manygroups\n", i, 3001 + i);
	return s;
}

static gid_t gl[1024];

/* getgrouplist("manygroups", base, gl, &n) with n = n0. */
static void grl(gid_t base, int n0, int wantr, int wantn) {
	int n = n0, r, i, untouched;
	for (i = 0; i < 1024; i++)
		gl[i] = 7777;
	r = getgrouplist("manygroups", base, gl, &n);
	untouched = n0 < 1024 ? gl[n0] == 7777 : 1;
	printf("getgrouplist(\"manygroups\", %d, buffer of %d) = %d, count %d", (int)base, n0, r, n);
	if (n > 0 && n <= 1024)
		printf(", first %d, last %d", (int)gl[0], (int)gl[n - 1]);
	printf("%s\n", untouched ? "" : ", wrote past the buffer");
	if (r != wantr || n != wantn || !untouched)
		fail(wantr < 0 ? "a buffer that is too small: -1, the count left at the buffer size"
			       : "a buffer that is large enough: 0 and the number of groups");
	else if (r == 0 && n >= 2 && gl[0] != base)
		fail("the base group comes first");
}

/* grbase calls getgrouplist("manygroups", 2002, gl, &n) with n = 256 when
 * the group file cannot be read. It expects 0, the base group alone and
 * errno set to wanterr. */
static void grbase(const char *what, int wanterr) {
	int n = 256, r, e;
	gl[0] = 7777;
	errno = 0;
	r = getgrouplist("manygroups", 2002, gl, &n);
	e = errno;
	printf("getgrouplist(\"manygroups\", 2002, buffer of 256), %s: %d, count %d", what, r, n);
	if (n > 0 && n <= 1024)
		printf(", first %d", (int)gl[0]);
	printf(", errno %s\n", errname(e));
	if (r != 0 || n != 1 || gl[0] != 2002 || e != wanterr)
		fail("a group file that cannot be read: 0, the base group alone, errno set");
}

/* The group file made unreadable in four ways. */
static void unreadable(void) {
	struct rlimit rl, low;
	pid_t p;
	int fd, st;

	/* No descriptor left: the limit set to the lowest free descriptor. */
	fd = open("/etc/passwd", O_RDONLY);
	if (fd >= 0)
		close(fd);
	if (fd < 0 || getrlimit(RLIMIT_NOFILE, &rl) != 0) {
		fail("RLIMIT_NOFILE can be lowered to the lowest free descriptor");
	} else {
		low = rl;
		low.rlim_cur = fd;
		if (setrlimit(RLIMIT_NOFILE, &low) != 0) {
			fail("RLIMIT_NOFILE can be lowered to the lowest free descriptor");
		} else {
			grbase("no file descriptor left", EMFILE);
			setrlimit(RLIMIT_NOFILE, &rl);
		}
	}
	/* Unreadable for a caller that is not root: the file's mode, with the
	 * directories above it open to everyone. */
	chmod("/", 0755);
	chmod("/etc/group", 0);
	fflush(stdout);
	p = fork();
	if (p == 0) {
		if (setgid(2002) != 0 || setuid(2002) != 0)
			_exit(2);
		grbase("group file mode 000, caller uid and gid 2002", EACCES);
		fflush(stdout);
		_exit(bad);
	}
	if (p < 0 || waitpid(p, &st, 0) != p || !WIFEXITED(st) || WEXITSTATUS(st) != 0)
		bad = 1;
	chmod("/etc/group", 0644);
	chmod("/", 0700);
	/* Missing, then a directory. */
	rename("/etc/group", "/etc/group.off");
	grbase("no group file", ENOENT);
	mkdir("/etc/group", 0755);
	grbase("group file is a directory", EISDIR);
	rmdir("/etc/group");
	rename("/etc/group.off", "/etc/group");
}

static void chrooted(void) {
	struct passwd pw, *pr;
	struct group gr, *gp;
	long grmax = sysconf(_SC_GETGR_R_SIZE_MAX);
	int r;

	if (chroot(".") != 0 || chdir("/") != 0) {
		perror("chroot");
		exit(2);
	}
	pr = &pw;
	r = getpwnam_r("bignum", &pw, big, sizeof big, &pr);
	if (r == 0 && pr != NULL) {
		printf("getpwnam_r(\"bignum\"), uid 4294967294 and gid 4294967293 in passwd: pw_uid %d, pw_gid %d\n",
		       (int)pw.pw_uid, (int)pw.pw_gid);
		if (pw.pw_uid != (uid_t)-2 || pw.pw_gid != (gid_t)-3 || (long long)pw.pw_uid != -2)
			fail("ids above 2^31 in passwd read back as negative numbers");
	} else {
		printf("getpwnam_r(\"bignum\") = %s, result %s\n", errname(r), pr ? "set" : "NULL");
		fail("the passwd file under the new root is read");
	}
	printf("sysconf(_SC_GETGR_R_SIZE_MAX) = %ld\n", grmax);
	gp = &gr;
	r = getgrnam_r("biggroup", &gr, big, grmax > 0 ? (size_t)grmax : 1024, &gp);
	printf("getgrnam_r(\"biggroup\" with 700 members, buffer of %ld) = %s, result %s\n", grmax, errname(r),
	       gp ? "set" : "NULL");
	if (r != ERANGE || gp != NULL)
		fail("a group of 700 members does not fit the suggested buffer size");
	gp = &gr;
	r = getgrnam_r("biggroup", &gr, big, sizeof big, &gp);
	if (r == 0 && gp == &gr) {
		int n = 0;
		while (gr.gr_mem[n] != NULL)
			n++;
		printf("getgrnam_r(\"biggroup\", buffer of %zu) = 0, %d members\n", sizeof big, n);
		if (n != 700)
			fail("all 700 members are returned");
	} else {
		printf("getgrnam_r(\"biggroup\", buffer of %zu) = %s\n", sizeof big, errname(r));
		fail("a group of 700 members fits a 64 KB buffer");
	}

	/* manygroups: base group 2002 plus 3001..3300. */
	grl(2002, 0, -1, 0);
	grl(2002, 2, -1, 2);
	grl(2002, 10, -1, 10);
	grl(2002, 256, -1, 256);
	grl(2002, 300, -1, 300);
	grl(2002, 301, 0, 301);
	grl(2002, 302, 0, 301);
	grl(2002, 1024, 0, 301);
	/* A base group that is not the user's own. */
	grl(4242, 300, -1, 300);
	grl(4242, 301, 0, 301);
	/* A base group that is also one of the supplementary groups. */
	grl(3001, 301, 0, 300);
	/* A group file that cannot be read. */
	unreadable();
	fflush(stdout);
	exit(bad);
}

int main(void) {
	char tmpl[] = "./cgo-pwgrp.XXXXXX", root[PATH_MAX], path[PATH_MAX + 64];
	char *grp;
	pid_t p;
	int st;

	setvbuf(stdout, NULL, _IOLBF, 0);
	printf("sizeof(uid_t) %zu, sizeof(gid_t) %zu, (uid_t)-1 < 0: %d, (gid_t)-1 < 0: %d\n", sizeof(uid_t),
	       sizeof(gid_t), (uid_t)-1 < 0, (gid_t)-1 < 0);
	if (sizeof(uid_t) != 4 || sizeof(gid_t) != 4 || !((uid_t)-1 < 0) || !((gid_t)-1 < 0))
		fail("uid_t and gid_t are signed 32-bit integers");
	printf("sysconf: _SC_GETPW_R_SIZE_MAX %ld, _SC_GETGR_R_SIZE_MAX %ld, _SC_NGROUPS_MAX %ld\n",
	       sysconf(_SC_GETPW_R_SIZE_MAX), sysconf(_SC_GETGR_R_SIZE_MAX), sysconf(_SC_NGROUPS_MAX));

	printf("\nthe system's files:\n");
	missing();
	small();

	printf("\nunder a changed root with its own etc/passwd and etc/group:\n");
	if (geteuid() != 0) {
		printf("not run: changing the root directory needs root\n");
		return bad;
	}
	if (mkdtemp(tmpl) == NULL || realpath(tmpl, root) == NULL) {
		perror("mkdtemp");
		return 1;
	}
	snprintf(path, sizeof path, "%s/etc", root);
	grp = groupfile();
	if (mkdir(path, 0755) != 0 || writefile(root, "etc/passwd", passwd) != 0 ||
	    writefile(root, "etc/group", grp) != 0) {
		perror("writing the files");
		bad = 1;
		goto out;
	}
	p = fork();
	if (p == 0) {
		if (chdir(root) != 0)
			_exit(2);
		chrooted();
	}
	if (p < 0 || waitpid(p, &st, 0) != p || !WIFEXITED(st) || WEXITSTATUS(st) != 0) {
		if (p > 0 && !(WIFEXITED(st) && WEXITSTATUS(st) == 1))
			printf("child under the changed root: %s %d\n", WIFEXITED(st) ? "exit status" : "signal",
			       WIFEXITED(st) ? WEXITSTATUS(st) : WTERMSIG(st));
		bad = 1;
	}
out:
	free(grp);
	snprintf(path, sizeof path, "%s/etc/passwd", root);
	unlink(path);
	snprintf(path, sizeof path, "%s/etc/group", root);
	unlink(path);
	snprintf(path, sizeof path, "%s/etc/group.off", root);
	unlink(path);
	snprintf(path, sizeof path, "%s/etc", root);
	rmdir(path);
	rmdir(root);
	return bad;
}
