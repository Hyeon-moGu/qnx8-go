/* O_NOSYMLINK facts for os.Root on QNX OS 8.0.
 *
 * <fcntl.h> defines O_NOSYMLINK, a flag for open that refuses a path
 * with a symbolic link in it. A directory descriptor opened with
 * O_DIRECTORY follows its name (dirfdname.c). The question is whether an
 * openat through such a descriptor with O_NOSYMLINK fails once a
 * directory on the way was replaced by a symbolic link. If it does, the
 * opens of os.Root cannot be led out of the root.
 *
 * Run in an empty directory on a qnx6 file system, once reached by a
 * name without symbolic links (/data/var/tmp/x) and once through one
 * (/tmp/x, /tmp is a link). Every line starts with the step number. */
#include <errno.h>
#include <fcntl.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <unistd.h>

static void put(const char *path, const char *text) {
	int fd = open(path, O_CREAT | O_TRUNC | O_WRONLY, 0644);
	if (fd < 0 || write(fd, text, strlen(text)) < 0) {
		printf("setup: %s: %s\n", path, strerror(errno));
		exit(2);
	}
	close(fd);
}

/* show prints what an open gave: the contents, or the error. */
static void show(const char *step, const char *what, int fd) {
	char buf[64];
	if (fd < 0) {
		printf("%s %s: error %d (%s)\n", step, what, errno, strerror(errno));
		return;
	}
	ssize_t n = read(fd, buf, sizeof buf - 1);
	if (n < 0) {
		printf("%s %s: opened, read error %d (%s)\n", step, what, errno, strerror(errno));
	} else {
		buf[n] = 0;
		printf("%s %s: opened, contents \"%s\"\n", step, what, buf);
	}
	close(fd);
}

static void showdir(const char *step, const char *what, int fd) {
	if (fd < 0) {
		printf("%s %s: error %d (%s)\n", step, what, errno, strerror(errno));
		return;
	}
	show(step, what, openat(fd, "f", O_RDONLY));
	close(fd);
}

static void setup(void) {
	mkdir("ns_in", 0755);
	mkdir("ns_in/sub", 0755);
	mkdir("ns_out", 0755);
	mkdir("ns_out/sub", 0755);
	put("ns_in/f", "inside");
	put("ns_in/sub/f", "inside-sub");
	put("ns_out/f", "outside");
	put("ns_out/sub/f", "outside-sub");
}

static void cleanup(void) {
	system("rm -rf ns_in ns_in.real ns_out ns_link ns_self");
}

