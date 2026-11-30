/*
 * Copyright 2026 The qnx8-go Authors. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 */

/*
 * hubmsg.h: the message-passing interface of the sensor hub.
 *
 * The hub attaches the name HUB_NAME (name_attach, so it appears as
 * /dev/name/local/sensorhub). A client connects with name_open(HUB_NAME, 0)
 * and sends a hub_msg_t with MsgSend; the hub replies with a hub_reply_t
 * and status 0, or with MsgError:
 *
 *   HUB_MSG_SET  set sensor name to value (created if needed); the reply
 *                is the new reading. EINVAL: bad name or value.
 *   HUB_MSG_GET  read sensor name; value is ignored. ENOENT: no such
 *                sensor.
 *   HUB_MSG_WATCH  (a hub_watch_t) be notified of every change of sensor
 *                name: from now on, whenever the sensor is set, by any
 *                client and through any interface, the hub delivers event
 *                (MsgDeliverEvent). The reply is the reading as it is now
 *                (all zero if the sensor does not exist yet). The watch
 *                lasts until the client closes its connection.
 *   other type   ENOSYS.
 *
 * The event of HUB_MSG_WATCH is a pulse to a channel of the client,
 * registered for the hub with MsgRegisterEvent(&event, coid) before it is
 * sent (QNX 8.0 delivers no other event):
 *
 *   SIGEV_PULSE_INIT(&w.event, self_coid, SIGEV_PULSE_PRIO_INHERIT,
 *                    HUB_PULSE_CHANGED, 0);
 *   w.event.sigev_notify |= SIGEV_FLAG_UPDATEABLE;
 *   MsgRegisterEvent(&w.event, coid);
 *
 * With SIGEV_FLAG_UPDATEABLE the pulse's value is the sensor's update
 * count after the change; without it, the value given here.
 *
 * A client that must not block (an interrupt handler's thread, for
 * example) sends a pulse instead: MsgSendPulse(coid, prio,
 * HUB_PULSE_EVENT, n) adds n to the sensor HUB_EVENTS_SENSOR. Pulses get
 * no reply.
 *
 * Byte order and layout: every field is little-endian, which is the
 * native order of both QNX 8.0 targets (x86_64 and aarch64le), so C code
 * on them uses the structures as they are. The sizes and offsets are
 * fixed and checked below; the Go side (package hubmsg) encodes the same
 * bytes explicitly. The types are above _IO_MAX (0x1ff): a channel made
 * by name_attach also receives resource-manager messages, whose types
 * are below it.
 */
#ifndef HUBMSG_H
#define HUBMSG_H

#include <stddef.h>
#include <stdint.h>
#include <signal.h>
#include <sys/neutrino.h>

#define HUB_NAME          "sensorhub"
#define HUB_MSG_SET       0x4801
#define HUB_MSG_GET       0x4802
#define HUB_MSG_WATCH     0x4803
#define HUB_PULSE_EVENT   (_PULSE_CODE_MINAVAIL)
#define HUB_PULSE_CHANGED (_PULSE_CODE_MINAVAIL + 1)
#define HUB_EVENTS_SENSOR "events"
#define HUB_NAME_SIZE     16 /* up to 15 characters a-z 0-9 - _, NUL-padded */

typedef struct {
	uint16_t type;               /* offset  0: HUB_MSG_SET or HUB_MSG_GET */
	uint16_t zero[3];            /* offset  2: must be 0 */
	char     name[HUB_NAME_SIZE]; /* offset  8: the sensor, NUL-padded */
	double   value;              /* offset 24: SET: the new value */
} hub_msg_t;                     /* 32 bytes */

typedef struct {
	double   value;   /* offset  0: the sensor's value */
	uint64_t updates; /* offset  8: how many times it was set */
	int64_t  time_ns; /* offset 16: when it was last set, ns since 1970 UTC */
} hub_reply_t;        /* 24 bytes */

typedef struct {
	uint16_t        type;               /* offset  0: HUB_MSG_WATCH */
	uint16_t        zero[3];            /* offset  2: must be 0 */
	char            name[HUB_NAME_SIZE]; /* offset  8: the sensor, NUL-padded */
	struct sigevent event;              /* offset 24: the registered event */
} hub_watch_t;                          /* 56 bytes */

_Static_assert(sizeof(hub_msg_t) == 32, "hub_msg_t is 32 bytes");
_Static_assert(offsetof(hub_msg_t, name) == 8, "name at offset 8");
_Static_assert(offsetof(hub_msg_t, value) == 24, "value at offset 24");
_Static_assert(sizeof(hub_reply_t) == 24, "hub_reply_t is 24 bytes");
_Static_assert(sizeof(struct sigevent) == 32, "struct sigevent is 32 bytes");
_Static_assert(offsetof(hub_watch_t, name) == 8, "watch name at offset 8");
_Static_assert(offsetof(hub_watch_t, event) == 24, "event at offset 24");
_Static_assert(sizeof(hub_watch_t) == 56, "hub_watch_t is 56 bytes");
#if __BYTE_ORDER__ != __ORDER_LITTLE_ENDIAN__
#error "hubmsg.h assumes a little-endian target"
#endif

#endif /* HUBMSG_H */
