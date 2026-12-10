// C side of the callback program. Each function calls back into the Go
// functions exported in main.go, on the thread it runs on.

#include <pthread.h>
#include <stdlib.h>
#include <string.h>

#include "_cgo_export.h"

// sumvia returns the sum of goAdd(i, 1) for i < n.
long sumvia(int n) {
	long s = 0;
	int i;

	for (i = 0; i < n; i++)
		s += goAdd(i, 1);
	return s;
}

// allocvia calls goAlloc(i, gcEvery) for i < n and returns the sum of the
// results.
long allocvia(int n, int gcEvery) {
	long s = 0;
	int i;

	for (i = 0; i < n; i++)
		s += goAlloc(i, gcEvery);
	return s;
}

// fact returns n! and computes (n-1)! through goFact, which calls fact
// again. Go and C frames alternate n times.
long fact(int n) {
	if (n <= 1)
		return 1;
	return n * goFact(n - 1);
}

// cthread returns the calling thread's ID.
unsigned long cthread(void) {
	return (unsigned long)pthread_self();
}

// samethread reports whether the Go callback goThread ran on this thread.
int samethread(void) {
	return goThread() == (unsigned long)pthread_self();
}

// deep returns goDeep(n), which grows the goroutine's stack.
long deep(int n) {
	return goDeep(n);
}

// greet passes s to Go and returns 1 if Go's answer, a string allocated
// with malloc, is "hello, " followed by s.
int greet(const char *s) {
	char *r = goGreet((char *)s);
	int ok = r != NULL && strncmp(r, "hello, ", 7) == 0 && strcmp(r + 7, s) == 0;

	free(r);
	return ok;
}
