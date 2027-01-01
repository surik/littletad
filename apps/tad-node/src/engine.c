/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/*
 * The scenario engine (docs/scenario.md): runs the blocks of an account's
 * scenario on a call. It reacts to call events (media.h) and drives the
 * call only through the media API and rooms.
 *
 * Every entry into a block bumps a generation number; timers and playback
 * tags carry it, so whatever an earlier block started and that reports
 * late is ignored.
 */
#include <string.h>
#include <pjsua-lib/pjsua.h>

#include "accounts.h"
#include "engine.h"
#include "headers.h"
#include "remote.h"
#include "room.h"
#include "session.h"
#include "voicemail.h"

#define THIS_FILE "engine.c"
#define ST(s) (&(s)->engine)

/* What a playback was for (low bits of its tag) */
#define HOST_KEYS_MAX 40        /* tries of a 4-digit PIN: 37 of 10000 */

enum { K_MAIN, K_INVALID, K_ANNOUNCE, K_CALLEE };

#define PAUSE_SHORT_MS  500
#define PAUSE_LONG_MS   2500

#define BEEP_MS         400

static void enter(tad_session_t *s, int block);

static const sc_block_t *current(tad_session_t *s)
{
    engine_state_t *st = ST(s);
    return st->sc && st->block >= 0 ? &st->sc->blocks[st->block] : NULL;
}

static int tag_of(tad_session_t *s, int kind)
{
    return (int)(((ST(s)->gen & 0x0fffffff) << 2) | (unsigned)kind);
}

/* ---- variables ----------------------------------------------------------- */

static void var_set(tad_session_t *s, const char *name, const char *value)
{
    engine_state_t *st = ST(s);
    engine_var_t *v = NULL;

    for (unsigned i = 0; i < st->var_count && !v; i++)
        if (strcmp(st->vars[i].name, name) == 0)
            v = &st->vars[i];
    if (v == NULL) {
        if (st->var_count == ENGINE_VARS_MAX) {
            PJ_LOG(2, (THIS_FILE, "%s: too many variables, %s dropped",
                       s->uuid, name));
            return;
        }
        v = &st->vars[st->var_count++];
        pj_ansi_strxcpy(v->name, name, sizeof(v->name));
    }
    pj_ansi_strxcpy(v->value, value, sizeof(v->value));
}

static const char *lookup(void *user, const char *name)
{
    tad_session_t *s = user;
    engine_state_t *st = ST(s);

    if (strcmp(name, "call") == 0)
        return s->uuid;
    for (unsigned i = 0; i < st->var_count; i++)
        if (strcmp(st->vars[i].name, name) == 0)
            return st->vars[i].value;
    return NULL;
}

/* The user part of a SIP URI in text (name-addr or plain); "" if none. */
static void uri_user(tad_session_t *s, const pj_str_t *text, char *out,
                     size_t size)
{
    char buf[512];
    pjsip_uri *uri;
    const void *u;

    out[0] = '\0';
    pj_ansi_snprintf(buf, sizeof(buf), "%.*s", (int)text->slen, text->ptr);
    uri = pjsip_parse_uri(s->pool, buf, strlen(buf), PJSIP_PARSE_URI_AS_NAMEADDR);
    u = uri ? pjsip_uri_get_uri(uri) : NULL;
    if (u && (PJSIP_URI_SCHEME_IS_SIP(u) || PJSIP_URI_SCHEME_IS_SIPS(u))) {
        const pjsip_sip_uri *su = u;
        pj_ansi_snprintf(out, size, "%.*s", (int)su->user.slen, su->user.ptr);
    }
}

