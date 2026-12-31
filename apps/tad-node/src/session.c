/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/* Sessions: one call through the node. See session.h. */
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

#include "accounts.h"
#include "dtmf.h"
#include "engine.h"
#include "node.h"
#include "remote.h"
#include "session.h"
#include "headers.h"
#include "room.h"
#include "voicemail.h"

#define THIS_FILE "session.c"

/* the caller is called back this long after hanging up */

static struct {
    pj_pool_t      *pool;
    pj_hash_table_t *by_call, *by_uuid, *by_serial;
    tad_session_t    list;
    unsigned        count;
    unsigned        next_serial;
} sm;

static pj_int64_t wall_ms(void)
{
    pj_time_val tv;
    pj_gettimeofday(&tv);
    return (pj_int64_t)tv.sec * 1000 + tv.msec;
}

/* UUIDv7: 48 bits of ms time, then random bits. */
void session_new_uuid(char out[37])
{
    static const char hex[] = "0123456789abcdef";
    pj_uint8_t b[16];
    pj_int64_t ms = wall_ms();
    char *o = out;

    for (int i = 0; i < 6; i++)
        b[i] = (pj_uint8_t)(ms >> (40 - 8 * i));
    for (int i = 6; i < 16; i++)
        b[i] = (pj_uint8_t)pj_rand();
    b[6] = (pj_uint8_t)((b[6] & 0x0f) | 0x70);
    b[8] = (pj_uint8_t)((b[8] & 0x3f) | 0x80);
    for (int i = 0; i < 16; i++) {
        *o++ = hex[b[i] >> 4];
        *o++ = hex[b[i] & 15];
        if (i == 3 || i == 5 || i == 7 || i == 9)
            *o++ = '-';
    }
    *o = '\0';
}

/* ---- module ---------------------------------------------------------- */

int session_module_init(unsigned max_sessions)
{
    unsigned size = max_sessions * 2 + 1;

    sm.pool = pjsua_pool_create("sessions", 4096, 4096);
    if (sm.pool == NULL)
        return -1;
    sm.by_call = pj_hash_create(sm.pool, size);
    sm.by_uuid = pj_hash_create(sm.pool, size);
    sm.by_serial = pj_hash_create(sm.pool, size);
    pj_list_init(&sm.list);
    sm.count = 0;
    sm.next_serial = 1;
    return 0;
}

/* After pjsua_destroy(): the pools went with pjsua's pool factory. */
void session_module_shutdown(void)
{
    pj_bzero(&sm, sizeof(sm));
}

/* ---- tables ---------------------------------------------------------- */

static void leg_register(tad_leg_info_t *l, pjsua_call_id id)
{
    l->id = id;
    l->key = id;
    pj_hash_set_np(sm.by_call, &l->key, sizeof(l->key), 0, l->hentry, l);
}

static void leg_unregister(tad_leg_info_t *l)
{
    if (l->id == PJSUA_INVALID_ID)
        return;
    if (pj_hash_get(sm.by_call, &l->key, sizeof(l->key), NULL) == l)
        pj_hash_set(NULL, sm.by_call, &l->key, sizeof(l->key), 0, NULL);
    l->id = PJSUA_INVALID_ID;
}

tad_session_t *session_of_call(pjsua_call_id call_id, tad_leg_t *leg)
{
    tad_leg_info_t *l;

    if (call_id == PJSUA_INVALID_ID || sm.by_call == NULL)
        return NULL;
    l = pj_hash_get(sm.by_call, &call_id, sizeof(call_id), NULL);
    if (l == NULL)
        return NULL;
    if (leg)
        *leg = l->which;
    return l->owner;
}

tad_session_t *session_by_uuid(const char *uuid)
{
    tad_session_t *s;

    if (uuid == NULL || sm.by_uuid == NULL)
        return NULL;
    s = pj_hash_get(sm.by_uuid, uuid, PJ_HASH_KEY_STRING, NULL);
    return s && !s->closing ? s : NULL;
}

