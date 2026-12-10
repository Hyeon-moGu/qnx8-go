// Declarations shared by the C objects of the tlsvar program and main.go.

#include <stdint.h>

#define TV2_ZERO_LEN 16

extern __thread long tv2_init;
extern __thread int tv2_zero[TV2_ZERO_LEN];

// Offsets from the thread pointer of the C thread-local variables, as
// the C code computes them.
struct tv_offsets {
	intptr_t tv_init, tv_zero, tv_big, tv_seen, tv2_init, tv2_zero;
};

void tv_offsets(struct tv_offsets *o);

// tv_first checks, on the first call in a thread, that the thread sees
// the initial values and zeros of every variable. It returns 1 if so and
// 0 if not. On later calls in the same thread it returns -1.
int tv_first(void);

// tv_write writes values derived from id to every variable. tv_check
// reports whether they are still there.
void tv_write(long id);
int tv_check(long id);

// tv_slot returns the word at offset from the thread pointer.
uintptr_t tv_slot(intptr_t offset);
