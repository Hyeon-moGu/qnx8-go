/* Facts about directory descriptors and union directories:
 *  - Without O_DIRECTORY, _readx(_IO_XTYPE_READDIR) works but fchdir
 *    fails.
 *  - With O_DIRECTORY, fchdir works but _readx and lseek fail (ENOSYS).
 *  - On a union directory ("/"), _readx returns fewer entries than the
 *    readdir of libc, which merges the lists of the resource managers. */
#include <dirent.h>
#include <errno.h>
#include <fcntl.h>
#include <stdio.h>
#include <string.h>
#include <sys/iomsg.h>
#include <unistd.h>

static const char *res(long r) { return r < 0 ? strerror(errno) : "ok"; }

/* Entries returned by _readx(_IO_XTYPE_READDIR) until it returns 0. */
static int readx_count(int fd) {
	char buf[8192];
	int n = 0;
	for (;;) {
		long r = _readx(fd, buf, sizeof buf, _IO_XTYPE_READDIR, NULL, 0);
		if (r <= 0)
			return r < 0 ? -1 : n;
		for (long off = 0; off < r;) {
			struct dirent *d = (struct dirent *)(buf + off);
			n++;
			off += d->d_reclen;
		}
	}
}

static int readdir_count(const char *path) {
	DIR *d = opendir(path);
	int n = 0;
	while (d && readdir(d))
		n++;
	if (d)
		closedir(d);
	return n;
}

int main(void) {
	const char *dir = "/data";
	char buf[512];
	int a = open(dir, O_RDONLY);
	printf("%s opened O_RDONLY:             _readx %s, fchdir %s\n", dir,
	       res(_readx(a, buf, sizeof buf, _IO_XTYPE_READDIR, NULL, 0)), res(fchdir(a)));
	int b = open(dir, O_RDONLY | O_DIRECTORY);
	printf("%s opened O_RDONLY|O_DIRECTORY: _readx %s, lseek %s, fchdir %s\n", dir,
	       res(_readx(b, buf, sizeof buf, _IO_XTYPE_READDIR, NULL, 0)),
	       res(lseek(b, 0, SEEK_SET)), res(fchdir(b)));
	int r = open("/", O_RDONLY);
	printf("union directory /: _readx returns %d entries, readdir %d\n",
	       readx_count(r), readdir_count("/"));
	return 0;
}