tad_session_t *session_by_serial(unsigned serial)
{
    tad_session_t *s;

    if (sm.by_serial == NULL)
        return NULL;
    s = pj_hash_get(sm.by_serial, &serial, sizeof(serial), NULL);
    return s && !s->closing ? s : NULL;
}

void session_foreach(int (*fn)(tad_session_t *s, void *arg), void *arg)
{
    tad_session_t *s = sm.list.next, *next;

    while (s != &sm.list) {
        next = s->next;
        if (!s->closing && fn(s, arg))
            break;
        s = next;
    }
}

unsigned session_count(void)
{
    return sm.count;
}

unsigned session_count_recording(void)
{
    unsigned n = 0;

    for (tad_session_t *s = sm.list.next; s != &sm.list; s = s->next)
        n += !s->closing && s->recorder != PJSUA_INVALID_ID;
    return n;
}

/* ---- legs ------------------------------------------------------------ */

static const char *const leg_state_names[] = {
    "idle", "new", "early", "active", "ending", "gone"
};

/* The one place where a leg changes state. */
static void leg_enter(tad_leg_info_t *l, tad_leg_state_t to)
{
    if (l->state == to)
        return;
    PJ_LOG(5, (THIS_FILE, "%s leg %c: %s -> %s", l->owner->uuid,
               l->which == TAD_LEG_A ? 'A' : 'B',
               leg_state_names[l->state], leg_state_names[to]));
    switch (to) {
    case TAD_LEG_IDLE:
        break;
    case TAD_LEG_NEW:
        l->started_ms = wall_ms();
        l->answered_ms = l->ended_ms = 0;
        l->code = 0;
        break;
    case TAD_LEG_EARLY:
    case TAD_LEG_ENDING:
        break;
    case TAD_LEG_ACTIVE:
        if (l->answered_ms == 0)
            l->answered_ms = wall_ms();
        break;
    case TAD_LEG_GONE:
        l->ended_ms = wall_ms();
        pjsua_cancel_timer(&l->watch);
        leg_unregister(l);
        break;
    }
    l->state = to;
}

pj_bool_t session_leg_up(const tad_session_t *s, tad_leg_t leg)
{
    const tad_leg_info_t *l = &s->leg[leg];

    return l->id != PJSUA_INVALID_ID && l->state >= TAD_LEG_NEW &&
           l->state <= TAD_LEG_ACTIVE && pjsua_call_is_active(l->id);
}

pj_bool_t session_leg_media(const tad_session_t *s, tad_leg_t leg)
{
    const tad_leg_info_t *l = &s->leg[leg];

    return l->id != PJSUA_INVALID_ID && l->state < TAD_LEG_GONE &&
           pjsua_call_has_media(l->id);
}

pjsua_conf_port_id session_leg_port(const tad_session_t *s, tad_leg_t leg)
{
    if (!session_leg_media(s, leg))
        return PJSUA_INVALID_ID;
    return pjsua_call_get_conf_port(s->leg[leg].id);
}

void session_leg_end(tad_session_t *s, tad_leg_t leg, unsigned code)
{
    tad_leg_info_t *l = &s->leg[leg];

    if (!session_leg_up(s, leg))
        return;
    leg_enter(l, TAD_LEG_ENDING);
    pjsua_call_hangup(l->id, code, NULL, NULL);
}

void session_leg_b_started(tad_session_t *s, pjsua_call_id call_id,
                           const char *uri)
{
    tad_leg_info_t *l = &s->leg[TAD_LEG_B];

    l->state = TAD_LEG_IDLE;
    leg_enter(l, TAD_LEG_NEW);
    pj_ansi_strxcpy(l->uri, uri, sizeof(l->uri));
    leg_register(l, call_id);
}

void session_leg_b_detach(tad_session_t *s)
{
    tad_leg_info_t *l = &s->leg[TAD_LEG_B];

    pjsua_call_id id = l->id;

    if (id == PJSUA_INVALID_ID)
        return;
    /* forget it first: its end, maybe reported during the hangup below,
     * must not reach the controller */
    leg_enter(l, TAD_LEG_GONE);
    if (pjsua_call_is_active(id))
        pjsua_call_hangup(id, 0, NULL, NULL);
}