/* What the scenario may refer to from the call and its INVITE. */
static void read_call(tad_session_t *s, const pjsip_rx_data *rdata)
{
    const scenario_t *sc = ST(s)->sc;
    char buf[ENGINE_VALUE_MAX + 1], name[SC_ID_MAX + 8];
    pjsua_call_info ci;

    if (pjsua_call_get_info(s->leg[TAD_LEG_A].id, &ci) == PJ_SUCCESS) {
        uri_user(s, &ci.remote_info, buf, sizeof(buf));
        var_set(s, "from", buf);
        uri_user(s, &ci.local_info, buf, sizeof(buf));
        var_set(s, "to", buf);
    }
    if (rdata == NULL)
        return;
    for (unsigned i = 0; i < sc->header_count; i++) {
        if (!sip_header(rdata->msg_info.msg, sc->headers[i], buf, sizeof(buf)))
            continue;
        pj_ansi_snprintf(name, sizeof(name), "header.%s", sc->headers[i]);
        var_set(s, name, buf);
    }
}

/* ---- media helpers ------------------------------------------------------- */

/* A file name after ${...}: never one that climbs up (a header may put
 * ".." there), and for scenarios from the control plane only relative
 * names, as in call.play. */
static pj_bool_t file_allowed(tad_session_t *s, const char *name)
{
    if (name[0] == '\0' || strstr(name, ".."))
        return PJ_FALSE;
    return name[0] != '/' || s->account == NULL || s->account->from_file;
}

/* first: a file of ours to play before those of the scenario, or NULL */
static int play_after(tad_session_t *s, tad_leg_t leg, const char *first,
                      const sc_play_t *p, int loop, int kind)
{
    char names[SC_FILES_MAX][256];
    const char *all[SC_FILES_MAX + 1] = { first };
    const char **list = first ? all + 1 : all;

    for (unsigned i = 0; i < p->count; i++) {
        sc_expand(p->files[i], &lookup, s, names[i], sizeof(names[i]));
        if (!file_allowed(s, names[i])) {
            PJ_LOG(2, (THIS_FILE, "%s: file \"%s\" refused", s->uuid, names[i]));
            return -1;
        }
        list[i] = names[i];
    }
    return tad_play_list(s, leg, all, p->count + (first != NULL), loop,
                         tag_of(s, kind));
}

static int play(tad_session_t *s, tad_leg_t leg, const sc_play_t *p,
                int loop, int kind)
{
    return play_after(s, leg, NULL, p, loop, kind);
}

static void timer_start(tad_session_t *s, pj_timer_entry *e, unsigned ms,
                        void (*fn)(pj_timer_heap_t *, pj_timer_entry *))
{
    pj_time_val delay = { (long)(ms / 1000), (long)(ms % 1000) };

    pjsua_cancel_timer(e);
    pj_timer_entry_init(e, (int)(ST(s)->gen & 0x7fffffff), s, fn);
    pjsua_schedule_timer(e, &delay);
}

static int stale(pj_timer_entry *e)
{
    tad_session_t *s = e->user_data;
    return ST(s)->over || e->id != (int)(ST(s)->gen & 0x7fffffff);
}

/* The scenario is over: hang up, or reject a call not answered yet. */
static void end_call(tad_session_t *s, int code)
{
    engine_state_t *st = ST(s);

    if (st->over)
        return;
    st->over = PJ_TRUE;
    st->block = -1;
    pjsua_cancel_timer(&st->timer);
    pjsua_cancel_timer(&st->keys_timer);
    if (st->answered || tad_reject(s, code) != 0)
        tad_hangup(s);
}

static void go(tad_session_t *s, int block)
{
    if (block < 0)
        end_call(s, PJSIP_SC_BUSY_HERE);
    else
        enter(s, block);
}

/* ---- the record block: greeting, beep, message ------------------------------ */

static void rec_fired(pj_timer_heap_t *th, pj_timer_entry *e);

static void rec_done(tad_session_t *s)
{
    const sc_block_t *b = current(s);

    go(s, voicemail_stop(s) ? b->next : b->empty);
}

static void rec_start(tad_session_t *s)
{
    engine_state_t *st = ST(s);
    const sc_block_t *b = current(s);

    tad_tone_stop(s);
    st->rec = REC_ON;
    if (voicemail_start(s, b->mailbox, b->min_s) != 0) {
        PJ_LOG(1, (THIS_FILE, "%s: %s: cannot record", s->uuid, b->id));
        go(s, b->full);
        return;
    }
    timer_start(s, &st->timer, VOICEMAIL_LISTEN_MS, &rec_fired);
}

