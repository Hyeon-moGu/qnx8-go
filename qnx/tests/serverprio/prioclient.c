/*
 * Copyright 2026 The qnx8-go Authors. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 *
 * A C client that sends one message to a server at a priority of its
 * choosing. TestPriorityClients in package neutrino
 * (qnx/neutrino/priority_qnx_test.go) uses it and records the priority of
 * the Go server's threads after each receive.
 *
 * The client sets the priority of its thread with SchedSet and keeps the
 * policy. It reads back the priority it runs at. It sends that number and
 * its process ID to the server as two 32-bit integers. The reply is text,
 * which it prints.
 *
 * Usage: prioclient PID CHID PRIO   connect with ConnectAttach(0, PID, CHID)
 *        prioclient -n NAME PRIO    connect with name_open(NAME)
 *
 * Build: qcc -Wall -Wextra -Werror -o prioclient prioclient.c
 */
#include <errno.h>
#include <sched.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include <sys/dispatch.h>
#include <sys/neutrino.h>

int main(int argc, char **argv) {
	int coid, prio;
	if (argc == 4 && strcmp(argv[1], "-n") == 0) {
		coid = name_open(argv[2], 0);
		prio = atoi(argv[3]);
	} else if (argc == 4) {
		coid = ConnectAttach(0, atoi(argv[1]), atoi(argv[2]), _NTO_SIDE_CHANNEL, 0);
		prio = atoi(argv[3]);
	} else {
		fprintf(stderr, "usage: prioclient PID CHID PRIO | prioclient -n NAME PRIO\n");
		return 2;
	}
	if (coid == -1) {
		printf("prioclient: connect: %s\n", strerror(errno));
		return 1;
	}
	struct sched_param p;
	if (SchedGet(0, 0, &p) == -1) {
		printf("prioclient: SchedGet: %s\n", strerror(errno));
		return 1;
	}
	p.sched_priority = prio;
	if (SchedSet(0, 0, SCHED_NOCHANGE, &p) == -1) {
		printf("prioclient: SchedSet(%d): %s\n", prio, strerror(errno));
		return 1;
	}
	SchedGet(0, 0, &p);
	int32_t msg[2] = { p.sched_curpriority, getpid() };
	char reply[256];
	memset(reply, 0, sizeof reply);
	if (MsgSend(coid, msg, sizeof msg, reply, sizeof reply - 1) == -1) {
		printf("prioclient: MsgSend: %s\n", strerror(errno));
		return 1;
	}
	printf("prioclient pid %d at priority %d: %s\n", getpid(), msg[0], reply);
	return 0;
}