/* ---- media watchdog ---------------------------------------------------- */

/* Every watch period, the far end must have sent something: RTP packets
 * or RTCP reports. A silent period ends the whole session. */
static void watch_fired(pj_timer_heap_t *th, pj_timer_entry *e)
{
    tad_leg_info_t *l = e->user_data;
    tad_session_t *s = l->owner;
    unsigned period = settings()->rtcp_timeout;
    pjsua_stream_stat st;

    PJ_UNUSED_ARG(th);
    if (l->id == PJSUA_INVALID_ID || period == 0)
        return;
    if (pjsua_call_get_stream_stat(l->id, 0, &st) == PJ_SUCCESS) {
        long mark = (long)st.rtcp.rx.pkt + (long)st.rtcp.tx.update_cnt;

        if (l->watch_mark >= 0 && mark == l->watch_mark) {
            PJ_LOG(2, (THIS_FILE, "%s: no RTP or RTCP on leg %c for %u s, "
                       "hanging up", s->uuid, l->which == TAD_LEG_A ? 'A' : 'B',
                       period));
            session_leg_end(s, TAD_LEG_A, 0);
            session_leg_end(s, TAD_LEG_B, 0);
            return;
        }
        l->watch_mark = mark;
    }
    pj_time_val delay = { (long)period, 0 };
    pjsua_schedule_timer(&l->watch, &delay);
}

static void watch_start(tad_leg_info_t *l)
{
    pj_time_val first = { 1, 0 };

    if (settings()->rtcp_timeout == 0)
        return;
    pjsua_cancel_timer(&l->watch);
    l->watch_mark = -1;
    pjsua_schedule_timer(&l->watch, &first);
}

/* ---- deferred work ----------------------------------------------------- */

typedef struct {
    unsigned            serial;
    session_deferred_fn fn;
    long                arg;
} deferred_t;

static void deferred_run(void *data)
{
    deferred_t *d = data;
    tad_session_t *s = session_by_serial(d->serial);

    if (s)
        d->fn(s, d->arg);
    free(d);
}

unsigned session_serial_of_call(pjsua_call_id call_id)
{
    return (unsigned)(uintptr_t)pjsua_call_get_user_data(call_id);
}

pj_status_t session_defer(unsigned serial, session_deferred_fn fn, long arg)
{
    deferred_t *d = malloc(sizeof(*d));
    pj_status_t st;

    if (d == NULL)
        return PJ_ENOMEM;
    d->serial = serial;
    d->fn = fn;
    d->arg = arg;
    st = pjsua_schedule_timer2(&deferred_run, d, 0);
    if (st != PJ_SUCCESS)
        free(d);
    return st;
}

void session_port_drop(pjsua_conf_port_id *slot, pjmedia_port **port)
{
    if (*port == NULL)
        return;
    if (*slot != PJSUA_INVALID_ID)
        pjsua_conf_remove_port(*slot);
    /* drops our reference; the bridge frees the port when it lets go */
    pjmedia_port_destroy(*port);
    *port = NULL;
    *slot = PJSUA_INVALID_ID;
}

/* ---- in-band digits ------------------------------------------------------ */

static void inband_digit(tad_session_t *s, long digit)
{
    session_on_digit(s, (int)digit, TAD_DTMF_INBAND);
}

/* Media thread: only the serial is touched, the session may be gone. */
static void detector_cb(void *user, int digit)
{
    session_defer((unsigned)(uintptr_t)user, &inband_digit, digit);
}

