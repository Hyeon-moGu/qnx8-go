/*
 * Copyright 2026 The qnx8-go Authors. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 */

/*
 * hubclient is a C client of the sensor hub (hubmsg.h).
 *
 *   hubclient set NAME VALUE   sets a sensor, prints the new reading
 *   hubclient get NAME         prints a reading
 *   hubclient event N          adds N to the sensor "events" with a pulse
 *   hubclient watch NAME [N]   prints the reading each time the sensor
 *                              changes, N times (default 1), then exits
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
	fprintf(stderr, "usage: hubclient set NAME VALUE | get NAME | event N | watch NAME [N]\n");
	return 2;
}

/* get sends HUB_MSG_GET for name and prints the reading. */
static int get(int coid, const char *name)
{
	hub_msg_t msg;
	hub_reply_t reply;

	memset(&msg, 0, sizeof msg);
	msg.type = HUB_MSG_GET;
	memcpy(msg.name, name, strlen(name));
	if (MsgSend(coid, &msg, sizeof msg, &reply, sizeof reply) == -1) {
		fprintf(stderr, "hubclient: get %s: %s\n", name, strerror(errno));
		return 1;
	}
	printf("%s = %.15g (updates: %llu)\n", name, reply.value,
	       (unsigned long long)reply.updates);
	fflush(stdout);
	return 0;
}

/* watch asks the hub to pulse this process when name changes, and prints
 * the reading after each of n changes. */
static int watch(int coid, const char *name, long n)
{
	hub_watch_t w;
	hub_reply_t reply;
	struct _pulse p;
	int ch, self;

	/* The pulses arrive on a channel of this process. */
	ch = ChannelCreate(0);
	self = ConnectAttach(0, 0, ch, _NTO_SIDE_CHANNEL, 0);
	if (ch == -1 || self == -1) {
		fprintf(stderr, "hubclient: watch: %s\n", strerror(errno));
		return 1;
	}
	memset(&w, 0, sizeof w);
	w.type = HUB_MSG_WATCH;
	memcpy(w.name, name, strlen(name));
	SIGEV_PULSE_INIT(&w.event, self, SIGEV_PULSE_PRIO_INHERIT, HUB_PULSE_CHANGED, 0);
	w.event.sigev_notify |= SIGEV_FLAG_UPDATEABLE; /* the value is the update count */
	/* QNX 8.0 delivers only an event registered for the server. */
	if (MsgRegisterEvent(&w.event, coid) == -1) {
		fprintf(stderr, "hubclient: MsgRegisterEvent: %s\n", strerror(errno));
		return 1;
	}
	if (MsgSend(coid, &w, sizeof w, &reply, sizeof reply) == -1) {
		fprintf(stderr, "hubclient: watch %s: %s\n", name, strerror(errno));
		return 1;
	}
	printf("watching %s (updates: %llu)\n", name, (unsigned long long)reply.updates);
	fflush(stdout);
	for (long i = 0; i < n;) {
		if (MsgReceivePulse(ch, &p, sizeof p, NULL) == -1) {
			if (errno == EINTR)
				continue;
			fprintf(stderr, "hubclient: MsgReceivePulse: %s\n", strerror(errno));
			return 1;
		}
		if (p.code != HUB_PULSE_CHANGED)
			continue;
		if (get(coid, name) != 0)
			return 1;
		i++;
	}
	MsgUnregisterEvent(&w.event);
	return 0;
}

int main(int argc, char **argv)
{
	hub_msg_t msg;
	hub_reply_t reply;
	char *end;
	int coid, rc;
	long n = 1;

	memset(&msg, 0, sizeof msg);
	if (argc == 4 && strcmp(argv[1], "set") == 0) {
		msg.type = HUB_MSG_SET;
		msg.value = strtod(argv[3], &end);
		if (end == argv[3] || *end != '\0')
			return usage();
	} else if (argc == 3 && strcmp(argv[1], "get") == 0) {
		msg.type = HUB_MSG_GET;
	} else if ((argc == 3 || argc == 4) && strcmp(argv[1], "watch") == 0) {
		msg.type = HUB_MSG_WATCH;
		if (argc == 4) {
			n = strtol(argv[3], &end, 10);
			if (end == argv[3] || *end != '\0' || n < 1)
				return usage();
		}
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
		long v = strtol(argv[2], &end, 10);
		if (end == argv[2] || *end != '\0') {
			name_close(coid);
			return usage();
		}
		/* -1: deliver the pulse at this thread's priority. */
		if (MsgSendPulse(coid, -1, HUB_PULSE_EVENT, (int)v) == -1) {
			fprintf(stderr, "hubclient: MsgSendPulse: %s\n", strerror(errno));
			name_close(coid);
			return 1;
		}
		printf("sent pulse: events += %ld\n", v);
		name_close(coid);
		return 0;
	}
	if (msg.type == HUB_MSG_WATCH) {
		rc = watch(coid, argv[2], n);
		name_close(coid);
		return rc;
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
