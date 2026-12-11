/*
 * Copyright 2026 The qnx8-go Authors. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 *
 * cprio is the C counterpart of threadprio (main.go). The main thread
 * attaches a name with name_attach and starts a copy of the program with
 * "on -p PRIO", which sends one message to that name. After the receive
 * the main thread creates two threads. The first has default attributes.
 * The second has PTHREAD_EXPLICIT_SCHED with the policy and priority
 * that the main thread had at the start. Each thread prints the policy
 * and priority it runs at.
 *
 * When it runs as root, cprio then starts a copy of itself with
 * "on -u 1000:1000 -p 64", in mode explicit, as threadprio does. The copy
 * runs as a user other than root at a priority above 63. It creates a
 * thread with PTHREAD_EXPLICIT_SCHED and the policy and priority of its
 * main thread at the start, then one with PTHREAD_INHERIT_SCHED, and
 * sets those values for its main thread with pthread_setschedparam. It
 * prints what each call returns, and fails only if the thread with
 * PTHREAD_INHERIT_SCHED cannot be created.
 *
 * Usage: cprio [PRIO]      the check, with the client at PRIO (default 30)
 *        cprio send NAME   the client: send one message to NAME
 *        cprio explicit    the copy that the check starts as a user other
 *                          than root
 *
 * Build: qcc -Wall -Wextra -Werror -o cprio cprio.c
 */
#include <errno.h>
#include <pthread.h>
#include <sched.h>
#include <spawn.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/dispatch.h>
#include <sys/neutrino.h>
#include <sys/wait.h>
#include <unistd.h>

extern char **environ;

static const char *polname(int p) {
	static char buf[16];
	switch (p) {
	case SCHED_FIFO: return "SCHED_FIFO";
	case SCHED_RR: return "SCHED_RR";
	case SCHED_OTHER: return "SCHED_OTHER";
	case SCHED_SPORADIC: return "SCHED_SPORADIC";
	}
	snprintf(buf, sizeof buf, "policy %d", p);
	return buf;
}

static void *report(void *what) {
	int pol;
	struct sched_param sp;
	int r = pthread_getschedparam(pthread_self(), &pol, &sp);
	if (r != 0)
		printf("  %s: pthread_getschedparam: %s\n", (const char *)what, strerror(r));
	else
		printf("  %s: %s priority %d\n", (const char *)what, polname(pol), sp.sched_priority);
	return NULL;
}

static int create(const char *what, pthread_attr_t *at) {
	pthread_t t;
	int r = pthread_create(&t, at, report, (void *)what);
	if (r != 0) {
		printf("  %s: pthread_create: %s\n", what, strerror(r));
		return 1;
	}
	pthread_join(t, NULL);
	return 0;
}

static int send(const char *name) {
	int coid = name_open(name, 0);
	if (coid == -1) {
		printf("client: name_open: %s\n", strerror(errno));
		return 1;
	}
	if (MsgSend(coid, "prio", 4, NULL, 0) == -1) {
		printf("client: MsgSend: %s\n", strerror(errno));
		return 1;
	}
	return 0;
}

/* explicit is the copy that runs as a user other than root. */
static int explicit(void) {
	int pol;
	struct sched_param sp;
	int r = pthread_getschedparam(pthread_self(), &pol, &sp);
	if (r != 0) {
		printf("pthread_getschedparam: %s\n", strerror(r));
		return 1;
	}
	printf("uid %d, gid %d, main thread at the start: %s priority %d\n",
	       (int)getuid(), (int)getgid(), polname(pol), sp.sched_priority);
	pthread_attr_t at;
	pthread_attr_init(&at);
	r = pthread_attr_setinheritsched(&at, PTHREAD_EXPLICIT_SCHED);
	if (r == 0)
		r = pthread_attr_setschedpolicy(&at, pol);
	if (r == 0)
		r = pthread_attr_setschedparam(&at, &sp);
	if (r != 0) {
		printf("pthread_attr_set*: %s\n", strerror(r));
		return 1;
	}
	create("new thread with PTHREAD_EXPLICIT_SCHED and the main thread's start values", &at);
	pthread_attr_setinheritsched(&at, PTHREAD_INHERIT_SCHED);
	int bad = create("new thread with PTHREAD_INHERIT_SCHED", &at);
	pthread_attr_destroy(&at);
	r = pthread_setschedparam(pthread_self(), pol, &sp);
	printf("  pthread_setschedparam of the main thread with its start values: %s\n", r == 0 ? "ok" : strerror(r));
	return bad;
}