int main(void) {
	char cwd[1024];
	setvbuf(stdout, NULL, _IONBF, 0);
	static char start[1024];
	if (getcwd(start, sizeof start) == NULL) {
		printf("0.1 getcwd: %s\n", strerror(errno));
		return 2;
	}
	printf("0.1 cwd as getcwd reports it: %s\n", start);
	cleanup();
	setup();
	symlink("ns_out", "ns_link");
	symlink("../ns_out/f", "ns_in/flink");
	symlink(".", "ns_self");

	/* 1: plain open. */
	show("1.1", "open(ns_in/f, NOSYMLINK), no link on the way", open("ns_in/f", O_RDONLY | O_NOSYMLINK));
	show("1.2", "open(ns_link/f), control", open("ns_link/f", O_RDONLY));
	show("1.3", "open(ns_link/f, NOSYMLINK), link in the middle", open("ns_link/f", O_RDONLY | O_NOSYMLINK));
	show("1.4", "open(ns_in/flink, NOSYMLINK), link at the end", open("ns_in/flink", O_RDONLY | O_NOSYMLINK));
	show("1.5", "open(ns_in/flink, NOFOLLOW), control", open("ns_in/flink", O_RDONLY | O_NOFOLLOW));
	showdir("1.6", "open(ns_link, DIRECTORY|NOSYMLINK) then f", open("ns_link", O_RDONLY | O_DIRECTORY | O_NOSYMLINK));
	show("1.7", "open(ns_in/sub/../f, NOSYMLINK), dot-dot", open("ns_in/sub/../f", O_RDONLY | O_NOSYMLINK));

	/* 2: the directory of a descriptor is replaced by a link. */
	int dfd = open("ns_in", O_RDONLY | O_DIRECTORY);
	if (dfd < 0) {
		printf("2.0 open(ns_in, DIRECTORY): %s\n", strerror(errno));
		return 2;
	}
	show("2.1", "openat(dfd, f, NOSYMLINK) before the swap", openat(dfd, "f", O_RDONLY | O_NOSYMLINK));
	rename("ns_in", "ns_in.real");
	symlink("ns_out", "ns_in");
	show("2.2", "openat(dfd, f) after the swap, control (dirfdname.c: outside)", openat(dfd, "f", O_RDONLY));
	show("2.3", "openat(dfd, f, NOSYMLINK) after the swap  <== the question", openat(dfd, "f", O_RDONLY | O_NOSYMLINK));
	int nfd = openat(dfd, "new", O_CREAT | O_EXCL | O_WRONLY | O_NOSYMLINK, 0644);
	printf("2.4 openat(dfd, new, CREAT|EXCL|NOSYMLINK) after the swap: %s, ns_out/new %s\n",
	       nfd < 0 ? strerror(errno) : "created",
	       access("ns_out/new", F_OK) == 0 ? "EXISTS (created outside)" : "does not exist");
	if (nfd >= 0)
		close(nfd);
	showdir("2.5", "openat(dfd, sub, DIRECTORY|NOFOLLOW|NOSYMLINK) after the swap, then f",
	        openat(dfd, "sub", O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_NOSYMLINK));
	struct stat a, b;
	if (fstatat(dfd, "f", &a, AT_SYMLINK_NOFOLLOW) == 0 && stat("ns_out/f", &b) == 0)
		printf("2.6 fstatat(dfd, f) after the swap, control: reports %s\n",
		       a.st_ino == b.st_ino ? "the outside file (no flag can prevent it)" : "another file");
	else
		printf("2.6 fstatat(dfd, f) after the swap: %s\n", strerror(errno));
	unlink("ns_in");
	rename("ns_in.real", "ns_in");
	show("2.7", "openat(dfd, f, NOSYMLINK) after the name is back", openat(dfd, "f", O_RDONLY | O_NOSYMLINK));

	/* 3: a directory below is replaced by a link. */
	int sfd = openat(dfd, "sub", O_RDONLY | O_DIRECTORY | O_NOFOLLOW);
	rename("ns_in/sub", "ns_in/sub.real");
	symlink("../ns_out/sub", "ns_in/sub");
	show("3.1", "openat(sfd, f) after sub became a link, control", openat(sfd, "f", O_RDONLY));
	show("3.2", "openat(sfd, f, NOSYMLINK) after sub became a link  <== the question", openat(sfd, "f", O_RDONLY | O_NOSYMLINK));
	unlink("ns_in/sub");
	rename("ns_in/sub.real", "ns_in/sub");
	close(sfd);
	close(dfd);

	/* 4: a descriptor opened by a name that had a link in it from the
	 * start. If 4.1 fails, the descriptor keeps the name as given and a
	 * Root must be opened by a name without links. */
	dfd = open("ns_self/ns_in", O_RDONLY | O_DIRECTORY);
	show("4.1", "dfd opened as ns_self/ns_in (ns_self -> .), openat(dfd, f, NOSYMLINK)",
	     dfd < 0 ? -1 : openat(dfd, "f", O_RDONLY | O_NOSYMLINK));
	if (dfd >= 0)
		close(dfd);
	if (chdir("ns_self/ns_in") == 0) {
		show("4.2", "after chdir(ns_self/ns_in), open(f, NOSYMLINK)", open("f", O_RDONLY | O_NOSYMLINK));
		printf("4.3 getcwd after that chdir: %s\n", getcwd(cwd, sizeof cwd) ? cwd : "?");
		/* Back by the name of the start: ".." is resolved in the
		 * text of the working directory's name. */
		if (chdir(start) != 0) {
			printf("4.4 chdir back to %s: %s\n", start, strerror(errno));
			return 2;
		}
	}
	/* The last question is answered by running the program from /tmp/x: line 0.1 and
	 * steps 1.1 and 2.1 show whether a link in the working directory's
	 * own name makes O_NOSYMLINK fail. */

	cleanup();
	return 0;
}
