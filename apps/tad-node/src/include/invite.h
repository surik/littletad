/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
#ifndef TAD_INVITE_H
#define TAD_INVITE_H

/*
 * Invitations: the node calls somebody and puts them into a room when they
 * answer (room.invite, protocol.md 5.1).
 *
 * The call is a session of its own whose A leg is outgoing, driven by
 * invite_controller; the control plane follows it like any other call the
 * node drives. It is given up when nobody answers in time, when the room
 * closes meanwhile, or when the room is full by the time of the answer.
 *
 * Everything runs on pjsua's thread.
 */

#include "accounts.h"
#include "media.h"

extern const tad_controller_t invite_controller;

/* Call uri through acc for room, ringing for up to timeout_s seconds. 0, or
 * -1 with the reason in *why if the call cannot be made. The caller has
 * checked the room, the call limit and dial_allow. */
int  invite_call(tad_account_t *acc, const char *room, const char *uri,
                 unsigned timeout_s, const char **why);

/* The room is gone: stop ringing for it. */
void invite_room_closed(const char *room);

#endif /* TAD_INVITE_H */
