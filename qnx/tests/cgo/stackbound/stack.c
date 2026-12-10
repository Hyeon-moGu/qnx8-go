#include <pthread.h>
#include <stdint.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/storage.h>

#include "_cgo_export.h"
#include "stack.h"

// x_cgo_getstackbound belongs to runtime/cgo (pthread_unix.c). The
// runtime calls it for the bounds of the g0 stack of the main thread and
// of a C thread that calls into Go.
extern void x_cgo_getstackbound(uintptr_t bounds[2]);

void view(struct view *v) {
	volatile char local;
	uintptr_t b[2];
	struct _thread_local_storage *tls = __tls();

	x_cgo_getstackbound(b);
	v->lo = b[0];
	v->hi = b[1];
	v->tlslo = (uintptr_t)tls->__stackaddr;
	v->tlshi = v->tlslo + tls->__stacksize;
	v->sp = (uintptr_t)&local;
	v->tid = (unsigned)pthread_self();
}

struct arg {
	int kind;
	struct view direct; // view() called on the thread from C
	void *given;        // the caller-supplied stack, if any
	size_t givensize;
};

static void *thread(void *p) {
	struct arg *a = p;

	view(&a->direct);
	goViews(a->kind);
	return NULL;
}

// run_thread starts a C thread of the given kind, which records its view
// and then calls goViews. The kinds are:
//   - 0: default attributes
//   - 1: pthread_attr_setstacksize 1 MB
//   - 2: a 256 KB stack of the caller's, set with pthread_attr_setstack
//
// It fills *direct and, for kind 2, *given and *givensize. It returns 0
// or the error of pthread_create.
int run_thread(int kind, struct view *direct, uintptr_t *given, size_t *givensize) {
	pthread_attr_t at;
	pthread_t t;
	struct arg a;
	int r;

	memset(&a, 0, sizeof a);
	a.kind = kind;
	pthread_attr_init(&at);
	if (kind == 1)
		pthread_attr_setstacksize(&at, 1024 * 1024);
	if (kind == 2) {
		a.givensize = 256 * 1024;
		a.given = mmap(NULL, a.givensize, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANON, -1, 0);
		pthread_attr_setstack(&at, a.given, a.givensize);
	}
	r = pthread_create(&t, &at, thread, &a);
	pthread_attr_destroy(&at);
	if (r != 0)
		return r;
	pthread_join(t, NULL);
	*direct = a.direct;
	*given = (uintptr_t)a.given;
	*givensize = a.givensize;
	if (a.given != NULL)
		munmap(a.given, a.givensize);
	return 0;
}
