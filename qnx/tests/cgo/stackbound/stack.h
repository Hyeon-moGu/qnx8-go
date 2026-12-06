#ifndef STACK_H
#define STACK_H

#include <stddef.h>
#include <stdint.h>

// What a thread sees of its own stack.
struct view {
	uintptr_t lo, hi;       // x_cgo_getstackbound
	uintptr_t tlslo, tlshi; // [__stackaddr, __stackaddr+__stacksize) of __tls()
	uintptr_t sp;           // the address of a local variable
	unsigned tid;
};

void view(struct view *v);
int run_thread(int kind, struct view *direct, uintptr_t *given, size_t *givensize);

#endif
