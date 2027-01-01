/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/* Rooms: conferences of calls on this node. See room.h. */
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

#include "session.h"
#include "settings.h"
#include "room.h"

#define THIS_FILE "room.c"

/* a limit given by the control plane is capped here */
#define ROOM_MAX_LIMIT 1000

static struct {
    pj_pool_t          *pool;
    pj_hash_table_t    *by_id;
    tad_room_t           list;
    unsigned            count;
    unsigned            next_serial;
    tad_room_observer_t  obs;
    tad_room_conf_t     *conf;           /* set up beforehand */
    unsigned            conf_count;
} rm;

static pj_int64_t wall_ms(void)
{
    pj_time_val tv;
    pj_gettimeofday(&tv);
    return (pj_int64_t)tv.sec * 1000 + tv.msec;
}

int room_module_init(void)
{
    rm.pool = pjsua_pool_create("rooms", 1024, 1024);
    if (rm.pool == NULL)
        return -1;
    rm.by_id = pj_hash_create(rm.pool, 63);
    pj_list_init(&rm.list);
    rm.count = 0;
    rm.next_serial = 1;
    return 0;
}

void room_set_observer(const tad_room_observer_t *o)
{
    if (o)
        rm.obs = *o;
    else
        pj_bzero(&rm.obs, sizeof(rm.obs));
}

tad_room_t *room_find(const char *id)
{
    if (id == NULL || id[0] == '\0' || rm.by_id == NULL)
        return NULL;
    return pj_hash_get(rm.by_id, id, PJ_HASH_KEY_STRING, NULL);
}

unsigned room_count(void)
{
    return rm.count;
}

void room_foreach(void (*fn)(tad_room_t *r, void *arg), void *arg)
{
    tad_room_t *r = rm.list.next, *next;

    while (r != &rm.list) {
        next = r->next;
        fn(r, arg);
        r = next;
    }
}

/* ---- rooms set up beforehand ------------------------------------------- */

static const tad_room_conf_t *conf_of(const char *id)
{
    for (unsigned i = 0; i < rm.conf_count; i++)
        if (strcmp(rm.conf[i].id, id) == 0)
            return &rm.conf[i];
    return NULL;
}

static unsigned limit(const char *id, unsigned max)
{
    const tad_room_conf_t *c = conf_of(id);

    if (c)
        max = c->max;
    return max ? PJ_MIN(max, ROOM_MAX_LIMIT) : settings()->room_size;
}

static void room_open(tad_room_t *r);

void rooms_configure(tad_room_conf_t *list, unsigned count)
{
    free(rm.conf);
    rm.conf = list;
    rm.conf_count = count;
    for (tad_room_t *r = rm.list.next; r != &rm.list; r = r->next) {
        const tad_room_conf_t *c = conf_of(r->id);
        if (c)
            r->max = limit(r->id, 0);
        /* turned on, it is for the next time: these were not told */
        if (r->record && (c == NULL || !c->record))
            room_record_stop(r);
        if (!r->open && (c == NULL || !c->wait_for_host))
            room_open(r);
    }
}

const tad_room_conf_t *room_by_pin(const char *pin, tad_role_t *role)
{
    if (pin[0] == '\0')
        return NULL;                    /* listen_pin may be "" */
    for (unsigned i = 0; i < rm.conf_count; i++) {
        const tad_room_conf_t *c = &rm.conf[i];
        if (strcmp(c->pin, pin) == 0) {
            *role = TAD_ROLE_SPEAKER;
            return c;
        }
        if (strcmp(c->listen_pin, pin) == 0) {
            *role = TAD_ROLE_LISTENER;
            return c;
        }
        if (strcmp(c->host_pin, pin) == 0) {
            *role = TAD_ROLE_HOST;
            return c;
        }
    }
    return NULL;
}

unsigned room_pin_longest(void)
{
    size_t n = 0;

    for (unsigned i = 0; i < rm.conf_count; i++) {
        n = PJ_MAX(n, strlen(rm.conf[i].pin));
        n = PJ_MAX(n, strlen(rm.conf[i].listen_pin));
        n = PJ_MAX(n, strlen(rm.conf[i].host_pin));
    }
    return (unsigned)n;
}

/* a host gets in where nobody else would: the others may be waiting */
static pj_bool_t full(const tad_room_t *r, tad_role_t role)
{
    return r->count >= (role == TAD_ROLE_HOST ? ROOM_MAX_LIMIT : r->max);
}

pj_bool_t room_full(const char *id, tad_role_t role)
{
    tad_room_t *r = room_find(id);
    return r != NULL && full(r, role);
}

