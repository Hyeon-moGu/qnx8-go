/*
 * Copyright 2026 The qnx8-go Authors. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 */

/*
 * hubclient: a C client of the sensor hub (hubmsg.h).
 *
 *   hubclient set NAME VALUE   sets a sensor, prints the new reading
 *   hubclient get NAME         prints a reading
 *   hubclient event N          adds N to the sensor "events" with a pulse
 *
 * A reading is printed as "NAME = VALUE (updates: N)".
 *
 *   qcc -Vgcc_ntox86_64 -Wall -Wextra -o hubclient client.c
 */
#include <errno.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/dispatch.h>
#include <sys/neutrino.h>

#include "hubmsg.h"

static int usage(void)
{
	fprintf(stderr, "usage: hubclient set NAME VALUE | get NAME | event N\n");
	return 2;
}

int main(int argc, char **argv)
{
	hub_msg_t msg;
	hub_reply_t reply;
	char *end;
	int coid;

	memset(&msg, 0, sizeof msg);
	if (argc == 4 && strcmp(argv[1], "set") == 0) {
		msg.type = HUB_MSG_SET;
		msg.value = strtod(argv[3], &end);
		if (end == argv[3] || *end != '\0')
			return usage();
	} else if (argc == 3 && strcmp(argv[1], "get") == 0) {
		msg.type = HUB_MSG_GET;
	} else if (argc == 3 && strcmp(argv[1], "event") == 0) {
		msg.type = 0; /* a pulse, not a message */
	} else {
		return usage();
	}
	if (msg.type != 0) {
		if (strlen(argv[2]) >= sizeof msg.name) {
			fprintf(stderr, "hubclient: name too long: %s\n", argv[2]);
			return 2;
		}
		memcpy(msg.name, argv[2], strlen(argv[2]));
	}

	coid = name_open(HUB_NAME, 0);
	if (coid == -1) {
		fprintf(stderr, "hubclient: name_open %s: %s\n", HUB_NAME, strerror(errno));
		return 1;
	}

	if (msg.type == 0) {
		long n = strtol(argv[2], &end, 10);
		if (end == argv[2] || *end != '\0') {
			name_close(coid);
			return usage();
		}
		/* -1: deliver the pulse at this thread's priority. */
		if (MsgSendPulse(coid, -1, HUB_PULSE_EVENT, (int)n) == -1) {
			fprintf(stderr, "hubclient: MsgSendPulse: %s\n", strerror(errno));
			name_close(coid);
			return 1;
		}
		printf("sent pulse: events += %ld\n", n);
		name_close(coid);
		return 0;
	}

	if (MsgSend(coid, &msg, sizeof msg, &reply, sizeof reply) == -1) {
		fprintf(stderr, "hubclient: %s %s: %s\n", argv[1], argv[2], strerror(errno));
		name_close(coid);
		return 1;
	}
	printf("%s = %.15g (updates: %llu)\n", argv[2], reply.value,
	       (unsigned long long)reply.updates);
	name_close(coid);
	return 0;
}