static void detector_start(tad_session_t *s)
{
    pjsua_conf_port_id a = session_leg_port(s, TAD_LEG_A);
    pjsua_conf_port_info info;

    session_port_drop(&s->detect_slot, &s->detect_port);
    if (a == PJSUA_INVALID_ID ||
        pjsua_conf_get_port_info(a, &info) != PJ_SUCCESS)
        return;
    if (tad_dtmf_port_create(s->pool->factory, info.clock_rate,
                            info.samples_per_frame, &detector_cb,
                            (void *)(uintptr_t)s->serial, &s->detect_port)
        != PJ_SUCCESS) {
        s->detect_port = NULL;
        return;
    }
    if (pjsua_conf_add_port(s->pool, s->detect_port, &s->detect_slot)
        != PJ_SUCCESS) {
        s->detect_slot = PJSUA_INVALID_ID;
        session_port_drop(&s->detect_slot, &s->detect_port);
        return;
    }
    pjsua_conf_connect(a, s->detect_slot);
}

/* ---- open and close ------------------------------------------------------ */


static void session_init_leg(tad_session_t *s, tad_leg_t which)
{
    tad_leg_info_t *l = &s->leg[which];

    l->owner = s;
    l->which = which;
    l->id = PJSUA_INVALID_ID;
    l->key = PJSUA_INVALID_ID;
    l->player.id = PJSUA_INVALID_ID;
    l->player.port = PJSUA_INVALID_ID;
    pj_timer_entry_init(&l->watch, 0, l, &watch_fired);
}

tad_session_t *session_open(tad_account_t *acc, const tad_route_t *route,
                           pjsua_call_id call_id, const char **why)
{
    pj_pool_t *pool;
    tad_session_t *s;
    char name[24];

    pj_ansi_snprintf(name, sizeof(name), "sess%u", sm.next_serial);
    pool = pjsua_pool_create(name, 4096, 4096);
    if (pool == NULL) {
        *why = "Out of Memory";
        return NULL;
    }
    s = PJ_POOL_ZALLOC_T(pool, tad_session_t);
    s->pool = pool;
    s->serial = sm.next_serial++;
    if (sm.next_serial == 0)
        sm.next_serial = 1;
    session_new_uuid(s->uuid);
    s->created_ms = wall_ms();
    s->tone_slot = s->detect_slot = PJSUA_INVALID_ID;
    s->recorder = PJSUA_INVALID_ID;
    s->message.recorder = PJSUA_INVALID_ID;
    for (int i = 0; i < TAD_LEG_COUNT; i++)
        session_init_leg(s, (tad_leg_t)i);
    s->member.session = s;

    s->account = acc;
    s->acc_id = acc->pj_id;
    account_hold(acc);
    s->route = *route;
    s->ctl = route->remote ? &remote_controller : &scenario_controller;

    leg_enter(&s->leg[TAD_LEG_A], TAD_LEG_NEW);
    leg_register(&s->leg[TAD_LEG_A], call_id);
    pjsua_call_set_user_data(call_id, (void *)(uintptr_t)s->serial);
    pj_hash_set_np(sm.by_uuid, s->uuid, PJ_HASH_KEY_STRING, 0,
                   s->uuid_entry, s);
    pj_hash_set_np(sm.by_serial, &s->serial, sizeof(s->serial), 0,
                   s->serial_entry, s);
    pj_list_push_back(&sm.list, s);
    sm.count++;
    return s;
}

static void session_free(void *data)
{
    tad_session_t *s = data;
    tad_account_t *acc = s->account;

    PJ_LOG(4, (THIS_FILE, "%s closed", s->uuid));
    pj_hash_set(NULL, sm.by_uuid, s->uuid, PJ_HASH_KEY_STRING, 0, NULL);
    pj_hash_set(NULL, sm.by_serial, &s->serial, sizeof(s->serial), 0, NULL);
    pj_list_erase(s);
    s->account = NULL;
    pj_pool_release(s->pool);
    if (acc)
        account_release(acc);
}

/* The session is over. It stops counting at once, but its memory is
 * freed on the next turn of the event loop: the call that got here (a
 * hangup from a controller, say) may still be using it. */