pj_bool_t room_records(const char *id)
{
    const tad_room_t *r = room_find(id);
    const tad_room_conf_t *c = conf_of(id);
    char path[256];

    if (r)
        return r->record;
    if (c == NULL || !c->record || settings()->recordings_dir[0] == '\0')
        return PJ_FALSE;
    if (tad_sound_path(ROOM_RECORDED_WAV, path) == 0)
        return PJ_TRUE;
    PJ_LOG(1, (THIS_FILE, "room %s is not recorded: no " ROOM_RECORDED_WAV
               " to tell the callers", id));
    return PJ_FALSE;
}

pj_bool_t room_waits(const char *id, tad_role_t role)
{
    const tad_room_t *r = room_find(id);
    const tad_room_conf_t *c = conf_of(id);

    return role != TAD_ROLE_HOST && (r ? !r->open : c && c->wait_for_host);
}

const char *room_host_pin(const char *id)
{
    const tad_room_conf_t *c = conf_of(id);
    return c ? c->host_pin : "";
}

pj_bool_t room_takes_host(const tad_session_t *s)
{
    const tad_member_t *m = &s->member;
    return m->room && m->role != TAD_ROLE_HOST && *room_host_pin(m->room->id);
}

pj_bool_t room_waiting(const tad_session_t *s)
{
    return s->member.room != NULL && !s->member.room->open;
}

const char *room_role_name(tad_role_t role)
{
    return role == TAD_ROLE_HOST ? "host" :
           role == TAD_ROLE_LISTENER ? "listener" : "speaker";
}

/* ---- wiring ------------------------------------------------------------ */

static pjsua_conf_port_id port_of(const tad_member_t *m)
{
    return session_leg_port(m->session, TAD_LEG_A);
}

static pj_bool_t heard(const tad_member_t *m)
{
    return m->role != TAD_ROLE_LISTENER && !m->muted && m->room->open;
}

static pjsua_conf_port_id rec_port(pjsua_recorder_id rec)
{
    return rec == PJSUA_INVALID_ID ? PJSUA_INVALID_ID
                                   : pjsua_recorder_get_conf_port(rec);
}

/* Make the flow from -> to exist or not. */
static void flow(pjsua_conf_port_id from, pjsua_conf_port_id to, pj_bool_t on)
{
    if (from == PJSUA_INVALID_ID || to == PJSUA_INVALID_ID || from == to)
        return;
    if (on)
        pjsua_conf_connect(from, to);
    else
        pjsua_conf_disconnect(from, to);
}

/* Every flow between m and the rest of its room, set as the roles say;
 * present false takes m out of the mix entirely. */
static void wire(tad_member_t *m, pj_bool_t present)
{
    tad_room_t *r = m->room;
    pjsua_conf_port_id mp = port_of(m);
    pjsua_conf_port_id mrec = rec_port(m->session->recorder);
    pj_bool_t speaks = present && heard(m);

    if (mp == PJSUA_INVALID_ID)
        return;
    for (tad_member_t *o = r->members.next; o != &r->members; o = o->next) {
        pjsua_conf_port_id op;

        if (o == m || (op = port_of(o)) == PJSUA_INVALID_ID)
            continue;
        flow(mp, op, speaks);
        flow(op, mp, present && heard(o));
        flow(mp, rec_port(o->session->recorder), speaks);
        flow(op, mrec, present && heard(o));
    }
    flow(mp, rec_port(r->recorder), speaks);
    flow(r->hold_port, mp, present);
    if (r->player != PJSUA_INVALID_ID) {
        flow(r->player_port, mp, present);
        flow(r->player_port, mrec, present);
    }
}

/* ---- waiting for the host ---------------------------------------------- */

static void hold_start(tad_room_t *r)
{
    char path[256];
    pj_str_t name;

    if (tad_sound_path("hold.wav", path) != 0) {
        PJ_LOG(2, (THIS_FILE, "room %s: no hold.wav, those who wait hear "
                   "nothing", r->id));
        return;
    }
    name = pj_str(path);
    if (pjsua_player_create(&name, 0, &r->hold) != PJ_SUCCESS) {
        PJ_LOG(2, (THIS_FILE, "room %s: cannot play %s", r->id, path));
        r->hold = PJSUA_INVALID_ID;
        return;
    }
    r->hold_port = pjsua_player_get_conf_port(r->hold);
}

static void hold_stop(tad_room_t *r)
{
    if (r->hold != PJSUA_INVALID_ID)
        pjsua_player_destroy(r->hold);
    r->hold = PJSUA_INVALID_ID;
    r->hold_port = PJSUA_INVALID_ID;
}

