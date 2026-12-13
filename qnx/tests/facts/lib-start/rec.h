/* What the init-array function of a library of lib-start saw and made
 * (see main.c). */
#include <pthread.h>
#include <stdint.h>

struct srec {
	int ran;                /* times the function ran */
	uintptr_t guard;        /* __stack_chk_guard */
	int malloc_ok;          /* malloc and free worked */
	int thread_err;         /* result of pthread_create */
	pthread_t thread;       /* the thread the function created */
	long count_at_return;   /* iterations of the thread when the function returned */
	volatile long count;    /* iterations of the thread */
	volatile int stop;      /* main sets it to end the thread */
	pthread_key_t key;      /* a key the function created and set to &rec */
	long ie_value;          /* the library's variable with the initial-exec access, as read */
	long gd_value;          /* its variable with the general-dynamic access, as read */
	long ie_offset;         /* aarch64le: what the initial-exec access adds to the thread pointer */
};

#define IE_VALUE 0x51515151L
#define GD_VALUE 0x61616161L