static void session_close(tad_session_t *s)
{
    if (s->closing)
        return;
    s->closing = PJ_TRUE;
    for (int i = 0; i < TAD_LEG_COUNT; i++) {
        pjsua_cancel_timer(&s->leg[i].watch);
        leg_unregister(&s->leg[i]);
    }
    sm.count--;
    if (pjsua_schedule_timer2(&session_free, s, 0) != PJ_SUCCESS)
        PJ_LOG(1, (THIS_FILE, "%s: cannot schedule its release", s->uuid));
}

/* The A leg is gone: let go of everything, then close. */
static void a_leg_gone(tad_session_t *s)
{
    session_leg_end(s, TAD_LEG_B, 0);
    tad_play_stop(s, TAD_LEG_A);
    tad_play_stop(s, TAD_LEG_B);
    tad_tone_stop(s);
    session_port_drop(&s->detect_slot, &s->detect_port);
    tad_record_stop(s);
    room_leave(s, TAD_LEFT_HANGUP);
    pjsua_cancel_timer(&s->leg[TAD_LEG_B].watch);
    session_close(s);
}

/* ---- signalling ---------------------------------------------------------- */

static void a_leg_state(tad_session_t *s, const pjsua_call_info *ci)
{
    tad_leg_info_t *l = &s->leg[TAD_LEG_A];
    tad_event_t ev = { 0 };

    l->code = ci->last_status;
    switch (ci->state) {
    case PJSIP_INV_STATE_EARLY:
        leg_enter(l, TAD_LEG_EARLY);
        ev.type = TAD_EV_EARLY;
        tad_emit(s, &ev);
        break;
    case PJSIP_INV_STATE_CONFIRMED:
        leg_enter(l, TAD_LEG_ACTIVE);
        if (s->outgoing)
            watch_start(l);
        ev.type = TAD_EV_ANSWERED;
        tad_emit(s, &ev);
        break;
    case PJSIP_INV_STATE_DISCONNECTED:
        room_leave(s, TAD_LEFT_HANGUP);      /* call.left before call.ended */
        voicemail_stop(s);  /* hanging up is how most messages end; the CDR
                             * says if there is none */
        leg_enter(l, TAD_LEG_GONE);
        ev.type = TAD_EV_ENDED;
        tad_emit(s, &ev);
        a_leg_gone(s);
        break;
    default:
        break;
    }
}

/* A 180 without a body: the far end rings but sends no early media. */
static pj_bool_t ringing_without_media(const pjsua_call_info *ci,
                                       const pjsip_event *e)
{
    const pjsip_rx_data *rd;

    if (ci->last_status != PJSIP_SC_RINGING || e == NULL ||
        e->type != PJSIP_EVENT_TSX_STATE ||
        e->body.tsx_state.type != PJSIP_EVENT_RX_MSG)
        return PJ_FALSE;
    rd = e->body.tsx_state.src.rdata;
    return rd && rd->msg_info.msg && rd->msg_info.msg->body == NULL;
}

static void b_leg_state(tad_session_t *s, const pjsua_call_info *ci,
                        const pjsip_event *e)
{
    tad_leg_info_t *l = &s->leg[TAD_LEG_B];
    tad_event_t ev = { 0 };

    l->code = ci->last_status;
    switch (ci->state) {
    case PJSIP_INV_STATE_EARLY:
        leg_enter(l, TAD_LEG_EARLY);
        if (ringing_without_media(ci, e))
            tad_ringback(s);
        break;
    case PJSIP_INV_STATE_CONNECTING:
        tad_tone_stop(s);
        ev.type = TAD_EV_DIAL_ANSWERED;
        tad_emit(s, &ev);
        break;
    case PJSIP_INV_STATE_CONFIRMED:
        leg_enter(l, TAD_LEG_ACTIVE);
        ev.type = TAD_EV_DIAL_CONFIRMED;
        tad_emit(s, &ev);
        break;
    case PJSIP_INV_STATE_DISCONNECTED:
        tad_play_stop(s, TAD_LEG_B);
        leg_enter(l, TAD_LEG_GONE);
        ev.type = TAD_EV_DIAL_ENDED;
        ev.code = ci->last_status;
        tad_emit(s, &ev);
        break;
    default:
        break;
    }
}