static void rec_beep(tad_session_t *s)
{
    engine_state_t *st = ST(s);
    pjmedia_tone_desc tone;

    st->rec = REC_BEEP;
    pj_bzero(&tone, sizeof(tone));
    tone.freq1 = 1000;
    tone.on_msec = BEEP_MS;
    if (!current(s)->beep || tad_tone(s, &tone, PJ_FALSE) != 0) {
        rec_start(s);
        return;
    }
    timer_start(s, &st->timer, BEEP_MS + 100, &rec_fired);
}

static void rec_fired(pj_timer_heap_t *th, pj_timer_entry *e)
{
    tad_session_t *s = e->user_data;
    const sc_block_t *b;
    unsigned running, silent;

    PJ_UNUSED_ARG(th);
    if (stale(e))
        return;
    if (ST(s)->rec == REC_BEEP) {
        rec_start(s);
        return;
    }
    b = current(s);
    voicemail_listen(s, &running, &silent);
    if (running >= b->max_s * 1000 ||
        (b->silence_s && silent >= b->silence_s * 1000))
        rec_done(s);
    else
        timer_start(s, &ST(s)->timer, VOICEMAIL_LISTEN_MS, &rec_fired);
}

/* A key skips the greeting; the until key ends the message. */
static void rec_key(tad_session_t *s, int key)
{
    engine_state_t *st = ST(s);

    if (st->rec == REC_GREETING) {
        tad_play_stop(s, TAD_LEG_A);
        rec_beep(s);
    } else if (st->rec == REC_ON && key == current(s)->until) {
        rec_done(s);
    }
}

/* ---- keys ------------------------------------------------------------------ */

static void collect_start(tad_session_t *s);

static void silence_fired(pj_timer_heap_t *th, pj_timer_entry *e)
{
    PJ_UNUSED_ARG(th);
    if (!stale(e))
        go(e->user_data, current(e->user_data)->silence_next);
}

static void silence_arm(tad_session_t *s)
{
    const sc_block_t *b = current(s);

    if (b->silence_s)
        timer_start(s, &ST(s)->timer, b->silence_s * 1000, &silence_fired);
}

static void after_invalid(tad_session_t *s)
{
    const sc_block_t *b = current(s);

    if (b->invalid_next >= 0)
        go(s, b->invalid_next);
    else
        collect_start(s);           /* ask again */
}

static void invalid(tad_session_t *s)
{
    engine_state_t *st = ST(s);
    const sc_block_t *b = current(s);

    PJ_LOG(4, (THIS_FILE, "%s: %s: invalid input \"%s\"", s->uuid, b->id,
               b->type == SC_ROOM ? "(a PIN)" : st->keys));
    st->keys[0] = '\0';
    st->key_count = 0;
    st->invalid_count++;
    if (b->attempts && st->invalid_count >= b->attempts) {
        go(s, b->exhausted);
        return;
    }
    if (b->invalid_play.count) {
        pjsua_cancel_timer(&st->timer);
        st->in_invalid = PJ_TRUE;
        if (play(s, TAD_LEG_A, &b->invalid_play, 0, K_INVALID) == 0)
            return;
        st->in_invalid = PJ_FALSE;
    }
    after_invalid(s);
}

static void take_input(tad_session_t *s, const char *save_as, int next)
{
    engine_state_t *st = ST(s);

    var_set(s, "digits", st->keys);
    if (save_as)
        var_set(s, save_as, st->keys);
    go(s, next);
}

/* input: is it one of the values the block takes, if it lists them? */
static pj_bool_t accepted(const sc_block_t *b, const char *keys)
{
    for (unsigned i = 0; i < b->accept_count; i++)
        if (strcmp(b->accept[i], keys) == 0)
            return PJ_TRUE;
    return b->accept_count == 0;
}

static void room_announce(tad_session_t *s);

