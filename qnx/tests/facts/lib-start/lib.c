/* Library of lib-start (see main.c). The file is compiled twice, with
 * probe.c: into a shared library that the executable links and into one
 * that main.c loads with dlopen. REC is the name of the record that the
 * init-array function fills, IEVAR the name of the thread-local variable
 * of this file, GDREAD the function of probe.c, and WAIT is 1 if the
 * function waits for its thread to run. */
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <unistd.h>

#include "rec.h"

extern uintptr_t __stack_chk_guard;

struct srec REC;

/* IEVAR is reached with the initial-exec access, which needs static
 * thread-local storage. With NO_IE the library has no such access. */
#ifndef NO_IE
__thread long IEVAR __attribute__((tls_model("initial-exec"))) = IE_VALUE;
#endif
long GDREAD(void);

void lib_start_handler(int sig) {}

/* loop is what a thread of the Go runtime does all the time: calls into
 * the C library, here from a frame that the compiler protects. */
static void *loop(void *arg) {
	while (!REC.stop) {
		char buf[64];
		snprintf(buf, sizeof buf, "%ld %s", REC.count, getenv("PATH") ? "p" : "");
		free(malloc(100 + buf[0]));
		usleep(1000);
		__atomic_add_fetch(&REC.count, 1, __ATOMIC_SEQ_CST);
	}
	return NULL;
}

__attribute__((constructor)) static void ctor(void) {
	REC.ran++;
	REC.guard = __stack_chk_guard;
	void *p = malloc(4096);
	REC.malloc_ok = p != NULL;
	free(p);
	pthread_key_create(&REC.key, NULL);
	pthread_setspecific(REC.key, &REC);
	signal(SIGUSR1, lib_start_handler);
#ifndef NO_IE
	REC.ie_value = IEVAR;
#if defined(__aarch64__)
	REC.ie_offset = (char *)&IEVAR - (char *)__builtin_thread_pointer();
#endif
#endif
	REC.gd_value = GDREAD();
	REC.thread_err = pthread_create(&REC.thread, NULL, loop, NULL);
	for (int i = 0; WAIT && REC.thread_err == 0 && i < 5000 && REC.count < 3; i++)
		usleep(1000);
	REC.count_at_return = REC.count;
}
