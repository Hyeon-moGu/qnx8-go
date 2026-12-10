/* Facts about the pseudo-terminal functions of the libc of QNX. Go's
 * internal/testpty calls them through libc, as it does on darwin, to give
 * TestCopyFromTTY of net a terminal. The program also shows what /dev/tty
 * does in a process without a controlling terminal, for TestTTYClose of
 * os and TestForeground of syscall.
 *  1. posix_openpt(O_RDWR|O_NOCTTY) returns a master descriptor.
 *  2. grantpt and unlockpt succeed on it. The step shows their return
 *     values.
 *  3. ptsname names the slave. ptsname_r returns 0 and the same name.
 *  4. ptsname_r with a buffer that is too small, and on a descriptor that
 *     is not a pty. The step shows the return value and errno. That is,
 *     it shows whether ptsname_r reports errors as -1 with errno, as the
 *     libc calls of Go expect, or returns the error.
 *  5. the slave opens blocking, and a line written to the master is read
 *     from the slave.
 *  6. after the master is closed, a read on the slave returns 0 (end of
 *     file) or an error.
 *  7. open("/dev/tty") in this process, which has no controlling terminal
 *     when sshd starts it without a pty. The result depends on how the
 *     program is started. facts-check.sh runs ./pty without one. */
#include <errno.h>
#include <fcntl.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

#define E(x) {x, #x}
static const struct {
	int e;
	const char *name;
} errs[] = {E(EPERM), E(ENOENT), E(EIO), E(ENXIO), E(EBADF), E(EAGAIN), E(EACCES), E(EINVAL),
	    E(ENOTTY), E(ERANGE), E(EOVERFLOW), E(ENOSYS), E(EOPNOTSUPP), E(ENOTSUP)};

static const char *ename(int e) {
	static char buf[32];
	for (size_t i = 0; i < sizeof errs / sizeof errs[0]; i++)
		if (errs[i].e == e)
			return errs[i].name;
	snprintf(buf, sizeof buf, "errno %d", e);
	return buf;
}

int main(void) {
	int m = posix_openpt(O_RDWR | O_NOCTTY);
	if (m < 0) {
		printf("1. posix_openpt: -1, %s\n", ename(errno));
		return 1;
	}
	printf("1. posix_openpt(O_RDWR|O_NOCTTY) = descriptor %d\n", m);

	int g = grantpt(m), ge = errno;
	int u = unlockpt(m), ue = errno;
	printf("2. grantpt = %d%s%s, unlockpt = %d%s%s\n", g, g ? ", " : "", g ? ename(ge) : "", u,
	       u ? ", " : "", u ? ename(ue) : "");

	char *p = ptsname(m);
	char name[256];
	snprintf(name, sizeof name, "%s", p ? p : "(null)");
	char buf[256];
	memset(buf, 0, sizeof buf);
	int r = ptsname_r(m, buf, sizeof buf);
	printf("3. ptsname = \"%s\"; ptsname_r(256-byte buffer) = %d, \"%s\"\n", name, r, buf);

	char small[4];
	errno = 0;
	r = ptsname_r(m, small, sizeof small);
	int e1 = errno;
	int pfd[2];
	pipe(pfd);
	errno = 0;
	int r2 = ptsname_r(pfd[0], buf, sizeof buf);
	int e2 = errno;
	close(pfd[0]);
	close(pfd[1]);
	printf("4. ptsname_r(4-byte buffer) = %d, errno %s; ptsname_r(pipe) = %d, errno %s\n", r,
	       e1 ? ename(e1) : "0", r2, e2 ? ename(e2) : "0");

	int s = open(name, O_RDWR | O_NOCTTY);
	if (s < 0) {
		printf("5. open(\"%s\") failed: %s\n", name, ename(errno));
		return 1;
	}
	int fl = fcntl(s, F_GETFL);
	const char line[] = "data\n";
	ssize_t w = write(m, line, sizeof line - 1);
	char in[16];
	ssize_t n = read(s, in, sizeof in);
	printf("5. slave opened %s; wrote %zd bytes to the master, read %zd from the slave: %s\n",
	       (fl & O_NONBLOCK) ? "non-blocking" : "blocking", w, n,
	       n == (ssize_t)(sizeof line - 1) && memcmp(in, line, n) == 0 ? "the same line" : "different");

	close(m);
	errno = 0;
	n = read(s, in, sizeof in);
	printf("6. read on the slave after the master is closed = %zd%s%s\n", n, n < 0 ? ", " : "",
	       n < 0 ? ename(errno) : "");
	close(s);

	int t = open("/dev/tty", O_RDWR);
	printf("7. open(\"/dev/tty\") = %s\n", t >= 0 ? "ok" : ename(errno));
	if (t >= 0)
		close(t);
	return 0;
}