/* room by PIN: do the keys open one? Then go on to it. */
static pj_bool_t room_pin(tad_session_t *s)
{
    engine_state_t *st = ST(s);
    const sc_block_t *b = current(s);
    tad_role_t role;
    const tad_room_conf_t *r = room_by_pin(st->keys, &role);
    unsigned i;

    if (r == NULL)
        return PJ_FALSE;
    for (i = 0; i < b->room_count && strcmp(b->rooms[i], r->id) != 0; i++)
        ;
    if (b->room_count && i == b->room_count)
        return PJ_FALSE;                /* the PINs of other rooms are wrong */
    st->role = role;
    pj_ansi_strxcpy(st->room, r->id, sizeof(st->room));
    st->asking = PJ_FALSE;
    st->keys[0] = '\0';
    st->key_count = 0;
    pjsua_cancel_timer(&st->timer);
    pjsua_cancel_timer(&st->keys_timer);
    room_announce(s);
    return PJ_TRUE;
}

/* The caller paused (or ended the input): decide. */
static void keys_decide(tad_session_t *s)
{
    engine_state_t *st = ST(s);
    const sc_block_t *b = current(s);

    if (b->type == SC_ROOM) {
        if (!room_pin(s))
            invalid(s);
        return;
    }
    if (b->type == SC_MENU) {
        for (unsigned i = 0; i < b->option_count; i++) {
            if (sc_mask_match(b->options[i].keys, st->keys)) {
                take_input(s, NULL, b->options[i].next);
                return;
            }
        }
    } else if ((b->until ? st->key_count > 0
                         : sc_mask_match(b->mask, st->keys)) &&
               accepted(b, st->keys)) {
        take_input(s, b->save_as, b->next);
        return;
    }
    invalid(s);
}

static void keys_fired(pj_timer_heap_t *th, pj_timer_entry *e)
{
    PJ_UNUSED_ARG(th);
    if (!stale(e))
        keys_decide(e->user_data);
}

static unsigned pause_ms(tad_session_t *s)
{
    const sc_block_t *b = current(s);
    const char *in = ST(s)->keys;

    if (b->type == SC_INPUT)
        return sc_mask_can_grow(b->mask, in) ? PAUSE_LONG_MS : PAUSE_SHORT_MS;
    for (unsigned i = 0; i < b->option_count; i++)
        if (sc_mask_can_grow(b->options[i].keys, in))
            return PAUSE_LONG_MS;
    return PAUSE_SHORT_MS;
}

static void answer_pause_over(tad_session_t *s);

static void room_of(tad_session_t *s, const sc_block_t *b, char *id, size_t size);
static void room_join_now(tad_session_t *s);

/* A key in the room or on the way into it: the last ones typed may be the
 * PIN of the host. Not for ever, so that nobody tries them all. */
static void host_key(tad_session_t *s, int key)
{
    engine_state_t *st = ST(s);
    const sc_block_t *b = current(s);
    char id[64];
    const char *pin;
    size_t len;

    room_of(s, b, id, sizeof(id));
    pin = room_host_pin(id);
    len = strlen(pin);
    if (len == 0 || st->role == TAD_ROLE_HOST || st->host_tries >= HOST_KEYS_MAX)
        return;
    st->host_tries++;
    if (st->key_count == ROOM_PIN_MAX)
        memmove(st->keys, st->keys + 1, st->key_count--);
    st->keys[st->key_count++] = (char)key;
    st->keys[st->key_count] = '\0';
    if (st->key_count < len || strcmp(st->keys + st->key_count - len, pin) != 0)
        return;
    st->role = TAD_ROLE_HOST;
    if (s->member.room)
        room_join(s, id, st->role, s->member.muted, 0);
    else {
        tad_play_stop(s, TAD_LEG_A);
        room_join_now(s);
    }
}

