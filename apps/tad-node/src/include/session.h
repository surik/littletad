/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
#ifndef TAD_SESSION_H
#define TAD_SESSION_H

/*
 * A session is one call through the node: the A leg (the incoming call, or
 * the outgoing one of an invitation, invite.h) and at most one outgoing
 * leg (B) bridged to it, plus everything attached to
 * them (players, tone, in-band detector, recorder, room membership) and
 * the controller that drives it (media.h).
 *
 * Sessions live in their own pools and are found by pjsua call id (either
 * leg), by UUID (the protocol's call id) and by serial (a number never
 * reused while the node runs, safe to carry across threads).
 *
 * Each leg has a state machine, changed in one place (leg_enter() in
 * session.c):
 *
 *     idle -> new -> early -> active -> ending -> gone
 *               \______\_________\______/
 *
 * idle: no such leg yet; new: INVITE received or sent; early: provisional
 * response with or without media; active: confirmed; ending: BYE or
 * CANCEL sent by us, waiting for the end; gone: ended, with its status.
 * Times of the transitions are kept per leg for the CDR.
 *
 * Everything here runs on pjsua's thread, except session_defer() and
 * session_serial_of_call().
 */

#include <pjsua-lib/pjsua.h>

#include "media.h"
#include "route.h"
#include "engine.h"

struct tad_account;

typedef enum {
    TAD_LEG_IDLE = 0,
    TAD_LEG_NEW,
    TAD_LEG_EARLY,
    TAD_LEG_ACTIVE,
    TAD_LEG_ENDING,
    TAD_LEG_GONE,
} tad_leg_state_t;

typedef struct {
    pjsua_player_id     id;
    pjsua_conf_port_id  port;
    int                 tag;
    unsigned            gen;    /* tells a stale end-of-file from a live one */
} tad_player_t;

typedef struct tad_session tad_session_t;
typedef struct tad_room tad_room_t;

typedef enum { TAD_ROLE_SPEAKER, TAD_ROLE_LISTENER } tad_role_t;

/* A session's place in a room (room.h); embedded in the session. */
typedef struct tad_member {
    PJ_DECL_LIST_MEMBER(struct tad_member);
    tad_session_t       *session;
    struct tad_room     *room;       /* NULL: not in a room */
    tad_role_t           role;
    pj_bool_t           muted;
} tad_member_t;

typedef struct {
    tad_session_t       *owner;
    tad_leg_t            which;
    pjsua_call_id       id;         /* PJSUA_INVALID_ID when idle or gone */
    tad_leg_state_t      state;
    int                 code;       /* last SIP status seen */
    char                uri[256];   /* outgoing legs: the dialled URI */

    /* CDR, wall clock in ms; 0 = not reached */
    pj_int64_t          started_ms, answered_ms, ended_ms;

    tad_player_t         player;

    /* media watchdog */
    pj_timer_entry      watch;
    long                watch_mark;

    /* key of the call id table: a copy of id while registered */
    pjsua_call_id       key;
    pj_hash_entry_buf   hentry;
} tad_leg_info_t;

/* The message the caller is leaving (voicemail.h) */
typedef struct {
    pjsua_recorder_id   recorder;   /* PJSUA_INVALID_ID: none */
    pj_str_t            path;       /* .part.wav while recording */
    char                id[37], mailbox[32];
    char                from[256];  /* who the caller is, as SIP has it */
    pj_int64_t          at_ms;      /* wall clock */
    unsigned            started, voice_from, voice_to;     /* ticks, ms */
    unsigned            min_ms;
    unsigned            loud, peak; /* frames with speech; the loudest level */

    /* of all the call's recordings, for its CDR */
    pj_bool_t           kept;       /* one is a message */
    const char          *dropped;   /* why the last one is none, or NULL */
} tad_message_t;

struct tad_session {
    PJ_DECL_LIST_MEMBER(struct tad_session);
    pj_pool_t              *pool;
    unsigned                serial;
    char                    uuid[37];
    pj_int64_t              created_ms;