/* nonroot starts a copy of the program in mode explicit as user 1000 and
 * group 1000 at priority 64, and waits for it. */
static int nonroot(char *self) {
	char *cargv[] = {"on", "-u", "1000:1000", "-p", "64", self, "explicit", NULL};
	printf("\n$ on -u 1000:1000 -p 64 %s explicit\n", self);
	fflush(stdout);
	pid_t pid;
	int r = posix_spawnp(&pid, "on", NULL, NULL, cargv, environ);
	if (r != 0) {
		printf("posix_spawnp on: %s\n", strerror(r));
		return 1;
	}
	int status;
	waitpid(pid, &status, 0);
	if (!WIFEXITED(status) || WEXITSTATUS(status) != 0) {
		printf("explicit: wait status %#x\n", status);
		return 1;
	}
	return 0;
}

int main(int argc, char **argv) {
	if (argc == 3 && strcmp(argv[1], "send") == 0)
		return send(argv[2]);
	if (argc == 2 && strcmp(argv[1], "explicit") == 0)
		return explicit();
	if (argc > 2) {
		fprintf(stderr, "usage: cprio [PRIO] | cprio send NAME | cprio explicit\n");
		return 2;
	}
	int prio = argc == 2 ? atoi(argv[1]) : 30;

	int pol0;
	struct sched_param sp0;
	int r = pthread_getschedparam(pthread_self(), &pol0, &sp0);
	if (r != 0) {
		printf("pthread_getschedparam: %s\n", strerror(r));
		return 1;
	}
	printf("main thread at the start: %s priority %d\n", polname(pol0), sp0.sched_priority);

	char name[64];
	snprintf(name, sizeof name, "qnx8go-cprio-%d", getpid());
	name_attach_t *att = name_attach(NULL, name, 0);
	if (att == NULL) {
		printf("name_attach: %s\n", strerror(errno));
		return 1;
	}
	char ps[16];
	snprintf(ps, sizeof ps, "%d", prio);
	char *cargv[] = {"on", "-p", ps, argv[0], "send", name, NULL};
	pid_t pid;
	r = posix_spawnp(&pid, "on", NULL, NULL, cargv, environ);
	if (r != 0) {
		printf("posix_spawnp on: %s\n", strerror(r));
		return 1;
	}
	char buf[64];
	for (;;) {
		int rcvid = MsgReceive(att->chid, buf, sizeof buf, NULL);
		if (rcvid == -1) {
			if (errno == EINTR)
				continue;
			printf("MsgReceive: %s\n", strerror(errno));
			return 1;
		}
		if (rcvid == 0)
			continue; /* a pulse */
		MsgReply(rcvid, 0, NULL, 0);
		break;
	}
	int status;
	waitpid(pid, &status, 0);
	if (!WIFEXITED(status) || WEXITSTATUS(status) != 0) {
		printf("client: wait status %#x\n", status);
		return 1;
	}

	int pol;
	struct sched_param sp;
	pthread_getschedparam(pthread_self(), &pol, &sp);
	printf("main thread after it received the message of a client started with on -p %d: %s priority %d\n",
	       prio, polname(pol), sp.sched_priority);
	int bad = create("new thread with default attributes", NULL);
	pthread_attr_t at;
	pthread_attr_init(&at);
	r = pthread_attr_setinheritsched(&at, PTHREAD_EXPLICIT_SCHED);
	if (r == 0)
		r = pthread_attr_setschedpolicy(&at, pol0);
	if (r == 0)
		r = pthread_attr_setschedparam(&at, &sp0);
	if (r != 0) {
		printf("pthread_attr_set*: %s\n", strerror(r));
		return 1;
	}
	bad |= create("new thread with PTHREAD_EXPLICIT_SCHED and the main thread's start values", &at);
	pthread_attr_destroy(&at);
	name_detach(att, 0);
	if (getuid() == 0)
		bad |= nonroot(argv[0]);
	return bad;
}
