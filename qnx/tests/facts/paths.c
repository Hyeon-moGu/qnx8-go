/* Facts:
 *   - ".." is resolved textually before symlinks.
 *   - PATH_MAX is 1024.
 *   - /proc/self/exefile is a regular file that holds the path of the
 *     executable.
 *   - /dev/urandom is readable.
 * The program works in a scratch directory under /tmp. */
#include <fcntl.h>
#include <limits.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <unistd.h>

static void put(const char *path, const char *s) {
	int fd = open(path, O_CREAT | O_TRUNC | O_WRONLY, 0644);
	write(fd, s, strlen(s));
	close(fd);
}

int main(void) {
	char d[] = "/tmp/pathsXXXXXX", buf[PATH_MAX];
	if (!mkdtemp(d) || chdir(d) < 0)
		return 1;

	/* a is a symlink to b/c. "a/../x" is "x" if ".." is textual, and
	 * "b/x" otherwise. */
	mkdir("b", 0755);
	mkdir("b/c", 0755);
	symlink("b/c", "a");
	put("x", "x");
	put("b/x", "b/x");
	int fd = open("a/../x", O_RDONLY);
	int n = fd < 0 ? 0 : read(fd, buf, 3);
	close(fd);
	printf("open(\"a/../x\") with a -> b/c opens \"%.*s\" (x: \"..\" textual, b/x: after the symlink)\n",
	       n < 0 ? 0 : n, buf);
	unlink("a");
	unlink("x");
	unlink("b/x");
	rmdir("b/c");
	rmdir("b");
	chdir("/");
	rmdir(d);

	printf("PATH_MAX %d\n", PATH_MAX);

	struct stat st;
	lstat("/proc/self/exefile", &st);
	fd = open("/proc/self/exefile", O_RDONLY);
	n = read(fd, buf, sizeof buf - 1);
	buf[n > 0 ? n : 0] = 0;
	close(fd);
	printf("/proc/self/exefile: %s containing \"%s\"\n",
	       S_ISREG(st.st_mode) ? "regular file" : S_ISLNK(st.st_mode) ? "symlink" : "other", buf);

	fd = open("/dev/urandom", O_RDONLY);
	printf("/dev/urandom: read returned %ld bytes\n", (long)read(fd, buf, 32));
	return 0;
}
