/*
 * Copyright 2026 The qnx8-go Authors. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 */

/*
 * hubload sends HUB_MSG_SET messages to the sensor hub from one thread
 * and prints the round trips per second. Each message waits for its
 * reply. The program checks that every reply carries the value just sent.
 *
 *   hubload [-n COUNT] [-t SECONDS] [-s NAME]
 *
 * -n  number of messages (default 100000)
 * -t  send for this many seconds instead of a number of messages
 * -s  the sensor to set (default "load")
 *
 *   qcc -Vgcc_ntox86_64 -Wall -Wextra -o hubload load.c
 */
#include <errno.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <unistd.h>
#include <sys/dispatch.h>
#include <sys/neutrino.h>

#include "hubmsg.h"

static double now(void)
{
	struct timespec ts;

	clock_gettime(CLOCK_MONOTONIC, &ts);
	return ts.tv_sec + ts.tv_nsec / 1e9;
}

int main(int argc, char **argv)
{
	long count = 100000, sent = 0, bad = 0;
	double seconds = 0, start, elapsed;
	const char *name = "load";
	hub_msg_t msg;
	hub_reply_t reply;
	int c, coid;

	while ((c = getopt(argc, argv, "n:t:s:")) != -1) {
		switch (c) {
		case 'n': count = atol(optarg); break;
		case 't': seconds = atof(optarg); break;
		case 's': name = optarg; break;
		default:
			fprintf(stderr, "usage: hubload [-n COUNT] [-t SECONDS] [-s NAME]\n");
			return 2;
		}
	}
	if (strlen(name) >= sizeof msg.name || count <= 0) {
		fprintf(stderr, "hubload: bad name or count\n");
		return 2;
	}

	coid = name_open(HUB_NAME, 0);
	if (coid == -1) {
		fprintf(stderr, "hubload: name_open %s: %s\n", HUB_NAME, strerror(errno));
		return 1;
	}
	memset(&msg, 0, sizeof msg);
	msg.type = HUB_MSG_SET;
	memcpy(msg.name, name, strlen(name));

	start = now();
	for (;;) {
		if (seconds > 0) {
			/* Look at the clock every 1000 messages only. */
			if (sent % 1000 == 0 && now() - start >= seconds)
				break;
		} else if (sent == count) {
			break;
		}
		msg.value = (double)sent;
		if (MsgSend(coid, &msg, sizeof msg, &reply, sizeof reply) == -1) {
			fprintf(stderr, "hubload: MsgSend: %s\n", strerror(errno));
			name_close(coid);
			return 1;
		}
		if (reply.value != msg.value)
			bad++;
		sent++;
	}
	elapsed = now() - start;
	name_close(coid);

	printf("%ld round trips in %.3f s: %.0f per second (%.2f us each)\n",
	       sent, elapsed, sent / elapsed, elapsed / sent * 1e6);
	if (bad != 0) {
		printf("%ld replies did not carry the value sent\n", bad);
		return 1;
	}
	return 0;
}