/* The host left some time ago and is not back. */
static void ending_fired(pj_timer_heap_t *th, pj_timer_entry *e)
{
    tad_room_t *r = e->user_data;
    const tad_room_conf_t *c = conf_of(r->id);

    PJ_UNUSED_ARG(th);
    if (c == NULL || c->end_after_host < 0)
        return;                         /* set up otherwise meanwhile */
    PJ_LOG(3, (THIS_FILE, "room %s: the host is gone", r->id));
    room_close(r, PJ_TRUE);
}

static unsigned hosts(const tad_room_t *r)
{
    unsigned n = 0;

    for (const tad_member_t *m = r->members.next; m != &r->members; m = m->next)
        n += m->role == TAD_ROLE_HOST;
    return n;
}

/* Start or stop the clock that ends a room without its host; had_host: one
 * has just left. */
static void ending_check(tad_room_t *r, pj_bool_t had_host)
{
    const tad_room_conf_t *c = conf_of(r->id);

    if (hosts(r) > 0) {
        pjsua_cancel_timer(&r->ending);
    } else if (had_host && r->count > 0 && c && c->end_after_host >= 0) {
        pj_time_val delay = { c->end_after_host, 0 };

        PJ_LOG(3, (THIS_FILE, "room %s: the host left, it ends in %d s",
                   r->id, c->end_after_host));
        pjsua_cancel_timer(&r->ending);
        pjsua_schedule_timer(&r->ending, &delay);
    }
}

/* ---- members ----------------------------------------------------------- */

static void emit_member(tad_session_t *s, tad_room_t *r, tad_event_type_t type,
                        tad_left_t why)
{
    tad_event_t ev = { .type = type, .room = r->id,
                      .participants = r->count, .reason = (int)why };
    tad_emit(s, &ev);
}

/* Somebody came, or the wait is over: two can talk now. */
static void record_check(tad_room_t *r)
{
    char id[37], name[128];

    if (!r->record || !r->open || r->count < 2)
        return;
    r->rec_peak = PJ_MAX(r->rec_peak, r->count);
    if (r->recorder != PJSUA_INVALID_ID)
        return;
    session_new_uuid(id);
    pj_ansi_snprintf(name, sizeof(name), "rooms/%s/%s", r->id, id);
    if (room_record_start(r, id, name) != 0) {
        r->record = PJ_FALSE;           /* logged; not at every caller */
        return;
    }
    r->rec_note = cJSON_CreateObject();
    cJSON_AddStringToObject(r->rec_note, "id", id);
    cJSON_AddStringToObject(r->rec_note, "room", r->id);
    cJSON_AddNumberToObject(r->rec_note, "at", (double)wall_ms());
}

/* The wait is over: everybody hears everybody, and it is reported. */
static void room_open(tad_room_t *r)
{
    if (r->open)
        return;
    PJ_LOG(3, (THIS_FILE, "room %s is open", r->id));
    hold_stop(r);
    r->open = PJ_TRUE;
    for (tad_member_t *m = r->members.next; m != &r->members; m = m->next)
        wire(m, PJ_TRUE);
    for (tad_member_t *m = r->members.next; m != &r->members; m = m->next)
        emit_member(m->session, r, TAD_EV_JOINED, TAD_LEFT_LEFT);
    record_check(r);
}

static tad_room_t *room_create(const char *id, tad_role_t role, unsigned max)
{
    pj_pool_t *pool;
    tad_room_t *r;

    pool = pjsua_pool_create("room", 1024, 1024);
    if (pool == NULL)
        return NULL;
    r = PJ_POOL_ZALLOC_T(pool, tad_room_t);
    r->pool = pool;
    pj_ansi_strxcpy(r->id, id, sizeof(r->id));
    r->serial = rm.next_serial++;
    r->created_ms = wall_ms();
    r->max = limit(id, max);
    r->record = room_records(id);
    r->player = PJSUA_INVALID_ID;
    r->player_port = PJSUA_INVALID_ID;
    r->recorder = PJSUA_INVALID_ID;
    r->hold = PJSUA_INVALID_ID;
    r->hold_port = PJSUA_INVALID_ID;
    pj_timer_entry_init(&r->ending, 0, r, &ending_fired);
    r->open = !room_waits(id, role);
    if (!r->open)
        hold_start(r);
    pj_list_init(&r->members);
    pj_hash_set_np(rm.by_id, r->id, PJ_HASH_KEY_STRING, 0, r->hentry, r);
    pj_list_push_back(&rm.list, r);
    rm.count++;
    PJ_LOG(3, (THIS_FILE, "room %s created, up to %u members", r->id, r->max));
    return r;
}

