/* Facts about what a directory descriptor stands for after the name it
 * was opened by is given to something else.
 *
 * Go's os.Root keeps a descriptor of its directory and reaches every file
 * through openat and the other *at() calls. Go's os.Root expects such a
 * descriptor to stay with the directory. This program shows what QNX OS
 * 8.0 does and what fstat on the descriptor reports, because that is what
 * os.Root on qnx compares before each operation.
 *
 * Every step starts from the same files in the current directory and
 * removes them again:
 *   dn_a/f      contains "a"       dn_a/sub/f  contains "a-sub"
 *   dn_b/f      contains "b"       dn_b/sub/f  contains "b-sub"
 *
 * Descriptors:
 *   dfd  open("dn_a", O_RDONLY|O_DIRECTORY), the kind the *at() calls take
 *   rfd  open("dn_a", O_RDONLY), the kind that lists entries
 *   sfd  openat(dfd, "sub", O_RDONLY|O_DIRECTORY|O_NOFOLLOW)
 *
 * A directory is named by what it was at the start: "dn_a", "dn_b",
 * "dn_a/sub", "dn_b/sub". "another" is any other file. */
#include <errno.h>
#include <fcntl.h>
#include <stdio.h>
#include <string.h>
#include <sys/stat.h>
#include <unistd.h>

static struct {
	const char *name;
	dev_t dev;
	ino_t ino;
} ids[4];

static void put(const char *path, const char *text) {
	int fd = open(path, O_CREAT | O_TRUNC | O_WRONLY, 0644);
	if (fd < 0) {
		printf("setup: open %s: %s\n", path, strerror(errno));
		return;
	}
	write(fd, text, strlen(text));
	close(fd);
}

static void wipe(void) {
	static const char *files[] = {"dn_a/sub/f", "dn_a/f", "dn_b/sub/f", "dn_b/f", "dn_c/sub/f", "dn_c/f"};
	static const char *dirs[] = {"dn_a/sub", "dn_b/sub", "dn_c/sub", "dn_a", "dn_b", "dn_c"};
	for (size_t i = 0; i < sizeof files / sizeof files[0]; i++)
		unlink(files[i]);
	unlink("dn_a"); /* when it is a symbolic link */
	for (size_t i = 0; i < sizeof dirs / sizeof dirs[0]; i++)
		rmdir(dirs[i]);
}

static void setup(void) {
	static const char *names[] = {"dn_a", "dn_b", "dn_a/sub", "dn_b/sub"};
	struct stat st;
	wipe();
	mkdir("dn_a", 0755);
	mkdir("dn_b", 0755);
	mkdir("dn_a/sub", 0755);
	mkdir("dn_b/sub", 0755);
	put("dn_a/f", "a");
	put("dn_b/f", "b");
	put("dn_a/sub/f", "a-sub");
	put("dn_b/sub/f", "b-sub");
	for (int i = 0; i < 4; i++) {
		ids[i].name = names[i];
		if (stat(names[i], &st) != 0) {
			printf("setup: stat %s: %s\n", names[i], strerror(errno));
			continue;
		}
		ids[i].dev = st.st_dev;
		ids[i].ino = st.st_ino;
	}
}

/* what fstat(fd) reports */
static const char *who(int fd) {
	static char buf[64];
	struct stat st;
	if (fstat(fd, &st) != 0) {
		snprintf(buf, sizeof buf, "fails, %s", strerror(errno));
		return buf;
	}
	for (int i = 0; i < 4; i++)
		if (ids[i].dev == st.st_dev && ids[i].ino == st.st_ino)
			return ids[i].name;
	return "another";
}

/* what openat(fd, "f") reads */
static const char *reads(int fd) {
	static char buf[64];
	char text[16];
	int f = openat(fd, "f", O_RDONLY);
	if (f < 0) {
		snprintf(buf, sizeof buf, "fails, %s", strerror(errno));
		return buf;
	}
	ssize_t n = read(f, text, sizeof text - 1);
	close(f);
	if (n < 0)
		n = 0;
	text[n] = 0;
	snprintf(buf, sizeof buf, "reads \"%s\"", text);
	return buf;
}

static void show(const char *when, int dfd, int rfd, int sfd) {
	printf("%s:\n", when);
	printf("  fstat(dfd) reports %s", who(dfd));
	printf(", openat(dfd, \"f\") %s\n", reads(dfd));
	printf("  fstat(rfd) reports %s\n", who(rfd));
	if (sfd >= 0) {
		printf("  fstat(sfd) reports %s", who(sfd));
		printf(", openat(sfd, \"f\") %s\n", reads(sfd));
	}
}

static void step(const char *what, int rc) {
	if (rc != 0)
		printf("%s: %s\n", what, strerror(errno));
}

