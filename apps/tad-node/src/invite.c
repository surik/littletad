/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/* Invitations: outgoing calls into a room. See invite.h. */
#include <string.h>

#include "invite.h"
#include "room.h"
#include "session.h"

#define THIS_FILE "invite.c"

/* The controller's state, in the session's pool. */
typedef struct {
    tad_session_t   *call;
    char            room[64];
    pj_timer_entry  ring;
} invite_t;

static void ring_timeout(pj_timer_heap_t *th, pj_timer_entry *e)
{
    invite_t *inv = e->user_data;

    PJ_UNUSED_ARG(th);
    PJ_LOG(3, (THIS_FILE, "%s: no answer", inv->call->uuid));
    inv->call->no_answer = PJ_TRUE;
    tad_hangup(inv->call);
}

static void answered(invite_t *inv)
{
    tad_session_t *s = inv->call;

    pjsua_cancel_timer(&inv->ring);
    /* given up already (the answer crossed our CANCEL), or nobody to talk
     * to: do not open an empty room */
    if (s->local_end || room_find(inv->room) == NULL ||
        room_join(s, inv->room, TAD_ROLE_SPEAKER, PJ_FALSE, 0) != 0)
        tad_hangup(s);
}

static void invite_on_event(tad_session_t *s, const tad_event_t *ev)
{
    invite_t *inv = s->ctl_data;

    switch (ev->type) {
    case TAD_EV_ANSWERED:
        answered(inv);
        break;
    case TAD_EV_LEFT:
        /* nothing else drives this call once it is out of its room */
        if (ev->reason != TAD_LEFT_HANGUP)
            tad_hangup(s);
        break;
    case TAD_EV_ENDED:
        pjsua_cancel_timer(&inv->ring);
        break;
    default:
        break;
    }
}

const tad_controller_t invite_controller = {
    .name = "invite",
    .on_event = &invite_on_event,
};

int invite_call(tad_account_t *acc, const char *room, const char *uri,
                unsigned timeout_s, const char **why)
{
    pjsua_call_id id = PJSUA_INVALID_ID;
    pj_time_val delay = { (long)timeout_s, 0 };
    tad_event_t ev = { .type = TAD_EV_OUTGOING, .room = room };
    tad_route_t route;
    tad_session_t *s;
    invite_t *inv;

    if (acc->pj_id == PJSUA_INVALID_ID ||
        tad_make_call(acc->pj_id, uri, NULL, &id) != PJ_SUCCESS ||
        !pjsua_call_is_active(id)) {
        *why = "the call could not be made";
        return -1;
    }
    pj_bzero(&route, sizeof(route));
    s = session_open(acc, &route, id, why);
    if (s == NULL) {
        pjsua_call_hangup(id, 0, NULL, NULL);
        return -1;
    }
    inv = PJ_POOL_ZALLOC_T(s->pool, invite_t);
    inv->call = s;
    pj_ansi_strxcpy(inv->room, room, sizeof(inv->room));
    pj_timer_entry_init(&inv->ring, 0, inv, &ring_timeout);
    s->ctl = &invite_controller;
    s->ctl_data = inv;
    s->outgoing = PJ_TRUE;
    pj_ansi_strxcpy(s->leg[TAD_LEG_A].uri, uri, sizeof(s->leg[TAD_LEG_A].uri));
    pjsua_schedule_timer(&inv->ring, &delay);
    PJ_LOG(3, (THIS_FILE, "%s: calling %s through %s for room %s", s->uuid,
               uri, acc->id, room));
    tad_emit(s, &ev);
    return 0;
}

static int give_up(tad_session_t *s, void *arg)
{
    if (s->ctl == &invite_controller && !s->leg[TAD_LEG_A].answered_ms &&
        strcmp(((invite_t *)s->ctl_data)->room, arg) == 0)
        tad_hangup(s);
    return 0;
}

void invite_room_closed(const char *room)
{
    session_foreach(&give_up, (void *)room);
}