static void on_key(tad_session_t *s, int key)
{
    engine_state_t *st = ST(s);
    const sc_block_t *b;

    /* pressed before the first sound: do not lose it */
    if (st->pausing)
        answer_pause_over(s);
    b = current(s);
    if (b == NULL || st->pending >= 0)
        return;
    if (b->type == SC_TONE) {
        if (b->any_key >= 0)
            go(s, b->any_key);
        return;
    }
    if (b->type == SC_RECORD) {
        rec_key(s, key);
        return;
    }
    if (b->type == SC_ROOM && !st->asking) {
        host_key(s, key);
        return;
    }
    if (b->type != SC_MENU && b->type != SC_INPUT && !st->asking)
        return;

    /* barge-in: a key stops the prompt or the invalid message */
    tad_play_stop(s, TAD_LEG_A);
    st->in_invalid = PJ_FALSE;
    silence_arm(s);

    if (b->type == SC_INPUT && b->until) {
        if (key == b->until) {
            keys_decide(s);
            return;
        }
        if (st->key_count < b->max) {
            st->keys[st->key_count++] = (char)key;
            st->keys[st->key_count] = '\0';
        }
        if (st->key_count == b->max)
            keys_decide(s);
        return;
    }
    if (st->key_count < SC_KEYS_MAX) {
        st->keys[st->key_count++] = (char)key;
        st->keys[st->key_count] = '\0';
    }
    if (b->type == SC_ROOM) {
        /* a PIN that is one is complete; a wrong one only when it is as long
         * as they get, on #, or after a pause */
        unsigned longest = room_pin_longest();
        if (key == '#' && st->key_count > 1)
            st->keys[--st->key_count] = '\0';
        if (room_pin(s))
            return;
        if (key == '#' || st->key_count >= (longest ? longest : ROOM_PIN_MAX)) {
            invalid(s);
            return;
        }
        timer_start(s, &st->keys_timer, PAUSE_LONG_MS, &keys_fired);
        return;
    }
    timer_start(s, &st->keys_timer, pause_ms(s), &keys_fired);
}

/* menu, input, room by PIN: play the prompt and wait for keys */
static void collect_start(tad_session_t *s)
{
    engine_state_t *st = ST(s);
    const sc_block_t *b = current(s);

    st->keys[0] = '\0';
    st->key_count = 0;
    st->in_invalid = PJ_FALSE;
    pjsua_cancel_timer(&st->keys_timer);
    if (b->play.count)
        play(s, TAD_LEG_A, &b->play, b->play.loop, K_MAIN);
    silence_arm(s);
}

/* ---- blocks ------------------------------------------------------------------ */

static void block_timer_fired(pj_timer_heap_t *th, pj_timer_entry *e)
{
    tad_session_t *s = e->user_data;
    const sc_block_t *b;

    PJ_UNUSED_ARG(th);
    if (stale(e))
        return;
    b = current(s);
    switch (b->type) {
    case SC_ANSWER:
        ST(s)->pending = b->next;
        ST(s)->answer_sent = PJ_TRUE;
        tad_answer(s, PJSIP_SC_OK);
        break;
    case SC_DIAL:
        PJ_LOG(4, (THIS_FILE, "%s: %s: no answer in %u s", s->uuid, b->id,
                   b->timeout_s));
        tad_dial_cancel(s);
        go(s, b->failed);
        break;
    default:                            /* tone, wait */
        go(s, b->next);
        break;
    }
}

static void room_full_at(tad_session_t *s, const sc_block_t *b)
{
    PJ_LOG(3, (THIS_FILE, "%s: %s: the room is full", s->uuid, b->id));
    if (b->full >= 0)
        go(s, b->full);
    else
        end_call(s, PJSIP_SC_BUSY_HERE);
}

/* The room of the block: the one of the PIN, or the one it names. */
static void room_of(tad_session_t *s, const sc_block_t *b, char *id, size_t size)
{
    if (b->by_pin)
        pj_ansi_strxcpy(id, ST(s)->room, size);
    else
        sc_expand(b->room, &lookup, s, id, size);
}

static tad_role_t role_of(tad_session_t *s, const sc_block_t *b)
{
    return b->by_pin || ST(s)->role == TAD_ROLE_HOST ? ST(s)->role
         : b->listener ? TAD_ROLE_LISTENER : TAD_ROLE_SPEAKER;
}