int main(void) {
	int dfd, rfd, sfd;

	/* 1. the directory gets another name, then the name gets another
	 * directory */
	setup();
	dfd = open("dn_a", O_RDONLY | O_DIRECTORY);
	rfd = open("dn_a", O_RDONLY);
	sfd = openat(dfd, "sub", O_RDONLY | O_DIRECTORY | O_NOFOLLOW);
	if (dfd < 0 || rfd < 0 || sfd < 0) {
		printf("1. open: dfd %d rfd %d sfd %d: %s\n", dfd, rfd, sfd, strerror(errno));
		return 1;
	}
	show("1. nothing renamed", dfd, rfd, sfd);
	step("rename dn_a dn_c", rename("dn_a", "dn_c"));
	show("1. after rename(\"dn_a\", \"dn_c\")", dfd, rfd, sfd);
	step("rename dn_b dn_a", rename("dn_b", "dn_a"));
	show("1. after rename(\"dn_b\", \"dn_a\") as well", dfd, rfd, sfd);
	close(dfd);
	close(rfd);
	close(sfd);

	/* 2. the name becomes a symbolic link to another directory */
	setup();
	dfd = open("dn_a", O_RDONLY | O_DIRECTORY);
	rfd = open("dn_a", O_RDONLY);
	sfd = openat(dfd, "sub", O_RDONLY | O_DIRECTORY | O_NOFOLLOW);
	if (dfd < 0 || rfd < 0 || sfd < 0) {
		printf("2. open: dfd %d rfd %d sfd %d: %s\n", dfd, rfd, sfd, strerror(errno));
		return 1;
	}
	step("rename dn_a dn_c", rename("dn_a", "dn_c"));
	step("symlink dn_b dn_a", symlink("dn_b", "dn_a"));
	show("2. after rename(\"dn_a\", \"dn_c\") and symlink(\"dn_b\", \"dn_a\")", dfd, rfd, sfd);
	close(dfd);
	close(rfd);
	close(sfd);

	/* 3. the directory is removed and made again while only dfd is open,
	 * then the same while rfd is open too */
	for (int hold = 0; hold < 2; hold++) {
		struct stat st;
		setup();
		dfd = open("dn_a", O_RDONLY | O_DIRECTORY);
		rfd = hold ? open("dn_a", O_RDONLY) : -1;
		unlink("dn_a/sub/f");
		unlink("dn_a/f");
		step("rmdir dn_a/sub", rmdir("dn_a/sub"));
		printf("3. %s: rmdir(\"dn_a\") ", hold ? "dfd and rfd open" : "only dfd open");
		if (rmdir("dn_a") != 0) {
			printf("fails, %s\n", strerror(errno));
		} else {
			printf("ok");
			step(", mkdir dn_a", mkdir("dn_a", 0755));
			if (stat("dn_a", &st) != 0)
				printf(", stat: %s\n", strerror(errno));
			else
				printf(", the new dn_a has %s inode number, fstat(dfd) reports %s\n",
				       st.st_dev == ids[0].dev && st.st_ino == ids[0].ino ? "the same" : "another", who(dfd));
		}
		if (rfd >= 0) {
			printf("   fstat(rfd) %s\n", fstat(rfd, &st) != 0 ? strerror(errno)
			       : st.st_dev == ids[0].dev && st.st_ino == ids[0].ino ? "reports the inode number of the removed dn_a"
			       : "reports another inode number");
			close(rfd);
		}
		close(dfd);
	}

	/* 4. do the two kinds of descriptor report the same file for
	 * directories that a file system does not serve alone */
	static const char *special[] = {"/", "/dev", "/dev/shmem", "/proc", "/proc/self", "/tmp", "/data", "/system", "/usr", "."};
	for (size_t i = 0; i < sizeof special / sizeof special[0]; i++) {
		struct stat a, b, c;
		dfd = open(special[i], O_RDONLY | O_DIRECTORY);
		rfd = open(special[i], O_RDONLY);
		printf("4. %s: ", special[i]);
		if (dfd < 0 || rfd < 0) {
			printf("open dfd %d rfd %d: %s\n", dfd, rfd, strerror(errno));
		} else if (fstat(dfd, &a) != 0 || fstat(rfd, &b) != 0) {
			printf("fstat: %s\n", strerror(errno));
		} else {
			int h = openat(dfd, ".", O_RDONLY);
			int same = h >= 0 && fstat(h, &c) == 0 && c.st_dev == b.st_dev && c.st_ino == b.st_ino;
			printf("fstat(dfd) and fstat(rfd) report %s, openat(dfd, \".\", O_RDONLY) %s\n",
			       a.st_dev == b.st_dev && a.st_ino == b.st_ino ? "the same file" : "different files",
			       h < 0 ? strerror(errno) : same ? "gives the file of rfd" : "gives another file");
			if (h >= 0)
				close(h);
		}
		if (dfd >= 0)
			close(dfd);
		if (rfd >= 0)
			close(rfd);
	}

	wipe();
	return 0;
}
