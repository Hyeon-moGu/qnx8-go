/* Store-buffering litmus test with sequentially consistent atomics:
 *
 *	thread A: x = 1; r1 = y        thread B: y = 1; r2 = x
 *
 * Under sequential consistency r1 == 0 && r2 == 0 is impossible. On
 * aarch64, gcc compiles __ATOMIC_SEQ_CST stores and loads to STLR and
 * LDAR, like atomic.Store and atomic.Load of Go. The architecture
 * guarantees not to reorder them. The program checks the platform, not
 * Go. The tests TestStoreLoadSeqCst* of sync/atomic fail on the emulated
 * aarch64 target. The program prints how many of its ROUNDS rounds show
 * the forbidden outcome. */
#include <pthread.h>
#include <stdio.h>
#include <stdlib.h>

#define ROUNDS 200000

static volatile int x, y, r1, r2;
static volatile int go_a, go_b, done_a, done_b;

static void *a(void *arg) {
	(void)arg;
	for (int i = 1; i <= ROUNDS; i++) {
		while (__atomic_load_n(&go_a, __ATOMIC_ACQUIRE) != i)
			;
		__atomic_store_n(&x, 1, __ATOMIC_SEQ_CST);
		r1 = __atomic_load_n(&y, __ATOMIC_SEQ_CST);
		__atomic_store_n(&done_a, i, __ATOMIC_RELEASE);
	}
	return NULL;
}

static void *b(void *arg) {
	(void)arg;
	for (int i = 1; i <= ROUNDS; i++) {
		while (__atomic_load_n(&go_b, __ATOMIC_ACQUIRE) != i)
			;
		__atomic_store_n(&y, 1, __ATOMIC_SEQ_CST);
		r2 = __atomic_load_n(&x, __ATOMIC_SEQ_CST);
		__atomic_store_n(&done_b, i, __ATOMIC_RELEASE);
	}
	return NULL;
}

int main(void) {
	pthread_t ta, tb;
	long forbidden = 0;
	pthread_create(&ta, NULL, a, NULL);
	pthread_create(&tb, NULL, b, NULL);
	for (int i = 1; i <= ROUNDS; i++) {
		x = y = 0;
		__atomic_store_n(&go_a, i, __ATOMIC_RELEASE);
		__atomic_store_n(&go_b, i, __ATOMIC_RELEASE);
		while (__atomic_load_n(&done_a, __ATOMIC_ACQUIRE) != i ||
		       __atomic_load_n(&done_b, __ATOMIC_ACQUIRE) != i)
			;
		if (r1 == 0 && r2 == 0)
			forbidden++;
	}
	pthread_join(ta, NULL);
	pthread_join(tb, NULL);
	printf("store-buffering with seq_cst atomics: %ld of %d rounds showed r1 == r2 == 0 (forbidden under SC)\n",
	       forbidden, ROUNDS);
	return 0;
}