static void room_join_now(tad_session_t *s)
{
    const sc_block_t *b = current(s);
    char id[64];

    room_of(s, b, id, sizeof(id));
    if (id[0] == '\0') {
        PJ_LOG(2, (THIS_FILE, "%s: %s: empty room id", s->uuid, b->id));
        end_call(s, PJSIP_SC_NOT_FOUND);
        return;
    }
    if (room_records(id) && !ST(s)->told) {
        /* the PIN of the host cut it short, or the room is a new one */
        room_announce(s);
        return;
    }
    if (room_join(s, id, role_of(s, b), b->muted, b->max_participants) != 0)
        room_full_at(s, b);
}

/* The announcement, then the room; a full one is not announced first. Who
 * will wait for the host is told so instead. That the room is recorded comes
 * before all that, and nobody gets in without it. */
static void room_announce(tad_session_t *s)
{
    static const sc_play_t wait = { .files = { "wait_host.wav" }, .count = 1 };
    static const sc_play_t nothing = { .count = 0 };
    engine_state_t *st = ST(s);
    const sc_block_t *b = current(s);
    const char *first;
    char id[64], path[256];
    pj_bool_t waits;

    room_of(s, b, id, sizeof(id));
    first = room_records(id) && !st->told ? ROOM_RECORDED_WAV : NULL;
    st->telling = first != NULL;
    waits = room_waits(id, role_of(s, b)) &&
            tad_sound_path("wait_host.wav", path) == 0;
    if (room_full(id, role_of(s, b)))
        room_full_at(s, b);
    else if ((first || waits || b->announce.count) &&
             play_after(s, TAD_LEG_A, first, waits ? &wait : &b->announce, 0,
                        K_ANNOUNCE) == 0)
        return;
    else if (first == NULL)
        room_join_now(s);
    else if (play_after(s, TAD_LEG_A, first, &nothing, 0, K_ANNOUNCE) != 0) {
        PJ_LOG(1, (THIS_FILE, "%s: %s: cannot be told that the room is "
                   "recorded", s->uuid, b->id));
        end_call(s, PJSIP_SC_INTERNAL_SERVER_ERROR);
    }
}

/* Scenarios from the control plane may call only where dial_allow says;
 * those of the configuration file anywhere. */
static pj_bool_t may_call(tad_session_t *s, const sc_block_t *b, const char *uri)
{
    if (s->account == NULL || s->account->from_file || remote_dial_allowed(uri))
        return PJ_TRUE;
    PJ_LOG(2, (THIS_FILE, "%s: %s: %s is not in dial_allow", s->uuid, b->id, uri));
    return PJ_FALSE;
}

static void dial_now(tad_session_t *s)
{
    const sc_block_t *b = current(s);
    char uri[256];

    sc_expand(b->uri, &lookup, s, uri, sizeof(uri));
    if (!may_call(s, b, uri)) {
        go(s, b->failed);
        return;
    }
    if (tad_dial(s, uri) != 0) {
        PJ_LOG(2, (THIS_FILE, "%s: %s: cannot call %s", s->uuid, b->id, uri));
        go(s, b->failed);
        return;
    }
    timer_start(s, &ST(s)->timer, b->timeout_s * 1000, &block_timer_fired);
}

static pj_bool_t needs_answer(sc_type_t t)
{
    return t != SC_ANSWER && t != SC_WAIT && t != SC_HANGUP && t != SC_HOURS;
}

