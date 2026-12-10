/*
 * Copyright 2026 The qnx8-go Authors. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 *
 * A resource manager built with QNX's C framework that serves a character
 * device whose readers wait. It is the server side of the server-death
 * reproducers. cclient.c and goclient run it, then kill it with SIGKILL
 * while their clients wait.
 *
 * The path holds a count of bytes. A write adds to it and triggers the
 * input notifications armed with iofunc_notify. A read takes from it. A
 * read when the count is 0 gets EAGAIN on a non-blocking open and no
 * reply at all on a blocking one. The reader then stays REPLY-blocked on
 * this server until the server dies.
 *
 * _IO_NOTIFY is answered by iofunc_notify, as a C server with
 * notification does it (qnx/tests/neutrino/notifyfacts.c). Output is
 * ready while the count is below the limit, and input is ready when the
 * count is not 0. Close removes the closing client's arms with
 * iofunc_notify_remove.
 *
 * Usage: cserver PATH [limit=N] [stallnotify]
 *
 * The server serves PATH until it is killed, and prints one line when the
 * path is registered. The options are:
 *
 *   limit=N      the count never exceeds N. A write takes what fits. A
 *                write when the count is N gets EAGAIN on a non-blocking
 *                open and no reply on a blocking one. A read that makes
 *                room triggers the output notifications. Without it there
 *                is no limit and output is always ready.
 *   stallnotify  _IO_NOTIFY gets no reply unless its action is
 *                _NOTIFY_ACTION_POLL. That action arms nothing, and the Go
 *                runtime sends it when a file is opened. An arm made with
 *                ionotify(), poll() or select() stays REPLY-blocked until
 *                the server dies.
 *
 * Run as root, because resmgr_attach needs it.
 *
 * Build: qcc -Wall -Wextra -Werror -o sd-cserver cserver.c
 */
#include <errno.h>
#include <limits.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include <sys/dispatch.h>
#include <sys/iofunc.h>
#include <sys/iomsg.h>
#include <sys/neutrino.h>
#include <sys/stat.h>

static iofunc_attr_t attr;
static iofunc_notify_t notify[3];
static resmgr_connect_funcs_t cfuncs;
static resmgr_io_funcs_t iofuncs, iodefault;
static size_t count;              /* bytes that can be read, unlocked with one dispatch thread */
static size_t limit = SIZE_MAX;   /* limit=N */
static int stallnotify;           /* stallnotify */

/* room returns the bytes a write can add, as an int for iofunc_notify. */
static int room(void) {
	size_t r = limit - count;
	return r > INT_MAX ? INT_MAX : (int)r;
}

static int io_notify(resmgr_context_t *ctp, io_notify_t *msg, RESMGR_OCB_T *ocb) {
	(void)ocb;
	if (stallnotify && (msg->i.action & _NOTIFY_ACTION_MASK) != _NOTIFY_ACTION_POLL)
		return _RESMGR_NOREPLY;
	int trig = 0;
	if (count < limit)
		trig |= _NOTIFY_COND_OUTPUT;
	if (count > 0)
		trig |= _NOTIFY_COND_INPUT;
	return iofunc_notify(ctp, msg, notify, trig, NULL, NULL);
}

static int io_write(resmgr_context_t *ctp, io_write_t *msg, RESMGR_OCB_T *ocb) {
	int nonblock, r;
	if ((r = iofunc_write_verify(ctp, msg, ocb, &nonblock)) != EOK)
		return r;
	size_t n = msg->i.nbytes;
	if (n > 0 && count >= limit)
		return nonblock ? EAGAIN : _RESMGR_NOREPLY; /* the writer waits */
	if (n > limit - count)
		n = limit - count;
	count += n;
	_IO_SET_WRITE_NBYTES(ctp, n);
	if (IOFUNC_NOTIFY_INPUT_CHECK(notify, (int)count, 0))
		iofunc_notify_trigger(notify, (int)count, IOFUNC_NOTIFY_INPUT);
	return EOK;
}

static int io_read(resmgr_context_t *ctp, io_read_t *msg, RESMGR_OCB_T *ocb) {
	int nonblock, r;
	if ((r = iofunc_read_verify(ctp, msg, ocb, &nonblock)) != EOK)
		return r;
	if (count == 0)
		return nonblock ? EAGAIN : _RESMGR_NOREPLY; /* the reader waits */
	size_t n = count < msg->i.nbytes ? count : msg->i.nbytes;
	if (n > 64)
		n = 64;
	char out[64];
	memset(out, 'x', n);
	count -= n;
	MsgReply(ctp->rcvid, (long)n, out, n);
	if (limit != SIZE_MAX && IOFUNC_NOTIFY_OUTPUT_CHECK(notify, room()))
		iofunc_notify_trigger(notify, room(), IOFUNC_NOTIFY_OUTPUT);
	return _RESMGR_NOREPLY;
}

static int io_close_ocb(resmgr_context_t *ctp, void *reserved, RESMGR_OCB_T *ocb) {
	iofunc_notify_remove(ctp, notify);
	return iodefault.close_ocb(ctp, reserved, ocb);
}

int main(int argc, char **argv) {
	if (argc < 2) {
		fprintf(stderr, "usage: cserver PATH [limit=N] [stallnotify]\n");
		return 2;
	}
	for (int i = 2; i < argc; i++) {
		if (strncmp(argv[i], "limit=", 6) == 0)
			limit = strtoull(argv[i] + 6, NULL, 10);
		else if (strcmp(argv[i], "stallnotify") == 0)
			stallnotify = 1;
		else {
			fprintf(stderr, "cserver: unknown option %s\n", argv[i]);
			return 2;
		}
	}
	setvbuf(stdout, NULL, _IOLBF, 0);
	iofunc_attr_init(&attr, S_IFCHR | 0666, NULL, NULL);
	IOFUNC_NOTIFY_INIT(notify);
	iofunc_func_init(_RESMGR_CONNECT_NFUNCS, &cfuncs, _RESMGR_IO_NFUNCS, &iofuncs);
	iodefault = iofuncs;
	iofuncs.notify = io_notify;
	iofuncs.write = io_write;
	iofuncs.read = io_read;
	iofuncs.close_ocb = io_close_ocb;
	resmgr_attr_t ra;
	memset(&ra, 0, sizeof ra);
	ra.nparts_max = 1;
	ra.msg_max_size = 2048;
	dispatch_t *dpp = dispatch_create();
	if (dpp == NULL || resmgr_attach(dpp, &ra, argv[1], _FTYPE_ANY, 0, &cfuncs, &iofuncs, &attr) == -1) {
		printf("cserver: resmgr_attach %s: %s\n", argv[1], strerror(errno));
		return 1;
	}
	printf("cserver: serving %s, pid %d\n", argv[1], getpid());
	dispatch_context_t *ctp = dispatch_context_alloc(dpp);
	for (;;) {
		dispatch_context_t *c = dispatch_block(ctp);
		if (c == NULL) {
			if (errno == EINTR)
				continue;
			printf("cserver: dispatch_block: %s\n", strerror(errno));
			return 1;
		}
		ctp = c;
		dispatch_handler(ctp);
	}
}
