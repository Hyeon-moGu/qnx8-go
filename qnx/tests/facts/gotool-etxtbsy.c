/* Fact: an executable written through a MAP_SHARED, PROT_WRITE mapping of
 * the file cannot be started for some time after munmap and close. The
 * start fails with ETXTBSY. The linker of Go writes its output that way
 * on the other Unix systems. A binary written so on QNX cannot be run
 * immediately, and the shell reports "sh: ./hello: Text file busy". The
 * linker on qnx therefore writes its output with write
 * (cmd/link/internal/ld/outbuf_nommap.go).
 *
 * The program copies the executable it runs from to a new file in the
 * current directory, in each of the ways below. It takes the path from
 * /proc/self/exefile. Then it starts the copy with posix_spawn every
 * 10 ms, until it starts or 5 s have passed. With the argument "child",
 * the copy exits 0 immediately. The program prints the error of the first
 * attempt, the number of failed attempts and the time until the start
 * worked. The ways:
 *  1. write(2) and close
 *  2. ftruncate, mmap(PROT_READ|PROT_WRITE, MAP_SHARED), memcpy, munmap
 *     and close, like the output buffer of cmd/link
 *  3. like 2, with msync(MS_SYNC) before munmap
 *  4. like 2, then rename to another name, because go build -o moves the
 *     file
 *  5. write(2) and close, then open O_RDWR, pwrite 8 bytes and close. The
 *     go command rewrites the build ID that way.
 *  6. write(2) and close, then mmap(PROT_READ, MAP_SHARED), munmap and
 *     close. The compiler and linker map their inputs read-only.
 * The program exits non-zero only if it cannot run its steps. */
#include <errno.h>
#include <fcntl.h>
#include <spawn.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/stat.h>
#include <sys/wait.h>
#include <time.h>
#include <unistd.h>

extern char **environ;

static char *img;
static size_t imglen;

static double now(void) {
	struct timespec t;
	clock_gettime(CLOCK_MONOTONIC, &t);
	return t.tv_sec + t.tv_nsec / 1e9;
}

static void die(const char *what) {
	printf("cannot run: %s: %s\n", what, strerror(errno));
	exit(1);
}

static const char *ename(int e) {
	static char buf[32];
	switch (e) {
	case 0: return "none";
	case ETXTBSY: return "ETXTBSY";
	case EACCES: return "EACCES";
	case ENOEXEC: return "ENOEXEC";
	case ENOENT: return "ENOENT";
	case EBUSY: return "EBUSY";
	case ENOMEM: return "ENOMEM";
	}
	snprintf(buf, sizeof buf, "errno %d", e);
	return buf;
}

static void loadself(void) {
	char path[1024];
	int fd = open("/proc/self/exefile", O_RDONLY);
	if (fd < 0)
		die("/proc/self/exefile");
	ssize_t n = read(fd, path, sizeof path - 1);
	close(fd);
	if (n <= 0)
		die("read /proc/self/exefile");
	while (n > 0 && (path[n - 1] == '\n' || path[n - 1] == 0))
		n--;
	path[n] = 0;
	fd = open(path, O_RDONLY);
	struct stat st;
	if (fd < 0 || fstat(fd, &st) < 0)
		die(path);
	imglen = st.st_size;
	img = malloc(imglen);
	for (size_t got = 0; got < imglen;) {
		ssize_t r = read(fd, img + got, imglen - got);
		if (r <= 0)
			die("read own executable");
		got += r;
	}
	close(fd);
}

static void writefile(const char *f) {
	int fd = open(f, O_WRONLY | O_CREAT | O_TRUNC, 0755);
	if (fd < 0)
		die(f);
	for (size_t done = 0; done < imglen;) {
		ssize_t r = write(fd, img + done, imglen - done);
		if (r <= 0)
			die("write");
		done += r;
	}
	close(fd);
}

static void mapfile(const char *f, int sync) {
	int fd = open(f, O_RDWR | O_CREAT | O_TRUNC, 0755);
	if (fd < 0 || ftruncate(fd, imglen) < 0)
		die(f);
	char *p = mmap(NULL, imglen, PROT_READ | PROT_WRITE, MAP_SHARED, fd, 0);
	if (p == MAP_FAILED)
		die("mmap");
	memcpy(p, img, imglen);
	if (sync && msync(p, imglen, MS_SYNC) < 0)
		die("msync");
	if (munmap(p, imglen) < 0)
		die("munmap");
	close(fd);
}

/* Start f until it works, and report. */
static void start(int step, const char *how, const char *f) {
	char *argv[] = {(char *)f, "child", NULL};
	int first = -1, fails = 0, e = 0;
	double t0 = now(), t;
	for (;;) {
		pid_t pid;
		e = posix_spawn(&pid, f, NULL, NULL, argv, environ);
		t = now() - t0;
		if (first < 0)
			first = e;
		if (e == 0) {
			int st;
			while (waitpid(pid, &st, 0) < 0 && errno == EINTR)
				;
			break;
		}
		fails++;
		if (t > 5)
			break;
		usleep(10000);
	}
	if (e == 0)
		printf("%d. %s: first posix_spawn: %s; %d failed attempts; started after %.0f ms\n", step, how,
		       first == 0 ? "ok" : ename(first), fails, t * 1e3);
	else
		printf("%d. %s: first posix_spawn: %s; still failing with %s after %d attempts and %.0f ms\n", step, how,
		       ename(first), ename(e), fails, t * 1e3);
}

int main(int argc, char **argv) {
	if (argc > 1 && strcmp(argv[1], "child") == 0)
		return 0;
	setvbuf(stdout, NULL, _IOLBF, 0);
	loadself();
	printf("executable of %zu bytes copied in six ways, then started with posix_spawn every 10 ms\n", imglen);

	writefile("etx1");
	start(1, "write, close", "./etx1");

	mapfile("etx2", 0);
	start(2, "ftruncate, mmap(PROT_READ|PROT_WRITE, MAP_SHARED), memcpy, munmap, close", "./etx2");

	mapfile("etx3", 1);
	start(3, "as 2 with msync(MS_SYNC) before munmap", "./etx3");

	mapfile("etx4", 0);
	if (rename("etx4", "etx4b") < 0)
		die("rename");
	start(4, "as 2, then rename", "./etx4b");

	writefile("etx5");
	int fd = open("etx5", O_RDWR);
	if (fd < 0 || pwrite(fd, img + 64, 8, 64) != 8)
		die("pwrite");
	close(fd);
	start(5, "write, close, open O_RDWR, pwrite 8 bytes, close", "./etx5");

	writefile("etx6");
	fd = open("etx6", O_RDONLY);
	char *p = fd < 0 ? MAP_FAILED : mmap(NULL, imglen, PROT_READ, MAP_SHARED, fd, 0);
	if (p == MAP_FAILED)
		die("mmap read-only");
	munmap(p, imglen);
	close(fd);
	start(6, "write, close, mmap(PROT_READ, MAP_SHARED), munmap, close", "./etx6");

	unlink("etx1");
	unlink("etx2");
	unlink("etx3");
	unlink("etx4b");
	unlink("etx5");
	unlink("etx6");
	return 0;
}
