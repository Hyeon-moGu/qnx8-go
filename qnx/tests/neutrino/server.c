/*
 * Copyright 2026 The qnx8-go Authors. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 *
 * A C server for the protocol of qnx/neutrino/examples/msgserver (see
 * client.c), so that the Go client side (neutrino.Open and
 * Connection.Send, TestCServer) is also tested against C. It attaches
 * NAME with name_attach and exits after a quit request.
 *
 * Usage: server [NAME]   (default c-msg-demo)
 */
#include <ctype.h>
#include <errno.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>
#include <sys/dispatch.h>
#include <sys/iomsg.h>
#include <sys/neutrino.h>

enum { MSG_UPPER = 0x201, MSG_STATS = 0x202, MSG_QUIT = 0x203 };

int main(int argc, char **argv) {
	setvbuf(stdout, NULL, _IOLBF, 0);
	const char *name = argc > 1 ? argv[1] : "c-msg-demo";
	name_attach_t *na = name_attach(NULL, name, 0);
	if (!na) {
		printf("server: name_attach(%s): %s\n", name, strerror(errno));
		return 1;
	}
	printf("server: attached %s\n", name);
	union {
		uint16_t type;
		struct _pulse pulse;
		char buf[8192];
	} m;
	char reply[8192];
	uint64_t served = 0, pulses = 0;
	for (;;) {
		struct _msg_info info;
		rcvid_t r = MsgReceive(na->chid, &m, sizeof m, &info);
		if (r == -1) {
			if (errno == EINTR)
				continue;
			printf("server: MsgReceive: %s\n", strerror(errno));
			return 1;
		}
		if (r == 0) {
			if (m.pulse.code == _PULSE_CODE_DISCONNECT)
				ConnectDetach(m.pulse.scoid);
			else if (m.pulse.code >= 0)
				pulses++;
			continue;
		}
		if (m.type >= _IO_BASE && m.type <= _IO_MAX) {
			if (m.type == _IO_CONNECT)
				MsgReply(r, EOK, NULL, 0);
			else
				MsgError(r, ENOSYS);
			continue;
		}
		served++;
		size_t n = info.msglen > 2 ? (size_t)info.msglen - 2 : 0;
		switch (m.type) {
		case MSG_UPPER:
			for (size_t i = 0; i < n; i++)
				reply[i] = (char)toupper((unsigned char)m.buf[2 + i]);
			MsgReply(r, (long)n, reply, n);
			break;
		case MSG_STATS: {
			uint64_t s[2] = { served, pulses };
			MsgReply(r, 0, s, sizeof s);
			break;
		}
		case MSG_QUIT:
			MsgReply(r, 0, NULL, 0);
			name_detach(na, 0);
			printf("server: served %llu messages and %llu pulses; exiting\n", (unsigned long long)served, (unsigned long long)pulses);
			return 0;
		default:
			MsgError(r, ENOSYS);
		}
	}
}
