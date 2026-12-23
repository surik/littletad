/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
#ifndef TAD_REMOTE_H
#define TAD_REMOTE_H

/*
 * Remote controller: drives calls from a control plane over the node
 * control protocol (docs/protocol.md). The node connects to the control
 * plane given by TAD_CONTROL_URL and identifies itself with TAD_NODE_ID and
 * TAD_NODE_TOKEN.
 *
 * Calls of an account with driver "control_plane", and of every account the
 * control plane configured to drive itself, get this controller. If the
 * control plane is not connected, or does not act on call.incoming in
 * time, the call falls back to the account's scenario (rejected with 503
 * if it has none).
 *
 * Calls the node drives with a scenario are reported to the control plane
 * all the same (remote_observe): call.incoming with "driver": "node", the
 * blocks they go through, digits, rooms, the second leg and call.ended
 * with its CDR. The control plane may hang them up or mute them.
 */

#include "media.h"

extern const tad_controller_t remote_controller;

/* Connect to the control plane if the settings name one
 * (TAD_CONTROL_URL). Call after pjsua_start(). 0 on success or when not
 * configured. */
int remote_start(void);

/* Close the connection; before pjsua_destroy(). */
void remote_stop(void);

/* Is the control plane connected and has it answered hello? */
pj_bool_t remote_ready(void);

/* An event of a call the node drives itself (see above). */
void remote_observe(struct tad_session *call, const tad_event_t *ev);

/* Does dial_allow (node.configure) let calls go to uri? */
pj_bool_t remote_dial_allowed(const char *uri);

/* The node has drained (node.drain): send node.drained. */
void remote_drained(void);


#endif /* TAD_REMOTE_H */