static void enter(tad_session_t *s, int i)
{
    engine_state_t *st = ST(s);
    const sc_block_t *b = &st->sc->blocks[i];
    char buf[256];

    if (st->over)
        return;
    if (i != st->block)
        st->invalid_count = 0;
    st->gen++;
    st->block = i;
    st->connected = st->in_invalid = st->asking = PJ_FALSE;
    st->role = TAD_ROLE_SPEAKER;
    st->telling = st->told = PJ_FALSE;
    st->keys[0] = '\0';
    st->key_count = 0;
    pjsua_cancel_timer(&st->timer);
    pjsua_cancel_timer(&st->keys_timer);
    tad_play_stop(s, TAD_LEG_A);
    tad_tone_stop(s);
    PJ_LOG(4, (THIS_FILE, "%s: block %s", s->uuid, b->id));
    if (!st->resumed) {
        tad_event_t ev = { .type = TAD_EV_BLOCK, .block = b->id,
                          .block_type = sc_type_name(b->type) };
        tad_emit(s, &ev);
    }
    st->resumed = PJ_FALSE;

    if (!st->answered && needs_answer(b->type)) {
        /* a room that is full refuses the call before it is answered */
        if (b->type == SC_ROOM && !b->by_pin) {
            sc_expand(b->room, &lookup, s, buf, sizeof(buf));
            if (room_full(buf, role_of(s, b))) {
                room_full_at(s, b);
                return;
            }
        }
        st->pending = i;
        if (!st->answer_sent) {
            st->answer_sent = PJ_TRUE;
            tad_answer(s, PJSIP_SC_OK);
        }
        return;
    }

    switch (b->type) {
    case SC_ANSWER:
        if (st->answered) {
            go(s, b->next);
        } else if (b->ring_s) {
            tad_answer(s, PJSIP_SC_RINGING);
            timer_start(s, &st->timer, b->ring_s * 1000, &block_timer_fired);
        } else {
            st->pending = b->next;
            st->answer_sent = PJ_TRUE;
            tad_answer(s, PJSIP_SC_OK);
        }
        break;
    case SC_MESSAGE:
        if (play(s, TAD_LEG_A, &b->play, b->play.loop, K_MAIN) != 0 &&
            !b->play.loop)
            go(s, b->next);             /* nothing to play: carry on */
        break;
    case SC_MENU:
    case SC_INPUT:
        collect_start(s);
        break;
    case SC_TONE:
        tad_tone(s, &b->tone, PJ_TRUE);
        if (b->seconds)
            timer_start(s, &st->timer, b->seconds * 1000, &block_timer_fired);
        break;
    case SC_ROOM:
        st->asking = b->by_pin != 0;
        if (st->asking)
            collect_start(s);
        else
            room_announce(s);
        break;
    case SC_DIAL:
        dial_now(s);
        break;
    case SC_TRANSFER:
        sc_expand(b->uri, &lookup, s, buf, sizeof(buf));
        if (!may_call(s, b, buf)) {
            end_call(s, PJSIP_SC_FORBIDDEN);
            break;
        }
        if (tad_transfer(s, buf) != 0) {
            PJ_LOG(2, (THIS_FILE, "%s: %s: cannot transfer to %s", s->uuid,
                       b->id, buf));
            end_call(s, PJSIP_SC_SERVICE_UNAVAILABLE);
        }
        break;
    case SC_WAIT:
        timer_start(s, &st->timer, b->seconds * 1000, &block_timer_fired);
        break;
    case SC_HANGUP:
        end_call(s, b->code);
        break;
    case SC_RECORD:
        if (voicemail_full(b->mailbox, b->max_messages)) {
            PJ_LOG(2, (THIS_FILE, "%s: %s: mailbox %s is full", s->uuid, b->id,
                       b->mailbox));
            go(s, b->full);
            break;
        }
        st->rec = REC_GREETING;
        if (b->play.count == 0 ||
            play(s, TAD_LEG_A, &b->play, 0, K_MAIN) != 0)
            rec_beep(s);
        break;
    case SC_HOURS: {
        int to = sc_hours_next(b, time(NULL));
        PJ_LOG(4, (THIS_FILE, "%s: %s: %s", s->uuid, b->id,
                   to == b->next ? "open" : to == b->closed ? "closed" : "holiday"));
        go(s, to);
        break;
    }
    }
}

/* ---- events -------------------------------------------------------------- */

static void on_play_done(tad_session_t *s, const tad_event_t *ev)
{
    engine_state_t *st = ST(s);
    const sc_block_t *b = current(s);

    if (b == NULL || (ev->tag >> 2) != (int)(st->gen & 0x0fffffff))
        return;
    switch (ev->tag & 3) {
    case K_MAIN:
        if (b->type == SC_MESSAGE)
            go(s, b->next);
        else if (b->type == SC_RECORD && st->rec == REC_GREETING)
            rec_beep(s);
        break;
    case K_INVALID:
        if (st->in_invalid) {
            st->in_invalid = PJ_FALSE;
            after_invalid(s);
        }
        break;
    case K_ANNOUNCE:
        st->told |= st->telling;
        room_join_now(s);
        break;
    default:
        break;
    }
}