static void play_stop(tad_room_t *r);

static void room_destroy(tad_room_t *r)
{
    pjsua_cancel_timer(&r->ending);
    hold_stop(r);
    play_stop(r);
    room_record_stop(r);
    PJ_LOG(3, (THIS_FILE, "room %s closed", r->id));
    if (rm.obs.closed)
        rm.obs.closed(r);
    pj_hash_set(NULL, rm.by_id, r->id, PJ_HASH_KEY_STRING, 0, NULL);
    pj_list_erase(r);
    rm.count--;
    pj_pool_release(r->pool);
}

int room_join(tad_session_t *s, const char *id, tad_role_t role,
              pj_bool_t muted, unsigned max)
{
    tad_member_t *m = &s->member;
    tad_room_t *r = room_find(id);

    if (m->room && m->room == r) {
        /* already there: only the role and mute change */
        pj_bool_t was_host = m->role == TAD_ROLE_HOST;

        wire(m, PJ_FALSE);
        m->role = role;
        m->muted = muted;
        ending_check(r, was_host);
        if (role == TAD_ROLE_HOST && !r->open) {
            room_open(r);               /* reports this one, too */
            return 0;
        }
        wire(m, PJ_TRUE);
        emit_member(s, r, TAD_EV_JOINED, TAD_LEFT_LEFT);
        return 0;
    }
    if (r && full(r, role)) {
        PJ_LOG(2, (THIS_FILE, "%s: room %s is full (%u)", s->uuid, id, r->max));
        return -1;
    }
    if (m->room)
        room_leave(s, TAD_LEFT_LEFT);
    if (r == NULL && (r = room_create(id, role, max)) == NULL)
        return -1;

    if (role == TAD_ROLE_HOST)
        room_open(r);                   /* for those who are there */
    m->session = s;
    m->room = r;
    m->role = role;
    m->muted = muted;
    pj_list_push_back(&r->members, m);
    r->count++;
    wire(m, PJ_TRUE);
    ending_check(r, PJ_FALSE);
    record_check(r);
    PJ_LOG(3, (THIS_FILE, "%s joined room %s as %s%s (%u/%u)%s", s->uuid, r->id,
               room_role_name(role), muted ? ", muted" : "", r->count, r->max,
               r->open ? "" : ", waits for the host"));
    emit_member(s, r, TAD_EV_JOINED, TAD_LEFT_LEFT);
    return 0;
}

void room_leave(tad_session_t *s, tad_left_t why)
{
    tad_member_t *m = &s->member;
    tad_room_t *r = m->room;

    if (r == NULL)
        return;
    wire(m, PJ_FALSE);
    pj_list_erase(m);
    m->room = NULL;
    r->count--;
    PJ_LOG(3, (THIS_FILE, "%s left room %s (%u left)", s->uuid, r->id, r->count));
    emit_member(s, r, TAD_EV_LEFT, why);
    if (r->count == 0)
        room_destroy(r);
    else
        ending_check(r, m->role == TAD_ROLE_HOST);
}

int room_mute(tad_session_t *s, pj_bool_t muted)
{
    tad_member_t *m = &s->member;

    if (m->room == NULL)
        return -1;
    m->muted = muted;
    wire(m, PJ_TRUE);
    return 0;
}

void room_member_media(tad_session_t *s)
{
    if (s->member.room)
        wire(&s->member, PJ_TRUE);
}

unsigned room_peers(tad_session_t *s, pjsua_call_id *calls, unsigned max)
{
    tad_room_t *r = s->member.room;
    unsigned n = 0;

    if (r == NULL || !r->open)
        return 0;
    for (tad_member_t *o = r->members.next; o != &r->members && n < max;
         o = o->next)
        if (o != &s->member && session_leg_media(o->session, TAD_LEG_A))
            calls[n++] = o->session->leg[TAD_LEG_A].id;
    return n;
}

void room_close(tad_room_t *r, pj_bool_t hangup)
{
    PJ_LOG(3, (THIS_FILE, "room %s: closing%s", r->id,
               hangup ? ", members are hung up" : ""));
    /* the last one out destroys the room: count, do not look at it */
    for (unsigned n = r->count; n > 0; n--) {
        tad_session_t *s = r->members.next->session;
        room_leave(s, TAD_LEFT_CLOSED);
        if (hangup)
            tad_hangup(s);
    }
}

/* ---- announcements ----------------------------------------------------- */

