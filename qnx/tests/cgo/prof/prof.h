#ifndef PROF_H
#define PROF_H

#include <stdint.h>

// A job is one C-created thread that calls into Go.
struct job {
	int gen;        // generation, 0 for the thread that creates a timer itself
	int thr;        // index within the generation
	int own;        // 1 to create a CPU-time timer on the thread before calling Go
	int own_err;    // result of its timer_create, 0 or errno
	long cpu_ms;    // CPU time to burn in Go
	int64_t cpu_ns; // CPU time the thread spent in the call into Go
	unsigned tid;   // pthread_self() of the thread
};

int64_t thread_cpu_ns(void);
int run_threads(struct job *jobs, int n);
void probe_timers(int *live, int *stale, int *errs);
int fresh_timer(void);

#endif