/* The call is answered and the audio had a moment to open: start. */
static void answer_pause_over(tad_session_t *s)
{
    engine_state_t *st = ST(s);
    int next = st->pending;

    st->pausing = PJ_FALSE;
    if (st->over || next < 0)
        return;
    st->pending = -1;
    st->resumed = next == st->block;    /* reported already */
    enter(s, next);
}

static void answer_pause_fired(pj_timer_heap_t *th, pj_timer_entry *e)
{
    PJ_UNUSED_ARG(th);
    if (!stale(e) && ST((tad_session_t *)e->user_data)->pausing)
        answer_pause_over(e->user_data);
}

static void on_dial_ended(tad_session_t *s, int code)
{
    engine_state_t *st = ST(s);
    const sc_block_t *b = current(s);

    if (b == NULL || b->type != SC_DIAL)
        return;
    if (st->connected) {
        tad_hangup(s);                   /* the callee hung up (SPEC B3) */
        return;
    }
    PJ_LOG(4, (THIS_FILE, "%s: %s: the call failed (%d)", s->uuid, b->id,
               code));
    pjsua_cancel_timer(&st->timer);
    go(s, b->failed);
}

static void ivr_on_event(tad_session_t *s, const tad_event_t *ev)
{
    engine_state_t *st = ST(s);
    const sc_block_t *b = current(s);

    switch (ev->type) {
    case TAD_EV_INCOMING:
        pj_bzero(st, sizeof(*st));
        st->block = st->pending = -1;
        st->sc = s->account ? s->route.scenario : NULL;
        if (st->sc == NULL) {
            /* an account of the control plane without a scenario */
            st->over = PJ_TRUE;
            tad_reject(s, PJSIP_SC_SERVICE_UNAVAILABLE);
            break;
        }
        read_call(s, ev->rdata);
        enter(s, st->sc->start);
        break;

    case TAD_EV_ANSWERED:
        st->answered = PJ_TRUE;
        if (st->pending >= 0 && !st->over) {
            unsigned ms = b && b->type == SC_ANSWER ? b->pause_ms
                                                    : SC_ANSWER_PAUSE_MS;
            /* a caller of a room is in it at once: it may be full now */
            if (st->sc->blocks[st->pending].type == SC_ROOM &&
                !st->sc->blocks[st->pending].by_pin)
                ms = 0;
            st->pausing = PJ_TRUE;
            if (ms)
                timer_start(s, &st->timer, ms, &answer_pause_fired);
            else
                answer_pause_over(s);
        }
        break;

    case TAD_EV_ENDED:
        st->over = PJ_TRUE;
        st->block = -1;
        pjsua_cancel_timer(&st->timer);
        pjsua_cancel_timer(&st->keys_timer);
        break;

    case TAD_EV_DTMF:
        on_key(s, ev->digit);
        break;

    case TAD_EV_PLAY_DONE:
        on_play_done(s, ev);
        break;

    case TAD_EV_DIAL_ANSWERED:
        if (b && b->type == SC_DIAL) {
            st->connected = PJ_TRUE;
            pjsua_cancel_timer(&st->timer);
        }
        break;

    case TAD_EV_DIAL_CONFIRMED:
        if (b && b->type == SC_DIAL && b->callee.count)
            play(s, TAD_LEG_B, &b->callee, 0, K_CALLEE);
        break;

    case TAD_EV_DIAL_ENDED:
        on_dial_ended(s, ev->code);
        break;

    case TAD_EV_OUTGOING:             /* never a scenario's call */
    case TAD_EV_EARLY:
    case TAD_EV_JOINED:
    case TAD_EV_BLOCK:
    case TAD_EV_LEFT:
        break;
    }
}

const tad_controller_t scenario_controller = {
    .name = "scenario",
    .on_event = &ivr_on_event,
};