    struct tad_account      *account;    /* held while the session lives */
    tad_route_t              route;
    pjsua_acc_id            acc_id;     /* pjsua account for B legs */

    const tad_controller_t  *ctl;
    void                   *ctl_data;   /* the controller's own state */
    void                   *observer;   /* remote.c, for calls it reports
                                         * but does not drive */
    pj_bool_t               local_end;  /* the node hung up or rejected */
    pj_bool_t               outgoing;   /* the A leg is a call we made */
    pj_bool_t               no_answer;  /* outgoing: it rang for too long */

    tad_leg_info_t           leg[TAD_LEG_COUNT];
    pj_bool_t               transferred;    /* REFER succeeded */
    pj_bool_t               closing;        /* done, freed on the next turn */

    /* tone generator and in-band detector, on the A leg */
    pjsua_conf_port_id      tone_slot, detect_slot;
    pjmedia_port           *tone_port, *detect_port;

    /* recorder */
    pjsua_recorder_id       recorder;
    pj_str_t                rec_path;       /* null-terminated */
    char                    rec_id[64];     /* protocol id; "" = none */

    tad_message_t           message;

    tad_member_t             member;         /* room membership */

    engine_state_t          engine;     /* the scenario engine's, engine.h */

    pj_hash_entry_buf       uuid_entry, serial_entry;
};

int  session_module_init(unsigned max_sessions);

/* A UUIDv7 (time-ordered) as 36 characters. */
void session_new_uuid(char out[37]);

void session_module_shutdown(void);   /* after pjsua_destroy() */

/* A new call on account acc: the session, or NULL with a reason
 * (static string) to refuse with 486. */
tad_session_t *session_open(struct tad_account *acc, const tad_route_t *route,
                           pjsua_call_id call_id, const char **why);

/* Lookups; NULL if none. session_of_call also tells which leg. */
tad_session_t *session_of_call(pjsua_call_id call_id, tad_leg_t *leg);
tad_session_t *session_by_uuid(const char *uuid);
tad_session_t *session_by_serial(unsigned serial);

/* Visit every session; stop when fn returns non-zero. */
void session_foreach(int (*fn)(tad_session_t *s, void *arg), void *arg);

/* Sessions in progress, and those recording. */
unsigned session_count(void);
unsigned session_count_recording(void);

/* pjsua's callbacks, forwarded by the node. */
void session_on_call_state(pjsua_call_id call_id, pjsip_event *e);
void session_on_media_state(pjsua_call_id call_id);
void session_on_digit(tad_session_t *s, int digit, unsigned method);
void session_on_transfer_done(tad_session_t *s);

/* Legs, for media.c */
pj_bool_t session_leg_up(const tad_session_t *s, tad_leg_t leg);
pj_bool_t session_leg_media(const tad_session_t *s, tad_leg_t leg);
pjsua_conf_port_id session_leg_port(const tad_session_t *s, tad_leg_t leg);
/* End a leg: BYE, or CANCEL / final status if not answered (code 0 = the
 * default). */
void session_leg_end(tad_session_t *s, tad_leg_t leg, unsigned code);
/* A B leg was sent to uri as call_id; detach it again (its end is then
 * not reported). */
void session_leg_b_started(tad_session_t *s, pjsua_call_id call_id,
                           const char *uri);
void session_leg_b_detach(tad_session_t *s);

/* Work for pjsua's thread from any thread (media callbacks). fn runs only
 * if the session still exists. */
typedef void (*session_deferred_fn)(tad_session_t *s, long arg);
pj_status_t session_defer(unsigned serial, session_deferred_fn fn, long arg);
/* The serial of the session whose A leg call_id is, 0 if none; also from
 * any thread. */
unsigned session_serial_of_call(pjsua_call_id call_id);

/* Release a port added to the bridge: removal is asynchronous, so the
 * port must be destroyed through its reference, never freed directly. */
void session_port_drop(pjsua_conf_port_id *slot, pjmedia_port **port);

#endif /* TAD_SESSION_H */