static void play_attach(tad_room_t *r, pj_bool_t on)
{
    for (tad_member_t *m = r->members.next; m != &r->members; m = m->next) {
        flow(r->player_port, port_of(m), on);
        flow(r->player_port, rec_port(m->session->recorder), on);
    }
    flow(r->player_port, rec_port(r->recorder), on);
}

static void play_stop(tad_room_t *r)
{
    r->play_gen++;
    if (r->player == PJSUA_INVALID_ID)
        return;
    pjsua_player_destroy(r->player);
    r->player = PJSUA_INVALID_ID;
    r->player_port = PJSUA_INVALID_ID;
}

static tad_room_t *room_by_serial(unsigned serial)
{
    for (tad_room_t *r = rm.list.next; r != &rm.list; r = r->next)
        if (r->serial == serial)
            return r;
    return NULL;
}

/* The end of a playback is matched by room serial and generation, packed
 * into the callback's user data (no memory to outlive the room). */
static void *play_key(const tad_room_t *r)
{
    return (void *)(uintptr_t)(((pj_uint64_t)r->serial << 32) | r->play_gen);
}

/* pjsua's thread, later: the room may be gone or playing something else */
static void play_ended(void *data)
{
    pj_uint64_t key = (pj_uint64_t)(uintptr_t)data;
    tad_room_t *r = room_by_serial((unsigned)(key >> 32));
    char tag[64];

    if (r && r->player != PJSUA_INVALID_ID &&
        r->play_gen == (unsigned)(key & 0xffffffff)) {
        pj_ansi_strxcpy(tag, r->play_tag, sizeof(tag));
        play_stop(r);
        if (rm.obs.play_done)
            rm.obs.play_done(r, tag);
    }
}

/* media thread */
static void play_eof(pjmedia_port *port, void *data)
{
    PJ_UNUSED_ARG(port);
    pjsua_schedule_timer2(&play_ended, data, 0);
}

int room_play(tad_room_t *r, const char *const files[], unsigned count,
              const char *tag)
{
    pj_str_t names[32], label = pj_str("announce");
    pjmedia_port *port;
    pj_status_t st;

    if (count == 0 || count > PJ_ARRAY_SIZE(names))
        return -1;
    play_stop(r);
    for (unsigned i = 0; i < count; i++)
        names[i] = pj_str((char *)files[i]);
    st = count == 1
         ? pjsua_player_create(&names[0], PJMEDIA_FILE_NO_LOOP, &r->player)
         : pjsua_playlist_create(names, count, &label, PJMEDIA_FILE_NO_LOOP,
                                 &r->player);
    if (st != PJ_SUCCESS) {
        r->player = PJSUA_INVALID_ID;
        return -1;
    }
    pj_ansi_strxcpy(r->play_tag, tag ? tag : "", sizeof(r->play_tag));
    r->player_port = pjsua_player_get_conf_port(r->player);
    pjsua_player_get_port(r->player, &port);
    if (count == 1)
        pjmedia_wav_player_set_eof_cb2(port, play_key(r), &play_eof);
    else
        pjmedia_wav_playlist_set_eof_cb2(port, play_key(r), &play_eof);
    play_attach(r, PJ_TRUE);
    return 0;
}

/* ---- recording --------------------------------------------------------- */

int room_record_start(tad_room_t *r, const char *rec_id, const char *name)
{
    if (r->recorder != PJSUA_INVALID_ID)
        return -1;
    if (tad_recorder_open(r->pool, name, &r->rec_path, &r->recorder) != 0)
        return -1;
    pj_ansi_strxcpy(r->rec_id, rec_id ? rec_id : "", sizeof(r->rec_id));
    for (tad_member_t *m = r->members.next; m != &r->members; m = m->next)
        flow(port_of(m), rec_port(r->recorder), heard(m));
    if (r->player != PJSUA_INVALID_ID)
        flow(r->player_port, rec_port(r->recorder), PJ_TRUE);
    PJ_LOG(3, (THIS_FILE, "room %s: recording to %s", r->id, r->rec_path.ptr));
    return 0;
}

void room_record_stop(tad_room_t *r)
{
    r->record = PJ_FALSE;               /* and do not begin again */
    if (r->recorder == PJSUA_INVALID_ID)
        return;
    if (r->rec_note)
        cJSON_AddNumberToObject(r->rec_note, "participants", r->rec_peak);
    tad_recorder_close(&r->recorder, &r->rec_path, r->rec_id, NULL, r->id,
                      r->rec_note);     /* takes it */
    r->rec_note = NULL;
    r->rec_id[0] = '\0';
}