void session_on_call_state(pjsua_call_id call_id, pjsip_event *e)
{
    tad_leg_t leg;
    tad_session_t *s = session_of_call(call_id, &leg);
    pjsua_call_info ci;

    if (s == NULL || pjsua_call_get_info(call_id, &ci) != PJ_SUCCESS)
        return;
    if (leg == TAD_LEG_A)
        a_leg_state(s, &ci);
    else
        b_leg_state(s, &ci, e);
}

void session_on_transfer_done(tad_session_t *s)
{
    s->transferred = PJ_TRUE;
    tad_hangup(s);
}

/* ---- media --------------------------------------------------------------- */

static void bridge_legs(tad_session_t *s)
{
    pjsua_conf_port_id a = session_leg_port(s, TAD_LEG_A);
    pjsua_conf_port_id b = session_leg_port(s, TAD_LEG_B);

    if (a == PJSUA_INVALID_ID || b == PJSUA_INVALID_ID)
        return;
    pjsua_conf_connect(a, b);
    pjsua_conf_connect(b, a);
}

static void a_leg_media(tad_session_t *s)
{
    pjsua_conf_port_id a;

    /* a call we made may ring in silence: watched from the answer on */
    if (!s->outgoing || s->leg[TAD_LEG_A].answered_ms)
        watch_start(&s->leg[TAD_LEG_A]);
    a = session_leg_port(s, TAD_LEG_A);
    if (a == PJSUA_INVALID_ID)
        return;
    if (s->account && (account_dtmf(s->account) & TAD_DTMF_INBAND))
        detector_start(s);
    bridge_legs(s);
    if (s->leg[TAD_LEG_A].player.id != PJSUA_INVALID_ID)
        pjsua_conf_connect(s->leg[TAD_LEG_A].player.port, a);
    if (s->recorder != PJSUA_INVALID_ID)
        pjsua_conf_connect(a, pjsua_recorder_get_conf_port(s->recorder));
    voicemail_media(s);
    room_member_media(s);
}

static void b_leg_media(tad_session_t *s)
{
    pjsua_conf_port_id b;

    watch_start(&s->leg[TAD_LEG_B]);
    /* once bridged, in-band digits are no longer listened for */
    session_port_drop(&s->detect_slot, &s->detect_port);
    b = session_leg_port(s, TAD_LEG_B);
    if (b == PJSUA_INVALID_ID)
        return;
    bridge_legs(s);
    if (s->recorder != PJSUA_INVALID_ID)
        pjsua_conf_connect(b, pjsua_recorder_get_conf_port(s->recorder));
}

void session_on_media_state(pjsua_call_id call_id)
{
    tad_leg_t leg;
    tad_session_t *s = session_of_call(call_id, &leg);

    if (s == NULL)
        return;
    if (leg == TAD_LEG_A)
        a_leg_media(s);
    else
        b_leg_media(s);
}

/* ---- digits -------------------------------------------------------------- */

/* Signalled digits go on to whoever the caller talks to. */
static void forward_digit(tad_session_t *s, int digit)
{
    char c = (char)digit;
    pj_str_t d = { &c, 1 };

    if (session_leg_up(s, TAD_LEG_B))
        pjsua_call_dial_dtmf(s->leg[TAD_LEG_B].id, &d);
    if (s->member.room) {
        pjsua_call_id calls[64];
        unsigned n = room_peers(s, calls, PJ_ARRAY_SIZE(calls));

        for (unsigned i = 0; i < n; i++)
            pjsua_call_dial_dtmf(calls[i], &d);
    }
}

void session_on_digit(tad_session_t *s, int digit, unsigned method)
{
    tad_event_t ev = { .type = TAD_EV_DTMF, .digit = digit, .method = method };

    /* it may be one of a PIN: only where somebody looks for it */
    PJ_LOG(5, (THIS_FILE, "%s: digit %c", s->uuid, (char)digit));
    if (method != TAD_DTMF_INBAND && !room_takes_host(s))
        forward_digit(s, digit);
    tad_emit(s, &ev);
}
