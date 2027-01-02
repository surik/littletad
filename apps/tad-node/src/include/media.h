/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
#ifndef TAD_MEDIA_H
#define TAD_MEDIA_H

/*
 * Media API: what can be done with a call, and what a call reports back.
 *
 * A call has an A leg (the incoming call, or the outgoing one of an
 * invitation, invite.h) and optionally a B leg (an outgoing call bridged
 * to it, see tad_dial). Primitives act on the call;
 * asynchronous results and call events go to the call's controller, which
 * decides what happens next. The scenario engine (engine.c) is one
 * controller, remote.c (the control plane) the other.
 *
 * All functions run on pjsua's thread (callbacks, timers), like the rest of
 * the server. They return 0 on success.
 */

#include <pjsua-lib/pjsua.h>

#include "cJSON.h"

struct tad_session;

/* in a room (room.h) */
typedef enum { TAD_ROLE_SPEAKER, TAD_ROLE_LISTENER, TAD_ROLE_HOST } tad_role_t;

typedef enum { TAD_LEG_A = 0, TAD_LEG_B = 1, TAD_LEG_COUNT } tad_leg_t;

typedef enum {
    TAD_EV_INCOMING,         /* new call, nothing answered yet: answer it */
    TAD_EV_OUTGOING,         /* new call made for room (invite.h) */
    TAD_EV_EARLY,            /* 18x sent, early media possible */
    TAD_EV_ANSWERED,         /* A leg confirmed (ACK received) */
    TAD_EV_ENDED,            /* A leg gone; the call is being released */
    TAD_EV_DTMF,             /* digit from the A leg */
    TAD_EV_PLAY_DONE,        /* a non-looping playback finished */
    TAD_EV_DIAL_ANSWERED,    /* B leg answered (200 OK) */
    TAD_EV_DIAL_CONFIRMED,   /* B leg confirmed */
    TAD_EV_DIAL_ENDED,       /* B leg ended or failed: code is the status */
    TAD_EV_JOINED,           /* in room, participants: members now */
    TAD_EV_LEFT,             /* out of room: reason TAD_LEFT_*, participants */
    TAD_EV_BLOCK,            /* the scenario entered block (block_type) */
} tad_event_type_t;

typedef struct {
    tad_event_type_t type;
    tad_leg_t        leg;    /* PLAY_DONE */
    int             tag;    /* PLAY_DONE: the tag given to tad_play_list() */
    int             digit;  /* DTMF: '0'..'9', '*', '#', 'A'..'D' */
    unsigned        method; /* DTMF: TAD_DTMF_* (settings.h) */
    int             code;   /* DIAL_ENDED: last SIP status of the B leg */
    pjsip_rx_data  *rdata;  /* INCOMING: the INVITE while it is handled, or NULL */
    const char     *room;   /* OUTGOING, JOINED, LEFT: the room id */
    unsigned        participants;   /* JOINED, LEFT */
    int             reason; /* LEFT: tad_left_t (room.h) */
    const char     *block, *block_type;     /* BLOCK */
} tad_event_t;

typedef struct {
    const char *name;
    void (*on_event)(struct tad_session *call, const tad_event_t *ev);
} tad_controller_t;

/* Deliver an event to the call's controller. Calls the node drives itself
 * are also reported to the control plane (remote_observe). */
void tad_emit(struct tad_session *call, const tad_event_t *ev);

/* Call control */
int  tad_answer(struct tad_session *call, int code);
void tad_hangup(struct tad_session *call);              /* both legs */
/* End an unanswered call with a final status (4xx-6xx). */
int  tad_reject(struct tad_session *call, int code);
int  tad_transfer(struct tad_session *call, const char *uri);  /* REFER */

/* B leg: call uri and bridge it to the A leg. */
int  tad_dial(struct tad_session *call, const char *uri);
/* Start an outgoing call that offers one audio stream and nothing else.
 * `msg` may be NULL. */
pj_status_t tad_make_call(pjsua_acc_id acc, const char *uri,
                         const pjsua_msg_data *msg, pjsua_call_id *id);
/* Drop the B leg without ending the call (no DIAL_ENDED follows). */
void tad_dial_cancel(struct tad_session *call);

/* Playback of one file or of up to 32 one after another. A file name is
 * looked up in the sounds directory (settings), in TAD_STOCK_SOUNDS_DIR,
 * then relative to the working directory. Non-looping playback reports
 * PLAY_DONE with tag; a new playback on the same leg replaces the current
 * one silently. */
#define TAD_STOCK_SOUNDS_DIR "/usr/share/littletad/sounds"
/* Where file is found, by that rule; 0 if it is there. */
/* The directories of path, without its last part. */
void tad_make_dirs(char *path);

int  tad_sound_path(const char *file, char path[256]);
int  tad_play_list(struct tad_session *call, tad_leg_t leg,
                  const char *const files[], unsigned count, pj_bool_t loop,
                  int tag);
void tad_play_stop(struct tad_session *call, tad_leg_t leg);

/* Tones to the A leg */
int  tad_tone(struct tad_session *call, const pjmedia_tone_desc *tone,
             pj_bool_t loop);
int  tad_ringback(struct tad_session *call);  /* 425 Hz, 1 s on / 4 s off */
void tad_tone_stop(struct tad_session *call);

/* Recording of everything the call hears and says, under a recording id,
 * to <recordings dir>/<name>.wav. */
int  tad_record_start_as(struct tad_session *call, const char *rec_id,
                        const char *name);
int  tad_record_stop(struct tad_session *call);

/* A finished recording (of a call or a room), for the control plane. */
typedef struct {
    const char *rec_id;         /* "" when not started by id */
    const char *call;           /* session UUID, or NULL */
    const char *room;           /* room id, or NULL */
    const char *file;           /* path under the recordings directory */
    pj_off_t    bytes;
    unsigned    duration_ms;
    const cJSON *note;          /* what is written next to it, or NULL */
} tad_recording_t;
void tad_set_recording_observer(void (*fn)(const tad_recording_t *r));

/* Shared by call, room and voicemail recorders */
int  tad_recorder_open(pj_pool_t *pool, const char *name, pj_str_t *path,
                      pjsua_recorder_id *id);
/* Stop. The file is completed and renamed a moment later; then note, if
 * any (taken over), is written next to it as <name>.json with duration_ms
 * and bytes added, and the observer is told. */
void tad_recorder_close(pjsua_recorder_id *id, const pj_str_t *path,
                       const char *rec_id, const char *call,
                       const char *room, cJSON *note);
/* Recordings stopped whose file is not complete yet */
unsigned tad_recordings_finishing(void);

#endif /* TAD_MEDIA_H */
