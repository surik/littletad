/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
#ifndef TAD_ROOM_H
#define TAD_ROOM_H

/*
 * Rooms: conferences of calls on this node.
 *
 * A room is created by the first join with its id and destroyed when its
 * last member leaves (or it is closed). Members are sessions (their A
 * leg). Who hears whom is worked out from the members' roles:
 *
 *   - a speaker or host that is not muted is heard by every other member, by the
 *     other members' own recorders and by the room's recorder;
 *   - a listener, or a muted speaker, hears the room but is not heard;
 *   - nobody hears themselves;
 *   - an announcement (room_play) is heard by everyone and recorded.
 *
 * Rooms may be set up beforehand (rooms_configure): a room that is gets its
 * member limit from there, and callers find it by its PIN (room_by_pin). It
 * still exists only while somebody is in it.
 *
 * Such a room may have a host. With wait_for_host its members hear music and
 * not each other until the first host is there; the room is open then, and
 * stays so. With end_after_host_s it ends that long after the last host left,
 * unless one comes back: a dropped call does not end the meeting. The member
 * limit does not keep a host out.
 *
 * A member may join before its call has media; it is wired in when the
 * media comes up (room_member_media). Everything runs on pjsua's thread.
 */

#include <cJSON.h>
#include <pjsua-lib/pjsua.h>

#include "session.h"

/* tad_role_t, tad_member_t: session.h */

typedef enum { TAD_LEFT_HANGUP, TAD_LEFT_LEFT, TAD_LEFT_CLOSED } tad_left_t;

struct tad_room {
    PJ_DECL_LIST_MEMBER(struct tad_room);
    pj_pool_t          *pool;
    char                id[64];
    unsigned            serial;
    pj_int64_t          created_ms;
    unsigned            max;            /* member limit */
    unsigned            count;
    tad_member_t         members;        /* list head */
    pj_bool_t           open;           /* not waiting for the host */
    pj_timer_entry      ending;         /* the host left */

    /* what they hear while they wait */
    pjsua_player_id     hold;
    pjsua_conf_port_id  hold_port;

    /* announcement */
    pjsua_player_id     player;
    pjsua_conf_port_id  player_port;
    char                play_tag[64];
    unsigned            play_gen;

    /* recording of the mix */
    pjsua_recorder_id   recorder;
    pj_str_t            rec_path;       /* .part.wav while recording */
    char                rec_id[64];
    pj_bool_t           record;         /* as set up; who joins was told */
    cJSON              *rec_note;       /* of a recording as set up */
    unsigned            rec_peak;       /* the most people during it */

    pj_hash_entry_buf   hentry;
};

/* A room set up beforehand (node.configure, protocol.md 3.1). */
#define ROOM_PIN_MIN    4
#define ROOM_PIN_MAX    8
#define ROOM_CONF_MAX   256

typedef struct {
    char        id[64];
    char        pin[ROOM_PIN_MAX + 1];
    char        listen_pin[ROOM_PIN_MAX + 1];   /* "": none */
    char        host_pin[ROOM_PIN_MAX + 1];     /* "": none */
    pj_bool_t   wait_for_host;
    int         end_after_host;                 /* seconds; -1: it goes on */
    pj_bool_t   record;
    unsigned    max;                            /* 0: max_room_members */
} tad_room_conf_t;

/* What rooms report besides call events (TAD_EV_JOINED, TAD_EV_LEFT). */
typedef struct {
    void (*play_done)(const tad_room_t *room, const char *tag);
    void (*closed)(const tad_room_t *room);
} tad_room_observer_t;

int  room_module_init(void);
void room_set_observer(const tad_room_observer_t *o);

tad_room_t *room_find(const char *id);
unsigned   room_count(void);
void       room_foreach(void (*fn)(tad_room_t *r, void *arg), void *arg);

/* The rooms set up beforehand from now on; takes list (malloc). Callers stay
 * in the rooms they are in; new limits are for those who come later. A room
 * that no longer waits for a host is opened. */
void       rooms_configure(tad_room_conf_t *list, unsigned count);

/* The room a PIN is for, and as what it lets a caller in; NULL: none. No PIN
 * begins with another, so a PIN that is one is complete. */
const tad_room_conf_t *room_by_pin(const char *pin, tad_role_t *role);

/* The length of the longest PIN; 0: there are no rooms. */
unsigned   room_pin_longest(void);

/* Would a join to id as role be refused for being full? */
pj_bool_t room_full(const char *id, tad_role_t role);

/* Would somebody who joins id as role wait for the host? */
pj_bool_t room_waits(const char *id, tad_role_t role);

/* Whether who joins room id will be recorded, and has to be told before: with
 * the sound file ROOM_RECORDED_WAV. Without that file nothing is recorded. */
#define ROOM_RECORDED_WAV "room_recorded.wav"
pj_bool_t room_records(const char *id);

/* The PIN that makes a caller the host of room id; "": there is none. */
const char *room_host_pin(const char *id);

/* A member who may still type that PIN: their keys are not for the others. */
pj_bool_t room_takes_host(const tad_session_t *s);

/* Is s in a room that waits for its host? */
pj_bool_t room_waiting(const tad_session_t *s);

/* "speaker", "listener" or "host" */
const char *room_role_name(tad_role_t role);

/* Put s into room id (created if need be, with limit max; 0 = the
 * configured max_room_members; a room set up beforehand has its own). A session in another room leaves it first.
 * 0, or -1 if the room is full. Reports TAD_EV_JOINED to the session's
 * controller. */
int  room_join(tad_session_t *s, const char *id, tad_role_t role,
               pj_bool_t muted, unsigned max);

/* Take s out of its room; reports TAD_EV_LEFT. No-op if not in one. */
void room_leave(tad_session_t *s, tad_left_t why);

/* Mute or unmute s in its room; -1 if not in one. */
int  room_mute(tad_session_t *s, pj_bool_t muted);

/* The session's media came up or changed: wire it in again. */
void room_member_media(tad_session_t *s);

/* Members of s's room other than s that have media, up to max; for
 * forwarding digits. */
unsigned room_peers(tad_session_t *s, pjsua_call_id *calls, unsigned max);

/* Play files (paths) into the room, replacing an announcement in
 * progress; play_done reports the end with tag. */
int  room_play(tad_room_t *r, const char *const files[], unsigned count,
               const char *tag);

/* End the room: hang the members up, or take them out. */
void room_close(tad_room_t *r, pj_bool_t hangup);

/* Record the mix to <recordings dir>/<name>.wav under recording id rec_id.
 * -1 if it is already recording or the file cannot be made. */
int  room_record_start(tad_room_t *r, const char *rec_id, const char *name);
void room_record_stop(tad_room_t *r);

#endif /* TAD_ROOM_H */
