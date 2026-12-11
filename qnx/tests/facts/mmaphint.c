/* Facts about the address hint of mmap, and what the heap hints of the
 * Go runtime cost.
 *
 * The Go runtime asks for its heap at address hints. mallocinit makes
 * 64 of them. At the first heap growth the runtime reserves an arena at
 * each hint in turn (mmap with PROT_NONE and without MAP_FIXED) and
 * frees it again when the system put it somewhere else. With the heap
 * base at random, the default, the first hint is drawn from 46 bits on
 * amd64 and from 47 bits on arm64. Without it the hints are
 * i<<40 | base for i = 0..63, with base 0x00c000000000 on amd64 and
 * 0x004000000000 on arm64.
 *
 * Step 1 shows up to which address QNX uses a hint. Step 2 counts how
 * many of the 64 fixed hints are used with each base and measures the
 * time of the 64 reservations. Step 3 shows that the arena after the
 * first one is placed next to it, which is what the runtime asks for
 * when the heap grows.
 *
 * For this reason the runtime on qnx draws the heap base from 38 bits
 * (runtime/malloc.go). */
#include <stdint.h>
#include <stdio.h>
#include <sys/mman.h>
#include <time.h>

#define ARENA (64ul << 20)

static uint64_t now(void) {
	struct timespec ts;
	clock_gettime(CLOCK_MONOTONIC, &ts);
	return (uint64_t)ts.tv_sec * 1000000000ull + ts.tv_nsec;
}

static void *reserve(void *hint) {
	return mmap(hint, ARENA, PROT_NONE, MAP_ANON | MAP_PRIVATE, NOFD, 0);
}

static void hints(const char *name, uintptr_t base) {
	int used = 0, first = 0;
	uint64_t best = ~0ull;
	for (int round = 0; round < 20; round++) {
		uint64_t t0 = now();
		for (uintptr_t i = 0; i < 64; i++) {
			void *hint = (void *)(i << 40 | base);
			void *p = reserve(hint);
			if (p == MAP_FAILED)
				continue;
			if (p == hint) {
				used++;
				if (i == 0)
					first++;
			}
			munmap(p, ARENA);
		}
		uint64_t d = now() - t0;
		if (d < best)
			best = d;
	}
	printf("2. base %s: of 64 hints the system used %d, the first one %s, 64 reservations and frees took %.0f us at best\n",
	       name, used / 20, first == 20 ? "among them" : "not", best / 1e3);
}

int main(void) {
	uintptr_t highest = 0, lowest = 0;
	for (int sh = 28; sh < 47; sh++) {
		void *hint = (void *)((uintptr_t)1 << sh);
		void *p = reserve(hint);
		if (p == MAP_FAILED)
			continue;
		if (p == hint)
			highest = (uintptr_t)hint;
		else if (lowest == 0)
			lowest = (uintptr_t)hint;
		munmap(p, ARENA);
	}
	printf("1. hints 1<<28 to 1<<46: the highest one used is %#lx, the lowest one not used is %#lx\n",
	       (unsigned long)highest, (unsigned long)lowest);

	hints("0x00c000000000", (uintptr_t)0x00c0 << 32);
	hints("0x004000000000", (uintptr_t)0x0040 << 32);

	void *a = reserve((void *)((uintptr_t)0x0040 << 32));
	void *b = reserve((char *)a + ARENA);
	printf("3. an arena at 0x004000000000 and a second one asked for right after it: %s\n",
	       a == (void *)((uintptr_t)0x0040 << 32) && b == (void *)((char *)a + ARENA) ? "both where asked" : "not where asked");
	return 0;
}
