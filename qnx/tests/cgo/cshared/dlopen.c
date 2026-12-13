/* A C program that does not link the Go library golib but loads it with
 * dlopen. A Go shared library on QNX reaches the current goroutine with
 * the initial-exec access to thread-local storage, which needs the
 * static storage that only the program and the libraries it links have
 * (qnx/tests/facts/cgo-init, lib-start). So dlopen cannot give a working
 * library, and the program shows how that is reported:
 *   - on x86_64 the loader refuses the library. dlopen returns NULL, the
 *     program prints the message of dlerror and exits with status 0.
 *   - on aarch64le the loader accepts the library. The start code of the
 *     Go runtime notices that it has no static storage, prints a message
 *     and ends the program with status 2, inside dlopen.
 * If dlopen returns a handle the program exits with status 1.
 * Usage: cshared-dlopen ./libgolib.so */
#include <dlfcn.h>
#include <stdio.h>

int main(int argc, char **argv) {
	if (argc != 2) {
		fprintf(stderr, "usage: %s LIBRARY\n", argv[0]);
		return 1;
	}
	setvbuf(stdout, NULL, _IOLBF, 0);
	printf("dlopen(\"%s\")\n", argv[1]);
	void *h = dlopen(argv[1], RTLD_NOW | RTLD_GLOBAL);
	if (h == NULL) {
		printf("dlopen returned NULL: %s\n", dlerror());
		return 0;
	}
	printf("FAIL: dlopen returned a handle\n");
	return 1;
}
