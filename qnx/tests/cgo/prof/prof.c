#include <devctl.h>
#include <errno.h>
#include <fcntl.h>
#include <pthread.h>
#include <signal.h>
#include <string.h>
#include <sys/procfs.h>
#include <time.h>
#include <unistd.h>

#include "_cgo_export.h"
#include "prof.h"

int64_t thread_cpu_ns(void) {
	struct timespec ts;
	clock_gettime(CLOCK_THREAD_CPUTIME_ID, &ts);
	return (int64_t)ts.tv_sec * 1000000000 + ts.tv_nsec;
}

// own_timer creates a CPU-time timer for the calling thread, as a C
// library that measures its own threads would. It is never armed and
// signals SIGUSR2, so it delivers nothing.
static int own_timer(timer_t *id) {
	struct sigevent sev;
	memset(&sev, 0, sizeof sev);
	SIGEV_SIGNAL_THREAD_INIT(&sev, SIGUSR2, 0, 0);
	return timer_create(CLOCK_THREAD_CPUTIME_ID, &sev, id) == 0 ? 0 : errno;
}

static void *worker(void *arg) {
	struct job *j = arg;
	timer_t own;
	int64_t t0;

	if (j->own)
		j->own_err = own_timer(&own);
	j->tid = (unsigned)pthread_self();
	t0 = thread_cpu_ns();
	goBurn(j->gen, j->thr, j->cpu_ms);
	j->cpu_ns = thread_cpu_ns() - t0;
	if (j->own && j->own_err == 0)
		timer_delete(own);
	return NULL;
}

// run_threads runs each job on a new thread, all at the same time. It
// returns when all of them have exited, with 0 or the error of
// pthread_create.
int run_threads(struct job *jobs, int n) {
	pthread_t t[64];
	int i, k, r;

	if (n > 64)
		return EINVAL;
	for (i = 0; i < n; i++) {
		r = pthread_create(&t[i], NULL, worker, &jobs[i]);
		if (r != 0) {
			for (k = 0; k < i; k++)
				pthread_join(t[k], NULL);
			return r;
		}
	}
	for (i = 0; i < n; i++)
		pthread_join(t[i], NULL);
	return 0;
}

// probe_timers looks at every timer of the process that signals SIGPROF
// and disarms it. In this program these are the runtime's profiling
// timers, and DCMD_PROC_TIMERS on /proc/self/as lists them. A timer whose
// creating thread has exited cannot be set any more. timer_settime then
// fails with EINVAL (qnx/tests/facts/cgo-timer.c). Profiling has stopped,
// so disarming changes nothing for the live ones.
void probe_timers(int *live, int *stale, int *errs) {
	static procfs_timer t[256];
	struct itimerspec zero;
	int fd, n = 0, i, r;

	*live = *stale = *errs = 0;
	fd = open("/proc/self/as", O_RDONLY);
	if (fd < 0) {
		*errs = errno;
		return;
	}
	memset(t, 0, sizeof t);
	r = devctl(fd, DCMD_PROC_TIMERS, t, sizeof t, &n);
	close(fd);
	if (r != EOK) {
		*errs = r;
		return;
	}
	memset(&zero, 0, sizeof zero);
	for (i = 0; i < n && i < 256; i++) {
		if (t[i].info.event.sigev_signo != SIGPROF)
			continue;
		if (timer_settime(t[i].id, 0, &zero, NULL) == 0)
			(*live)++;
		else if (errno == EINVAL)
			(*stale)++;
		else
			*errs = errno;
	}
}

static void *fresh(void *arg) {
	timer_t id;
	int *err = arg;

	*err = own_timer(&id);
	if (*err == 0)
		timer_delete(id);
	return NULL;
}

// fresh_timer creates a CPU-time timer on a new thread that never called
// Go and returns 0 or the errno of timer_create.
int fresh_timer(void) {
	pthread_t t;
	int err = -1, r;

	r = pthread_create(&t, NULL, fresh, &err);
	if (r != 0)
		return r;
	pthread_join(t, NULL);
	return err;
}
