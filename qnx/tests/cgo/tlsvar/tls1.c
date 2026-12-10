// Thread-local variables of the first C object of the tlsvar program,
// and the functions that read and write all of them. tv_big is aligned
// to 64 bytes, which moves the executable's TLS block relative to the
// thread pointer on aarch64. With TLS variant I, the block starts at 16
// rounded up to the segment's alignment.

#include <stdint.h>
#include <string.h>

#include "tls.h"

__thread long tv_init = 0x1111111111111111;
__thread long tv_zero;
__thread unsigned char tv_big[256] __attribute__((aligned(64)));
__thread int tv_seen;

static uintptr_t thread_pointer(void) {
	uintptr_t tp;
#if defined(__x86_64__)
	// The x86_64 TLS ABI keeps the thread pointer at %fs:0.
	__asm__ volatile("movq %%fs:0, %0" : "=r"(tp));
#elif defined(__aarch64__)
	__asm__ volatile("mrs %0, tpidr_el0" : "=r"(tp));
#else
#error unsupported architecture
#endif
	return tp;
}

static intptr_t off(const void *p) {
	return (intptr_t)((uintptr_t)p - thread_pointer());
}

void tv_offsets(struct tv_offsets *o) {
	o->tv_init = off(&tv_init);
	o->tv_zero = off(&tv_zero);
	o->tv_big = off(tv_big);
	o->tv_seen = off(&tv_seen);
	o->tv2_init = off(&tv2_init);
	o->tv2_zero = off(tv2_zero);
}

int tv_first(void) {
	int i, ok;

	if (tv_seen)
		return -1;
	tv_seen = 1;
	ok = tv_init == 0x1111111111111111 && tv_zero == 0 && tv2_init == 0x2222222222222222;
	for (i = 0; i < (int)sizeof tv_big; i++)
		ok = ok && tv_big[i] == 0;
	for (i = 0; i < TV2_ZERO_LEN; i++)
		ok = ok && tv2_zero[i] == 0;
	return ok;
}

void tv_write(long id) {
	int i;

	tv_init = id;
	tv_zero = id * 2;
	memset(tv_big, (int)(id & 0xff), sizeof tv_big);
	tv2_init = id * 3;
	for (i = 0; i < TV2_ZERO_LEN; i++)
		tv2_zero[i] = (int)id + i;
}

int tv_check(long id) {
	int i, ok;

	ok = tv_init == id && tv_zero == id * 2 && tv2_init == id * 3;
	for (i = 0; i < (int)sizeof tv_big; i++)
		ok = ok && tv_big[i] == (unsigned char)(id & 0xff);
	for (i = 0; i < TV2_ZERO_LEN; i++)
		ok = ok && tv2_zero[i] == (int)id + i;
	return ok;
}

uintptr_t tv_slot(intptr_t offset) {
	return *(volatile uintptr_t *)(thread_pointer() + offset);
}
