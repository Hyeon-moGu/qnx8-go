/* Facts for the c-shared build mode of Go: what a shared library can do
 * from its init-array function, which the loader runs before the entry
 * point of the program when the program links the library, and inside
 * dlopen otherwise. The Go runtime starts there. It creates a thread that
 * runs beside the rest of the start of the program.
 *  - In a library that the executable links, the function runs once,
 *    before main. malloc works. A thread that it creates runs at once,
 *    before the function returns, and goes on running through the start
 *    of the program and in main.
 *  - The start file crt1.o calls _init_libc after that. The call changes
 *    nothing that such a thread relies on: the guard value of the stack
 *    protector (__stack_chk_guard) is set before the function runs and
 *    is the same in main, the thread returns from protected frames that
 *    it entered before main, a pthread key keeps its value and a signal
 *    handler stays installed.
 *  - A linked library has static thread-local storage: its variable
 *    that is reached with the initial-exec access reads its initial
 *    value, as does the one reached with the general-dynamic access.
 *  - In a library loaded with dlopen the function runs inside dlopen and
 *    its thread runs too. A variable reached with the general-dynamic
 *    access reads its initial value. But the library has no static
 *    thread-local storage. On x86_64 the loader refuses a library with
 *    an initial-exec access (see cgo-init), so the copy for dlopen is
 *    built there without one. On aarch64le the loader accepts the
 *    library, and the initial-exec access does not read the variable's
 *    value. The offset that this access adds to the thread pointer is
 *    then the offset of the variable in the thread-local segment of the
 *    library, a number below 16. In a linked library it is 16 or more,
 *    because static thread-local storage begins 16 bytes after the
 *    thread pointer (tls.c). So a library can tell from that offset that
 *    it was loaded with dlopen and must not use the initial-exec access.
 * The program exits 1 when an observation differs from these facts. */
#include <dlfcn.h>
#include <signal.h>
#include <stdio.h>
#include <string.h>
#include <unistd.h>

#include "rec.h"

extern uintptr_t __stack_chk_guard;
extern struct srec dep_rec;
void lib_start_handler(int sig);

static int bad;

static void fail(const char *what) {
	printf("  FACT DIFFERS: %s\n", what);
	bad = 1;
}

/* running reports how many iterations the thread of r makes in 100 ms. */
static long running(struct srec *r) {
	long c0 = r->count;
	usleep(100 * 1000);
	return r->count - c0;
}

static const char *reads(int ok) { return ok ? "reads" : "does not read"; }

int main(void) {
	struct srec *r = &dep_rec;
	printf("library that the executable links:\n");
	printf("  init-array function ran %d time(s) before main, malloc %s\n", r->ran, r->malloc_ok ? "worked" : "failed");
	if (r->ran != 1 || !r->malloc_ok)
		fail("the function did not run once, or malloc failed");
	long n = running(r);
	printf("  its thread made %ld iterations before the function returned and %ld in 100 ms of main\n", r->count_at_return, n);
	if (r->thread_err != 0 || r->count_at_return < 3 || n < 3)
		fail("the thread did not run before main and in main");
	printf("  __stack_chk_guard was %s in the function and is %s in main\n", r->guard ? "set" : "zero",
	       r->guard == __stack_chk_guard ? "the same" : "ANOTHER VALUE");
	if (r->guard == 0 || r->guard != __stack_chk_guard)
		fail("the stack protector guard changed after the function ran");
	void *h = (void *)signal(SIGUSR1, SIG_DFL);
	printf("  the pthread key of the function has %s in main, its SIGUSR1 handler is %s\n",
	       pthread_getspecific(r->key) == r ? "its value" : "ANOTHER VALUE",
	       h == (void *)lib_start_handler ? "installed" : "NOT installed");
	if (pthread_getspecific(r->key) != r || h != (void *)lib_start_handler)
		fail("a key value or a handler did not survive the start of the program");
	printf("  thread-local variables: the initial-exec access %s the initial value, the general-dynamic access %s it\n",
	       reads(r->ie_value == IE_VALUE), reads(r->gd_value == GD_VALUE));
	if (r->ie_value != IE_VALUE || r->gd_value != GD_VALUE)
		fail("the linked library has no static thread-local storage");
#if defined(__aarch64__)
	printf("  the initial-exec access adds %ld to the thread pointer\n", r->ie_offset);
	if (r->ie_offset < 16)
		fail("the offset of static thread-local storage is below 16");
#endif
	r->stop = 1;
	pthread_join(r->thread, NULL);

	printf("library loaded with dlopen:\n");
	void *dl = dlopen("libstartdl.so", RTLD_NOW);
	if (!dl) {
		printf("  dlopen: %s\n", dlerror());
		fail("dlopen failed");
	} else {
		r = dlsym(dl, "dl_rec");
		printf("  init-array function ran %d time(s) inside dlopen, malloc %s\n", r->ran, r->malloc_ok ? "worked" : "failed");
		n = running(r);
		printf("  its thread made %ld iterations in 100 ms after dlopen returned\n", n);
		if (r->ran != 1 || !r->malloc_ok || r->thread_err != 0 || n < 3)
			fail("the function or its thread did not run");
#if defined(__x86_64__)
		printf("  thread-local variables: the general-dynamic access %s the initial value. The library has no initial-exec access, which the loader refuses (cgo-init)\n",
		       reads(r->gd_value == GD_VALUE));
#else
		printf("  thread-local variables: the initial-exec access %s the initial value, the general-dynamic access %s it\n",
		       reads(r->ie_value == IE_VALUE), reads(r->gd_value == GD_VALUE));
		if (r->ie_value == IE_VALUE)
			fail("the library loaded with dlopen has static thread-local storage");
		printf("  the initial-exec access adds %ld to the thread pointer\n", r->ie_offset);
		if (r->ie_offset < 0 || r->ie_offset >= 16)
			fail("the offset is not below 16");
#endif
		if (r->gd_value != GD_VALUE)
			fail("the general-dynamic access did not read the initial value");
		r->stop = 1;
		pthread_join(r->thread, NULL);
	}
	printf("%s\n", bad ? "result: an observation differs from the stated facts" : "result: as stated");
	return bad;
}
