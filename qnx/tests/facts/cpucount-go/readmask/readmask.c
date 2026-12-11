/* Helper of qnx/tests/facts/cpucount-go.
 *
 * ThreadCtl(_NTO_TCTL_RUNMASK_GET_AND_SET_INHERIT) takes a struct
 * _thread_runmask: a size, then a runmask and an inherit mask of that
 * many words each, one bit per CPU. With both masks zero, it reads the
 * two masks of the calling thread and changes neither. The Go runtime
 * counts the CPUs of the runmask this way (getCPUCount in os_qnx.go).
 *
 * The program reads the masks of the main thread twice and those of a new
 * thread once, and prints them with sysconf(_SC_NPROCESSORS_ONLN). It
 * exits with status 1 if a read fails, if a runmask is zero, or if the
 * masks differ between the reads.
 *
 * It then sets the runmask of the main thread to CPUs 0 and 1 (0x3) and
 * prints the result. QNX 8.0 accepts only a runmask that is a cluster of
 * the system page. On a target whose clusters are each CPU alone and all
 * CPUs, ThreadCtl refuses 0x3 with EINVAL, and so does "on -R 0x3". The
 * result does not change the exit status. */
#include <errno.h>
#include <pthread.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include <sys/neutrino.h>
#include <sys/syspage.h>

static int rsz;

/* readmasks reads the masks of the calling thread into m. */
static int readmasks(const char *who, unsigned *m) {
	memset(m, 0, (1 + 2 * rsz) * sizeof *m);
	((int *)m)[0] = rsz;
	if (ThreadCtl(_NTO_TCTL_RUNMASK_GET_AND_SET_INHERIT, m) == -1) {
		printf("%s: ThreadCtl failed: %s\n", who, strerror(errno));
		return -1;
	}
	int n = 0;
	for (int i = 0; i < 32 * rsz; i++)
		n += RMSK_ISSET(i, m + 1) != 0;
	printf("%s: runmask 0x%x (%d CPUs), inherit mask 0x%x\n", who, m[1], n, m[1 + rsz]);
	return m[1] == 0 ? -1 : 0;
}

static unsigned *first;
static int bad;

static void *thr(void *a) {
	unsigned *m = calloc(1 + 2 * rsz, sizeof *m);
	if (readmasks("new thread", m) != 0 || memcmp(m + 1, first + 1 + rsz, rsz * sizeof *m) != 0) {
		printf("new thread: its runmask is not the inherit mask of the main thread\n");
		bad = 1;
	}
	free(m);
	return a;
}

int main(void) {
	rsz = RMSK_SIZE(_syspage_ptr->num_cpu);
	printf("num_cpu %d, RMSK_SIZE %d, sysconf(_SC_NPROCESSORS_ONLN) %ld\n",
	       _syspage_ptr->num_cpu, rsz, sysconf(_SC_NPROCESSORS_ONLN));
	first = calloc(1 + 2 * rsz, sizeof *first);
	unsigned *second = calloc(1 + 2 * rsz, sizeof *second);
	if (readmasks("main thread, first read", first) != 0 ||
	    readmasks("main thread, second read", second) != 0)
		return 1;
	if (memcmp(first + 1, second + 1, 2 * rsz * sizeof *first) != 0) {
		printf("the masks changed between the reads\n");
		return 1;
	}
	pthread_t t;
	if (pthread_create(&t, NULL, thr, NULL) != 0 || pthread_join(t, NULL) != 0)
		return 1;

	if (_syspage_ptr->num_cpu >= 2) {
		memset(second, 0, (1 + 2 * rsz) * sizeof *second);
		((int *)second)[0] = rsz;
		second[1] = 0x3;
		int r = ThreadCtl(_NTO_TCTL_RUNMASK_GET_AND_SET_INHERIT, second);
		int e = errno;
		printf("ThreadCtl sets the runmask 0x3 (CPUs 0 and 1): %s\n", r == -1 ? strerror(e) : "ok");
		if (r != -1) {
			/* Put the first runmask back. */
			memcpy(second + 1, first + 1, rsz * sizeof *first);
			memset(second + 1 + rsz, 0, rsz * sizeof *first);
			ThreadCtl(_NTO_TCTL_RUNMASK_GET_AND_SET_INHERIT, second);
		}
	}
	return bad;
}
