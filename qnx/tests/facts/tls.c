/* Fact: where the thread pointer is and where a local-exec TLS variable
 * sits relative to it, in the main thread and in a pthread.
 *   x86_64:  variant II. %fs:0 holds the thread pointer itself, and the
 *            variable is at a negative offset. Go keeps g at -8(FS).
 *   aarch64: variant I. TPIDR_EL0 is the thread pointer. A 16-byte TCB
 *            follows, then the TLS block. The arm64 linker of Go assumes
 *            this layout. */
#include <pthread.h>
#include <stdio.h>

__thread long tv = 0x1122334455667788;

static long thread_pointer(void) {
	long tp;
#if defined(__x86_64__)
	__asm__ volatile("movq %%fs:0, %0" : "=r"(tp));
#elif defined(__aarch64__)
	__asm__ volatile("mrs %0, tpidr_el0" : "=r"(tp));
#else
#error unsupported architecture
#endif
	return tp;
}

static int report(const char *who) {
	long tp = thread_pointer();
	long off = (long)&tv - tp;
	long direct = *(long *)(tp + off);
	printf("%s: offset of tv from the thread pointer %ld, read through it %s\n",
	       who, off, direct == tv ? "matches" : "DIFFERS");
	return direct == tv;
}

static void *thr(void *a) {
	(void)a;
	tv = 0x55;
	return (void *)(long)report("pthread");
}

int main(void) {
	pthread_t t;
	void *ok;
	int m = report("main");
	pthread_create(&t, NULL, thr, NULL);
	pthread_join(t, &ok);
	return m && ok ? 0 : 1;
}
