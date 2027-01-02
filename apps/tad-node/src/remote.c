/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/* Remote controller: the node side of docs/protocol.md. See remote.h.
 *
 * Threads: the WebSocket client calls back on its own thread. Every
 * message and connection change is handed to pjsua's thread with a zero
 * timer, so all call and protocol state below is touched by pjsua's thread
 * only. Sending (ws_send_text) is safe from any thread.
 */
#include <regex.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/resource.h>

#include <pjsua-lib/pjsua.h>
#include <cJSON.h>

#include "files.h"
#include "accjson.h"
#include "accounts.h"
#include "engine.h"
#include "invite.h"
#include "node.h"
#include "session.h"
#include "remote.h"
#include "room.h"
#include "ws.h"

#define THIS_FILE       "remote.c"
#define PROTO           1
#define SUBPROTOCOL     "tad-control.1"
#define BACKLOG_MAX     10000
#define DIAL_ALLOW_MAX  32

/* ---- per-call state ------------------------------------------------------- */

/* Lives in the session's pool, as its ctl_data while the control plane
 * drives the session, or as its observer while the node drives it with a
 * scenario and only reports it (observed). Times for the CDR are the
 * session's. */
typedef struct {
    tad_session_t   *call;
    const char     *uuid;               /* the session's */
    char            account[64];
    pj_bool_t       observed;
    pj_bool_t       decided;            /* control plane acted on incoming */
    pj_bool_t       local_hangup;
    pj_timer_entry  timer;              /* incoming timeout */

    char            tag[TAD_LEG_COUNT][64];
    int             tag_seq[TAD_LEG_COUNT];
    char            room[64];
    char            last_room[64];      /* the same, kept after it left; or
                                         * the one an invited call is for */
    char            from[256];
    char            remote[80];
    char            block[64], block_type[16];
} rcall_t;

/* ---- node state ------------------------------------------------------------- */

static struct {
    ws_client_t    *ws;
    char            node_id[64];
    char            token[256];
    pj_bool_t       welcomed;
    pj_uint64_t     seq;

    unsigned        incoming_timeout_ms;
    enum { FB_SCENARIO, FB_REJECT } fallback;
    int             fallback_code;
    regex_t         dial_allow[DIAL_ALLOW_MAX];
    unsigned        dial_allow_cnt;

    char          **backlog;            /* events kept while disconnected */
    unsigned        backlog_cnt;

    unsigned        heartbeat_s;
    pj_timer_entry  heartbeat;
    pj_int64_t      hb_wall_ms, hb_cpu_us;
} node = {
    .incoming_timeout_ms = 2000,
    .fallback = FB_SCENARIO,
    .fallback_code = 503,
};

static pj_int64_t now_ms(void)
{
    pj_time_val tv;
    pj_gettimeofday(&tv);
    return (pj_int64_t)tv.sec * 1000 + tv.msec;
}

static rcall_t *rcall_of(tad_session_t *call)
{
    return call->ctl == &remote_controller ? call->ctl_data : call->observer;
}

static rcall_t *rcall_find(const char *uuid)
{
    tad_session_t *s = session_by_uuid(uuid);
    return s ? rcall_of(s) : NULL;
}

static void rcall_free(rcall_t *rc)
{
    pjsua_cancel_timer(&rc->timer);
    if (rc->call->ctl_data == rc)
        rc->call->ctl_data = NULL;
    if (rc->call->observer == rc)
        rc->call->observer = NULL;
}

static void send_registrations(void);
static int dial_allowed(const char *uri);
static void heartbeat_start(void);
static void heartbeat_stop(void);
static void on_registration(const tad_account_t *a);

/* ---- sending ---------------------------------------------------------------- */

static void backlog_push(char *text)
{
    if (node.backlog == NULL)
        node.backlog = calloc(BACKLOG_MAX, sizeof(char *));
    if (node.backlog == NULL) {
        free(text);
        return;
    }
    if (node.backlog_cnt == BACKLOG_MAX) {          /* drop the oldest */
        free(node.backlog[0]);
        memmove(node.backlog, node.backlog + 1,
                (BACKLOG_MAX - 1) * sizeof(char *));
        node.backlog_cnt--;
    }
    node.backlog[node.backlog_cnt++] = text;
}

static void backlog_flush(void)
{
    unsigned i;

    if (node.backlog_cnt == 0)
        return;

    for (i = 0; i < node.backlog_cnt; i++)
        if (ws_send_text(node.ws, node.backlog[i], strlen(node.backlog[i]))
            != PJ_SUCCESS)
            break;
    for (unsigned j = 0; j < i; j++)
        free(node.backlog[j]);
    memmove(node.backlog, node.backlog + i,
            (node.backlog_cnt - i) * sizeof(char *));
    node.backlog_cnt -= i;
}

/* Send msg and free it. keep: if it cannot be sent now, keep it for later. */
static void send_json(cJSON *msg, pj_bool_t keep)
{
    char *text = cJSON_PrintUnformatted(msg);

    cJSON_Delete(msg);
    if (text == NULL)
        return;
    if (node.ws && node.welcomed &&
        ws_send_text(node.ws, text, strlen(text)) == PJ_SUCCESS) {
        free(text);
        return;
    }
    if (keep)
        backlog_push(text);
    else
        free(text);
}

/* An event envelope; target is "call", "room", ... or NULL. Fill data and
 * pass to send_event(). */
static cJSON *event_new(const char *name, const char *target_field,
                        const char *target, cJSON **data)
{
    cJSON *m = cJSON_CreateObject();

    cJSON_AddStringToObject(m, "kind", "event");
    cJSON_AddStringToObject(m, "event", name);
    cJSON_AddNumberToObject(m, "ts", (double)now_ms());
    if (target_field)
        cJSON_AddStringToObject(m, target_field, target);
    *data = cJSON_AddObjectToObject(m, "data");
    return m;
}

static void send_event(cJSON *m, pj_bool_t keep)
{
    cJSON_AddNumberToObject(m, "seq", (double)++node.seq);
    send_json(m, keep);
}

static void reply(const char *id, const char *code, const char *message)
{
    cJSON *m = cJSON_CreateObject();

    cJSON_AddStringToObject(m, "kind", code ? "error" : "ack");
    cJSON_AddStringToObject(m, "id", id ? id : "");
    if (code) {
        cJSON *d = cJSON_AddObjectToObject(m, "data");
        cJSON_AddStringToObject(d, "code", code);
        cJSON_AddStringToObject(d, "message", message ? message : code);
    }
    send_json(m, PJ_FALSE);
}

/* ---- events ----------------------------------------------------------------- */

static void add_str(cJSON *o, const char *name, const pj_str_t *s)
{
    char buf[512];
    pj_ansi_snprintf(buf, sizeof(buf), "%.*s", (int)s->slen, s->ptr);
    cJSON_AddStringToObject(o, name, buf);
}

static void add_headers(cJSON *data, pjsip_rx_data *rdata)
{
    cJSON *h = cJSON_AddObjectToObject(data, "headers");
    const pjsip_hdr *hdr;
    const pjsip_msg *msg;

    if (rdata == NULL)
        return;
    msg = rdata->msg_info.msg;
    for (hdr = msg->hdr.next; hdr != &msg->hdr; hdr = hdr->next) {
        char buf[1024], name[128];
        int n;
        cJSON *list;

        switch (hdr->type) {
        case PJSIP_H_VIA: case PJSIP_H_FROM: case PJSIP_H_TO:
        case PJSIP_H_CALL_ID: case PJSIP_H_CSEQ: case PJSIP_H_CONTACT:
        case PJSIP_H_CONTENT_TYPE: case PJSIP_H_CONTENT_LENGTH:
        case PJSIP_H_MAX_FORWARDS: case PJSIP_H_ROUTE: case PJSIP_H_RECORD_ROUTE:
            continue;
        default:
            break;
        }
        n = pjsip_hdr_print_on((void *)hdr, buf, sizeof(buf) - 1);
        if (n <= 0)
            continue;
        buf[n] = '\0';
        pj_ansi_snprintf(name, sizeof(name), "%.*s",
                         (int)hdr->name.slen, hdr->name.ptr);
        /* printed as "Name: value" */
        const char *v = strchr(buf, ':');
        v = v ? v + 1 : buf;
        while (*v == ' ')
            v++;
        list = cJSON_GetObjectItemCaseSensitive(h, name);
        if (list == NULL)
            list = cJSON_AddArrayToObject(h, name);
        cJSON_AddItemToArray(list, cJSON_CreateString(v));
    }
}

static void account_of(tad_session_t *call, char out[64])
{
    pj_ansi_strxcpy(out, call->account ? call->account->id : "", 64);
}

/* rdata: the INVITE when still at hand, else NULL */
static void fallback(rcall_t *rc, const char *why, pjsip_rx_data *rdata)
{
    tad_session_t *call = rc->call;
    tad_event_t ev = { .type = TAD_EV_INCOMING, .rdata = rdata };
    pj_bool_t has_scenario = call->account && call->route.scenario;

    PJ_LOG(3, (THIS_FILE, "call %s: %s, falling back to %s", rc->uuid, why,
               node.fallback == FB_REJECT ? "reject" :
               has_scenario ? "the scenario" : "reject (no scenario)"));
    /* the node has it from here on and reports it like its own calls, so
     * that a control plane which was told of the call hears of its end */
    pjsua_cancel_timer(&rc->timer);
    rc->observed = rc->decided = PJ_TRUE;
    if (node.ws == NULL)                /* no control plane at all */
        rcall_free(rc);
    if (node.fallback == FB_REJECT) {
        tad_reject(call, node.fallback_code);
        return;
    }
    if (!has_scenario) {
        tad_reject(call, PJSIP_SC_SERVICE_UNAVAILABLE);
        return;
    }
    /* without the INVITE at hand, ${header.X} stays empty. Straight to
     * the scenario: the control plane is not told about it twice. */
    if (call->ctl_data == rc) {
        call->ctl_data = NULL;
        call->observer = rc;
    }
    call->ctl = &scenario_controller;
    scenario_controller.on_event(call, &ev);
}

static void on_incoming_timeout(pj_timer_heap_t *th, pj_timer_entry *e)
{
    rcall_t *rc = e->user_data;

    PJ_UNUSED_ARG(th);
    if (!rc->decided)
        fallback(rc, "no decision from the control plane", NULL);
}

/* What the call is: in call.incoming, hello and the CDR */
static void add_call(cJSON *d, const rcall_t *rc)
{
    const tad_route_t *r = &rc->call->route;

    if (r->called[0])
        cJSON_AddStringToObject(d, "called", r->called);
    if (r->caller[0])
        cJSON_AddStringToObject(d, "caller", r->caller);
    if (r->line[0])
        cJSON_AddStringToObject(d, "line", r->line);
    if (r->ext[0])
        cJSON_AddStringToObject(d, "ext", r->ext);
    if (rc->from[0])
        cJSON_AddStringToObject(d, "from", rc->from);
}

/* call.incoming; driver: "control_plane" or "node" */
static void send_incoming(rcall_t *rc, const tad_event_t *ev, const char *driver)
{
    pjsua_call_info ci;
    cJSON *m, *d;
    char buf[512];

    pjsua_call_get_info(rc->call->leg[TAD_LEG_A].id, &ci);
    m = event_new("call.incoming", "call", rc->uuid, &d);
    cJSON_AddStringToObject(d, "account", rc->account);
    cJSON_AddStringToObject(d, "driver", driver);
    add_call(d, rc);
    add_str(d, "to", &ci.local_info);
    if (ev->rdata) {
        pjsip_rx_data *rd = ev->rdata;
        int n = pjsip_uri_print(PJSIP_URI_IN_REQ_URI,
                                rd->msg_info.msg->line.req.uri,
                                buf, sizeof(buf) - 1);
        buf[n > 0 ? n : 0] = '\0';
        cJSON_AddStringToObject(d, "request_uri", buf);
        cJSON_AddStringToObject(d, "remote", rc->remote);
    }
    add_headers(d, ev->rdata);
    send_event(m, PJ_FALSE);
}

static rcall_t *rcall_new(tad_session_t *call, const tad_event_t *ev)
{
    rcall_t *rc = PJ_POOL_ZALLOC_T(call->pool, rcall_t);
    pjsua_call_info ci;

    if (ev->type == TAD_EV_INCOMING &&
        pjsua_call_get_info(call->leg[TAD_LEG_A].id, &ci) == PJ_SUCCESS)
        pj_ansi_snprintf(rc->from, sizeof(rc->from), "%.*s",
                         (int)ci.remote_info.slen, ci.remote_info.ptr);
    if (ev->rdata)
        pj_ansi_snprintf(rc->remote, sizeof(rc->remote), "%s:%d",
                         ev->rdata->pkt_info.src_name,
                         ev->rdata->pkt_info.src_port);

    rc->call = call;
    rc->uuid = call->uuid;
    account_of(call, rc->account);
    pj_timer_entry_init(&rc->timer, 0, rc, &on_incoming_timeout);
    return rc;
}

static void ev_incoming(tad_session_t *call, const tad_event_t *ev)
{
    rcall_t *rc = rcall_new(call, ev);

    call->ctl_data = rc;
    if (!remote_ready()) {
        fallback(rc, "control plane not connected", ev->rdata);
        return;
    }
    send_incoming(rc, ev, "control_plane");

    pj_time_val delay = { (long)(node.incoming_timeout_ms / 1000),
                          (long)(node.incoming_timeout_ms % 1000) };
    pjsua_schedule_timer(&rc->timer, &delay);
}

/* call.outgoing: a call the node made for a room (room.invite) */
static void send_outgoing(rcall_t *rc, const tad_event_t *ev)
{
    cJSON *m, *d;

    pj_ansi_strxcpy(rc->last_room, ev->room, sizeof(rc->last_room));
    m = event_new("call.outgoing", "call", rc->uuid, &d);
    cJSON_AddStringToObject(d, "account", rc->account);
    cJSON_AddStringToObject(d, "driver", "node");
    cJSON_AddStringToObject(d, "uri", rc->call->leg[TAD_LEG_A].uri);
    cJSON_AddStringToObject(d, "room", ev->room);
    send_event(m, PJ_FALSE);
}

static void cdr_leg(cJSON *o, const tad_leg_info_t *l, pj_int64_t now)
{
    if (l->started_ms)
        cJSON_AddNumberToObject(o, "started_at", (double)l->started_ms);
    if (l->answered_ms)
        cJSON_AddNumberToObject(o, "answered_at", (double)l->answered_ms);
    cJSON_AddNumberToObject(o, "ended_at",
                            (double)(l->ended_ms ? l->ended_ms : now));
}

static void ev_ended(rcall_t *rc)
{
    tad_session_t *call = rc->call;
    const tad_leg_info_t *a = &call->leg[TAD_LEG_A], *b = &call->leg[TAD_LEG_B];
    cJSON *m, *d, *cdr, *o;
    const char *reason;
    int code = a->code;
    pj_int64_t now = now_ms();

    if (call->transferred)
        reason = "transferred";
    else if (call->outgoing && !a->answered_ms)
        reason = call->no_answer ? "no_answer" :
                 rc->local_hangup || call->local_end ? "canceled" : "failed";
    else if (rc->local_hangup || call->local_end)
        reason = a->answered_ms ? "local_hangup" : "rejected";
    else if (!a->answered_ms)
        reason = code == 487 || code == 0 ? "canceled" : "rejected";
    else
        reason = "remote_hangup";

    m = event_new("call.ended", "call", rc->uuid, &d);
    cJSON_AddStringToObject(d, "reason", reason);
    cJSON_AddNumberToObject(d, "code", code);
    cdr = cJSON_AddObjectToObject(d, "cdr");
    cJSON_AddStringToObject(cdr, "account", rc->account);
    add_call(cdr, rc);
    if (rc->last_room[0])
        cJSON_AddStringToObject(cdr, "room", rc->last_room);
    if (call->message.dropped && !call->message.kept)
        cJSON_AddStringToObject(cdr, "no_message", call->message.dropped);
    cJSON_AddNumberToObject(cdr, "created_at", (double)call->created_ms);
    o = cJSON_AddObjectToObject(cdr, "a");
    if (call->outgoing)
        cJSON_AddStringToObject(o, "uri", a->uri);
    if (a->answered_ms)
        cJSON_AddNumberToObject(o, "answered_at", (double)a->answered_ms);
    cJSON_AddNumberToObject(o, "ended_at",
                            (double)(a->ended_ms ? a->ended_ms : now));
    if (b->started_ms) {
        o = cJSON_AddObjectToObject(cdr, "b");
        cJSON_AddStringToObject(o, "uri", b->uri);
        cdr_leg(o, b, now);
        if (b->code)
            cJSON_AddNumberToObject(o, "code", b->code);
    }
    send_event(m, PJ_TRUE);
    rcall_free(rc);
}

/* Events after call.incoming, for calls driven from here or observed */
static void report(rcall_t *rc, const tad_event_t *ev)
{
    tad_session_t *call = rc->call;
    cJSON *m, *d;

    switch (ev->type) {
    case TAD_EV_ANSWERED:
        m = event_new("call.answered", "call", rc->uuid, &d);
        send_event(m, PJ_FALSE);
        break;
    case TAD_EV_ENDED:
        ev_ended(rc);
        break;
    case TAD_EV_DTMF: {
        char digit[2] = { (char)ev->digit, 0 };
        m = event_new("call.dtmf", "call", rc->uuid, &d);
        cJSON_AddStringToObject(d, "digit", digit);
        cJSON_AddStringToObject(d, "method",
                                ev->method == TAD_DTMF_INFO ? "info" :
                                ev->method == TAD_DTMF_INBAND ? "inband" : "rfc4733");
        send_event(m, PJ_FALSE);
        break;
    }
    case TAD_EV_PLAY_DONE:
        if (rc->observed || ev->tag != rc->tag_seq[ev->leg])
            break;                      /* the scenario's, or an older one */
        m = event_new("call.play_done", "call", rc->uuid, &d);
        cJSON_AddStringToObject(d, "leg", ev->leg == TAD_LEG_B ? "b" : "a");
        if (rc->tag[ev->leg][0])
            cJSON_AddStringToObject(d, "tag", rc->tag[ev->leg]);
        send_event(m, PJ_FALSE);
        break;
    case TAD_EV_JOINED:
        pj_ansi_strxcpy(rc->room, ev->room, sizeof(rc->room));
        pj_ansi_strxcpy(rc->last_room, ev->room, sizeof(rc->last_room));
        m = event_new("call.joined", "call", rc->uuid, &d);
        cJSON_AddStringToObject(d, "room", ev->room);
        cJSON_AddNumberToObject(d, "participants", ev->participants);
        cJSON_AddStringToObject(d, "role", room_role_name(rc->call->member.role));
        cJSON_AddBoolToObject(d, "muted", rc->call->member.muted);
        if (room_waiting(rc->call))
            cJSON_AddTrueToObject(d, "waiting");
        send_event(m, PJ_FALSE);
        break;
    case TAD_EV_LEFT:
        rc->room[0] = '\0';
        m = event_new("call.left", "call", rc->uuid, &d);
        cJSON_AddStringToObject(d, "room", ev->room);
        cJSON_AddStringToObject(d, "reason",
                                ev->reason == TAD_LEFT_HANGUP ? "hangup" :
                                ev->reason == TAD_LEFT_CLOSED ? "closed" : "left");
        cJSON_AddNumberToObject(d, "participants", ev->participants);
        send_event(m, PJ_FALSE);
        break;
    case TAD_EV_DIAL_CONFIRMED:
        m = event_new("call.dial_answered", "call", rc->uuid, &d);
        cJSON_AddNumberToObject(d, "code", 200);
        send_event(m, PJ_FALSE);
        break;
    case TAD_EV_DIAL_ENDED:
        m = event_new("call.dial_ended", "call", rc->uuid, &d);
        cJSON_AddNumberToObject(d, "code", ev->code);
        cJSON_AddStringToObject(d, "reason",
                                call->leg[TAD_LEG_B].answered_ms ? "ended"
                                                                : "failed");
        send_event(m, PJ_FALSE);
        break;
    case TAD_EV_BLOCK:
        pj_ansi_strxcpy(rc->block, ev->block, sizeof(rc->block));
        pj_ansi_strxcpy(rc->block_type, ev->block_type, sizeof(rc->block_type));
        m = event_new("call.block", "call", rc->uuid, &d);
        cJSON_AddStringToObject(d, "block", ev->block);
        cJSON_AddStringToObject(d, "type", ev->block_type);
        send_event(m, PJ_FALSE);
        break;
    default:
        break;
    }
}

static void remote_on_event(tad_session_t *call, const tad_event_t *ev)
{
    rcall_t *rc;

    if (ev->type == TAD_EV_INCOMING) {
        ev_incoming(call, ev);
        return;
    }
    rc = rcall_of(call);
    if (rc)
        report(rc, ev);
}

void remote_observe(tad_session_t *call, const tad_event_t *ev)
{
    rcall_t *rc;

    if (node.ws == NULL)
        return;                         /* no control plane at all */
    if (ev->type == TAD_EV_INCOMING || ev->type == TAD_EV_OUTGOING) {
        rc = rcall_new(call, ev);
        rc->observed = rc->decided = PJ_TRUE;
        call->observer = rc;
        if (ev->type == TAD_EV_OUTGOING)
            send_outgoing(rc, ev);
        else
            send_incoming(rc, ev, "node");
        return;
    }
    rc = call->observer;
    if (rc)
        report(rc, ev);
}

const tad_controller_t remote_controller = {
    .name = "remote",
    .on_event = &remote_on_event,
};

/* ---- commands --------------------------------------------------------------- */

typedef struct {
    const char *id;
    rcall_t    *rc;
    cJSON      *data;
} cmd_t;

static const char *str_arg(const cmd_t *c, const char *name, const char *def)
{
    const cJSON *v = cJSON_GetObjectItemCaseSensitive(c->data, name);
    return cJSON_IsString(v) ? v->valuestring : def;
}

static int int_arg(const cmd_t *c, const char *name, int def)
{
    const cJSON *v = cJSON_GetObjectItemCaseSensitive(c->data, name);
    return cJSON_IsNumber(v) ? v->valueint : def;
}

static pj_bool_t bool_arg(const cmd_t *c, const char *name, pj_bool_t def)
{
    const cJSON *v = cJSON_GetObjectItemCaseSensitive(c->data, name);
    return cJSON_IsBool(v) ? (pj_bool_t)cJSON_IsTrue(v) : def;
}

static int leg_arg(const cmd_t *c, tad_leg_t *leg)
{
    const char *l = str_arg(c, "leg", "a");
    if (strcmp(l, "a") == 0) *leg = TAD_LEG_A;
    else if (strcmp(l, "b") == 0) *leg = TAD_LEG_B;
    else return -1;
    return 0;
}

static void decided(rcall_t *rc)
{
    rc->decided = PJ_TRUE;
    pjsua_cancel_timer(&rc->timer);
}

#define OK()            do { reply(c->id, NULL, NULL); return; } while (0)
#define FAIL(code, msg) do { reply(c->id, code, msg); return; } while (0)

static void cmd_answer_code(const cmd_t *c, int code)
{
    decided(c->rc);
    if (tad_answer(c->rc->call, code) != 0)
        FAIL("invalid_state", "cannot answer in this state");
    OK();
}

static void cmd_ring(const cmd_t *c)     { cmd_answer_code(c, 180); }
static void cmd_progress(const cmd_t *c) { cmd_answer_code(c, 183); }
static void cmd_answer(const cmd_t *c)   { cmd_answer_code(c, 200); }

static void cmd_hangup(const cmd_t *c)
{
    rcall_t *rc = c->rc;

    decided(rc);
    rc->local_hangup = PJ_TRUE;
    if (rc->call->leg[TAD_LEG_A].answered_ms || rc->call->outgoing)
        tad_hangup(rc->call);            /* BYE, or CANCEL of our own call */
    else
        tad_reject(rc->call, int_arg(c, "code", 486));
    OK();
}

pj_bool_t remote_dial_allowed(const char *uri)
{
    return dial_allowed(uri) != 0;
}

static int dial_allowed(const char *uri)
{
    for (unsigned i = 0; i < node.dial_allow_cnt; i++)
        if (regexec(&node.dial_allow[i], uri, 0, NULL, 0) == 0)
            return 1;
    return 0;
}

static void cmd_transfer(const cmd_t *c)
{
    const char *uri = str_arg(c, "uri", NULL);

    if (uri == NULL)
        FAIL("bad_request", "uri missing");
    if (!dial_allowed(uri))
        FAIL("forbidden", "destination not in dial_allow");
    if (tad_transfer(c->rc->call, uri) != 0)
        FAIL("invalid_state", "cannot transfer in this state");
    OK();
}

static int safe_name(const char *f)
{
    return f[0] != '\0' && f[0] != '/' && strstr(f, "..") == NULL;
}

static void cmd_play(const cmd_t *c)
{
    rcall_t *rc = c->rc;
    const cJSON *files = cJSON_GetObjectItemCaseSensitive(c->data, "files");
    pj_bool_t loop = bool_arg(c, "loop", PJ_FALSE);
    const char *tag = str_arg(c, "tag", "");
    tad_leg_t leg;
    char paths[32][256];
    const char *list[32];
    int n = 0, rc_play;
    const cJSON *f;

    if (leg_arg(c, &leg) != 0)
        FAIL("bad_request", "leg must be a or b");
    if (!cJSON_IsArray(files) || cJSON_GetArraySize(files) == 0 ||
        cJSON_GetArraySize(files) > 32)
        FAIL("bad_request", "files: 1 to 32 names");
    cJSON_ArrayForEach(f, files) {
        if (!cJSON_IsString(f) || !safe_name(f->valuestring))
            FAIL("bad_request", "file names must be relative, without ..");
        if (tad_sound_path(f->valuestring, paths[n]) != 0)
            FAIL("not_found", f->valuestring);
        list[n] = paths[n];
        n++;
    }

    int seq = ++rc->tag_seq[leg];
    pj_ansi_strxcpy(rc->tag[leg], tag, sizeof(rc->tag[leg]));
    rc_play = tad_play_list(rc->call, leg, list, (unsigned)n, loop, seq);
    if (rc_play != 0)
        FAIL("invalid_state", "no media on that leg");
    OK();
}

static void cmd_play_stop(const cmd_t *c)
{
    tad_leg_t leg;

    if (leg_arg(c, &leg) != 0)
        FAIL("bad_request", "leg must be a or b");
    c->rc->tag_seq[leg]++;
    tad_play_stop(c->rc->call, leg);
    OK();
}

static void cmd_tone(const cmd_t *c)
{
    const cJSON *t = cJSON_GetObjectItemCaseSensitive(c->data, "tone");
    pj_bool_t loop = bool_arg(c, "loop", PJ_TRUE);
    pjmedia_tone_desc tone;
    int r;

    pj_bzero(&tone, sizeof(tone));
    if (cJSON_IsString(t) && strcmp(t->valuestring, "ringback") == 0 && loop) {
        r = tad_ringback(c->rc->call);
    } else {
        if (cJSON_IsString(t) && strcmp(t->valuestring, "ringback") == 0) {
            tone.freq1 = tone.freq2 = 425; tone.on_msec = 1000; tone.off_msec = 4000;
        } else if (cJSON_IsString(t) && strcmp(t->valuestring, "busy") == 0) {
            tone.freq1 = tone.freq2 = 425; tone.on_msec = 480; tone.off_msec = 480;
        } else if (cJSON_IsString(t) && strcmp(t->valuestring, "congestion") == 0) {
            tone.freq1 = tone.freq2 = 425; tone.on_msec = 240; tone.off_msec = 240;
        } else if (cJSON_IsObject(t)) {
            const cJSON *fr = cJSON_GetObjectItemCaseSensitive(t, "freq");
            const cJSON *on = cJSON_GetObjectItemCaseSensitive(t, "on_ms");
            const cJSON *off = cJSON_GetObjectItemCaseSensitive(t, "off_ms");
            if (!cJSON_IsArray(fr) || cJSON_GetArraySize(fr) < 1 ||
                !cJSON_IsNumber(on) || !cJSON_IsNumber(off))
                FAIL("bad_request", "tone: freq, on_ms, off_ms");
            tone.freq1 = (short)cJSON_GetArrayItem(fr, 0)->valueint;
            tone.freq2 = cJSON_GetArraySize(fr) > 1 &&
                         cJSON_GetArrayItem(fr, 1)->valueint > 0
                         ? (short)cJSON_GetArrayItem(fr, 1)->valueint : tone.freq1;
            tone.on_msec = (short)on->valueint;
            tone.off_msec = (short)off->valueint;
        } else {
            FAIL("bad_request", "tone: ringback, busy, congestion or an object");
        }
        r = tad_tone(c->rc->call, &tone, loop);
    }
    if (r != 0)
        FAIL("invalid_state", "no media");
    OK();
}

static void cmd_tone_stop(const cmd_t *c)
{
    tad_tone_stop(c->rc->call);
    OK();
}

static void cmd_dial(const cmd_t *c)
{
    rcall_t *rc = c->rc;
    const char *uri = str_arg(c, "uri", NULL);

    if (uri == NULL)
        FAIL("bad_request", "uri missing");
    if (!dial_allowed(uri))
        FAIL("forbidden", "destination not in dial_allow");
    if (tad_dial(rc->call, uri) != 0)
        FAIL("invalid_state", "cannot dial in this state");
    OK();
}

static void cmd_dial_cancel(const cmd_t *c)
{
    tad_dial_cancel(c->rc->call);
    OK();
}

static void cmd_join(const cmd_t *c)
{
    rcall_t *rc = c->rc;
    const char *room = str_arg(c, "room", NULL);
    const char *role = str_arg(c, "role", "speaker");
    int max = int_arg(c, "max_participants", 0);
    tad_role_t r;

    if (room == NULL || room[0] == '\0' || strlen(room) >= 64)
        FAIL("bad_request", "room: 1 to 63 characters");
    if (strcmp(role, "speaker") == 0)
        r = TAD_ROLE_SPEAKER;
    else if (strcmp(role, "listener") == 0)
        r = TAD_ROLE_LISTENER;
    else if (strcmp(role, "host") == 0)
        r = TAD_ROLE_HOST;
    else
        FAIL("bad_request", "role must be speaker, listener or host");
    if (max < 0)
        FAIL("bad_request", "max_participants must be positive");
    if (!session_leg_up(rc->call, TAD_LEG_A))
        FAIL("invalid_state", "the call is not up");
    if (room_full(room, r))
        FAIL("busy", "the room is full");
    tad_play_stop(rc->call, TAD_LEG_A);
    tad_tone_stop(rc->call);
    if (room_join(rc->call, room, r, bool_arg(c, "muted", PJ_FALSE),
                  (unsigned)max) != 0)
        FAIL("busy", "cannot join the room");
    OK();                               /* call.joined has gone out */
}

static void cmd_leave(const cmd_t *c)
{
    if (c->rc->call->member.room == NULL)
        FAIL("invalid_state", "not in a room");
    room_leave(c->rc->call, TAD_LEFT_LEFT);
    OK();
}

static void cmd_mute(const cmd_t *c)
{
    const cJSON *v = cJSON_GetObjectItemCaseSensitive(c->data, "muted");

    if (!cJSON_IsBool(v))
        FAIL("bad_request", "muted: true or false");
    if (room_mute(c->rc->call, (pj_bool_t)cJSON_IsTrue(v)) != 0)
        FAIL("invalid_state", "not in a room");
    OK();
}

typedef void (*cmd_fn)(const cmd_t *c);

static const struct { const char *op; cmd_fn fn; } call_ops[] = {
    { "call.ring",        cmd_ring },
    { "call.progress",    cmd_progress },
    { "call.answer",      cmd_answer },
    { "call.hangup",      cmd_hangup },
    { "call.transfer",    cmd_transfer },
    { "call.play",        cmd_play },
    { "call.play_stop",   cmd_play_stop },
    { "call.tone",        cmd_tone },
    { "call.tone_stop",   cmd_tone_stop },
    { "call.dial",        cmd_dial },
    { "call.dial_cancel", cmd_dial_cancel },
    { "call.join",        cmd_join },
    { "call.leave",       cmd_leave },
    { "call.mute",        cmd_mute },
};

/* ---- rooms and recordings ------------------------------------------------ */

/* files of a play command as paths; the count, or -1 after replying */
static int file_list(const cmd_t *c, char paths[32][256], const char *list[32])
{
    const cJSON *files = cJSON_GetObjectItemCaseSensitive(c->data, "files");
    const cJSON *f;
    int n = 0;

    if (!cJSON_IsArray(files) || cJSON_GetArraySize(files) == 0 ||
        cJSON_GetArraySize(files) > 32) {
        reply(c->id, "bad_request", "files: 1 to 32 names");
        return -1;
    }
    cJSON_ArrayForEach(f, files) {
        if (!cJSON_IsString(f) || !safe_name(f->valuestring)) {
            reply(c->id, "bad_request", "file names must be relative, without ..");
            return -1;
        }
        if (tad_sound_path(f->valuestring, paths[n]) != 0) {
            reply(c->id, "not_found", f->valuestring);
            return -1;
        }
        list[n] = paths[n];
        n++;
    }
    return n;
}

static void cmd_room_play(const char *id, tad_room_t *r, const cJSON *data)
{
    cmd_t c = { id, NULL, (cJSON *)data };
    char paths[32][256];
    const char *list[32];
    int n = file_list(&c, paths, list);

    if (n < 0)
        return;
    if (room_play(r, list, (unsigned)n, str_arg(&c, "tag", "")) != 0) {
        reply(id, "internal", "cannot play into the room");
        return;
    }
    reply(id, NULL, NULL);
}

static void cmd_room_close(const char *id, tad_room_t *r, const cJSON *data)
{
    cmd_t c = { id, NULL, (cJSON *)data };

    reply(id, NULL, NULL);
    room_close(r, bool_arg(&c, "hangup", PJ_TRUE));
}

/* Call somebody and put them into the room when they answer. */
static void cmd_room_invite(const char *id, tad_room_t *r, const cJSON *data)
{
    cmd_t c = { id, NULL, (cJSON *)data };
    const char *uri = str_arg(&c, "uri", NULL);
    const char *account = str_arg(&c, "account", NULL);
    int timeout = int_arg(&c, "timeout_s", 45);
    const char *why = NULL;
    tad_account_t *acc;

    if (uri == NULL || strlen(uri) >= 256 ||
        pjsua_verify_sip_url(uri) != PJ_SUCCESS)
        reply(id, "bad_request", "uri: a SIP URI");
    else if (account == NULL || (acc = accounts_find(account)) == NULL)
        reply(id, "bad_request", "account: one of this node's accounts");
    else if (timeout < 5 || timeout > 300)
        reply(id, "bad_request", "timeout_s: 5 to 300");
    else if (!dial_allowed(uri))
        reply(id, "forbidden", "destination not in dial_allow");
    else if (node_draining())
        reply(id, "invalid_state", "the node is draining");
    else if (r->count >= r->max)
        reply(id, "busy", "the room is full");
    else if (node_call_count() >= node_call_limit())
        reply(id, "busy", "too many calls on the node");
    else if (invite_call(acc, r->id, uri, (unsigned)timeout, &why) != 0)
        reply(id, "internal", why);
    else
        reply(id, NULL, NULL);
}

typedef struct { const char *id; pj_bool_t found; } rec_find_t;

static int rec_in_call(tad_session_t *s, void *arg)
{
    rec_find_t *f = arg;
    if (s->recorder != PJSUA_INVALID_ID && strcmp(s->rec_id, f->id) == 0) {
        tad_record_stop(s);
        f->found = PJ_TRUE;
        return 1;
    }
    return 0;
}

static void rec_in_room(tad_room_t *r, void *arg)
{
    rec_find_t *f = arg;
    if (!f->found && r->recorder != PJSUA_INVALID_ID &&
        strcmp(r->rec_id, f->id) == 0) {
        room_record_stop(r);
        f->found = PJ_TRUE;
    }
}

/* Stop recording rec_id wherever it runs; false if it does not. */
static pj_bool_t rec_stop(const char *rec_id)
{
    rec_find_t f = { rec_id, PJ_FALSE };

    session_foreach(&rec_in_call, &f);
    if (!f.found)
        room_foreach(&rec_in_room, &f);
    return f.found;
}

static int rec_exists_call(tad_session_t *s, void *arg)
{
    rec_find_t *f = arg;
    if (s->recorder != PJSUA_INVALID_ID && strcmp(s->rec_id, f->id) == 0)
        f->found = PJ_TRUE;
    return f->found;
}

static void rec_exists_room(tad_room_t *r, void *arg)
{
    rec_find_t *f = arg;
    if (r->recorder != PJSUA_INVALID_ID && strcmp(r->rec_id, f->id) == 0)
        f->found = PJ_TRUE;
}

static void cmd_recording_start(const char *id, const char *rec,
                                const cJSON *data)
{
    cmd_t c = { id, NULL, (cJSON *)data };
    const char *call = str_arg(&c, "call", NULL);
    const char *room = str_arg(&c, "room", NULL);
    const char *format = str_arg(&c, "format", "wav");
    rec_find_t f = { rec, PJ_FALSE };

    if (!safe_name(rec) || strlen(rec) >= 64 || strchr(rec, '/')) {
        reply(id, "bad_request", "recording id: up to 63 characters, no / or ..");
        return;
    }
    if (strcmp(format, "wav") != 0) {
        reply(id, "bad_request", "format: wav only");
        return;
    }
    if ((call == NULL) == (room == NULL)) {
        reply(id, "bad_request", "call or room, one of them");
        return;
    }
    session_foreach(&rec_exists_call, &f);
    room_foreach(&rec_exists_room, &f);
    if (f.found) {
        reply(id, "invalid_state", "this recording is already running");
        return;
    }
    if (call) {
        rcall_t *rc = rcall_find(call);
        if (rc == NULL) {
            reply(id, "no_such_call", call);
            return;
        }
        if (tad_record_start_as(rc->call, rec, rec) != 0) {
            reply(id, "invalid_state", "the call is recording already, or not up");
            return;
        }
    } else {
        tad_room_t *r = room_find(room);
        if (r == NULL) {
            reply(id, "no_such_room", room);
            return;
        }
        if (room_record_start(r, rec, rec) != 0) {
            reply(id, "invalid_state", "the room is recording already");
            return;
        }
    }
    reply(id, NULL, NULL);
}

static void on_recording(const tad_recording_t *r)
{
    cJSON *m, *d;

    if (r->rec_id[0] == '\0' || node.ws == NULL)
        return;                 /* nobody asked for it, or nobody to tell */
    m = event_new("recording.done", "recording", r->rec_id, &d);
    if (r->call)
        cJSON_AddStringToObject(d, "call", r->call);
    if (r->room)
        cJSON_AddStringToObject(d, "room", r->room);
    cJSON_AddStringToObject(d, "file", r->file);
    cJSON_AddNumberToObject(d, "duration_ms", r->duration_ms);
    cJSON_AddNumberToObject(d, "bytes", (double)r->bytes);
    if (r->note) {                      /* a message, or a room as set up */
        static const char *const fields[] = { "mailbox", "account", "line",
                                              "caller", "from", "called",
                                              "at", "participants" };
        for (unsigned i = 0; i < PJ_ARRAY_SIZE(fields); i++) {
            const cJSON *v = cJSON_GetObjectItemCaseSensitive(r->note, fields[i]);
            if (v)
                cJSON_AddItemToObject(d, fields[i], cJSON_Duplicate(v, 0));
        }
    }
    send_event(m, PJ_TRUE);
}

static void on_room_play_done(const tad_room_t *r, const char *tag)
{
    cJSON *m, *d;

    m = event_new("room.play_done", "room", r->id, &d);
    if (tag[0])
        cJSON_AddStringToObject(d, "tag", tag);
    send_event(m, PJ_FALSE);
}

static void on_room_closed(const tad_room_t *r)
{
    cJSON *m, *d;

    invite_room_closed(r->id);
    if (node.ws == NULL)
        return;                         /* no control plane at all */
    m = event_new("room.closed", "room", r->id, &d);
    cJSON_AddNumberToObject(d, "created_at", (double)r->created_ms);
    cJSON_AddNumberToObject(d, "max_participants", r->max);
    send_event(m, PJ_TRUE);
}

static void count_room_rec(tad_room_t *r, void *arg)
{
    *(unsigned *)arg += r->recorder != PJSUA_INVALID_ID;
}

static unsigned recordings_running(void)
{
    unsigned n = session_count_recording();
    room_foreach(&count_room_rec, &n);
    return n;
}

/* ---- node commands ---------------------------------------------------------- */

/* ---- node: registrations, drain, heartbeat -------------------------------- */

static void send_registration(const tad_account_t *a)
{
    cJSON *m, *d;
    const char *state = account_reg_name(a);

    if (state == NULL)
        return;
    m = event_new("account.registration", "account", a->id, &d);
    cJSON_AddStringToObject(d, "state", state);
    cJSON_AddNumberToObject(d, "code", a->reg_code);
    if (a->reg_state == TAD_REG_REGISTERED)
        cJSON_AddNumberToObject(d, "expires_s", a->reg_expires);
    send_event(m, PJ_FALSE);
}

static void on_registration(const tad_account_t *a)
{
    send_registration(a);
}

/* After welcome: what the control plane cannot know after a reconnect. */
static void send_registrations(void)
{
    for (tad_account_t *a = accounts_next(NULL); a; a = accounts_next(a))
        if (!a->removed)
            send_registration(a);
}

void remote_drained(void)
{
    cJSON *m, *d;

    m = event_new("node.drained", NULL, NULL, &d);
    send_event(m, PJ_TRUE);
}

static pj_int64_t cpu_us(void)
{
    struct rusage ru;

    if (getrusage(RUSAGE_SELF, &ru) != 0)
        return -1;
    return (pj_int64_t)(ru.ru_utime.tv_sec + ru.ru_stime.tv_sec) * 1000000 +
           ru.ru_utime.tv_usec + ru.ru_stime.tv_usec;
}

static void send_heartbeat(void)
{
    cJSON *m = cJSON_CreateObject(), *d;
    pj_int64_t now = now_ms(), cpu = cpu_us();

    cJSON_AddStringToObject(m, "kind", "heartbeat");
    cJSON_AddNumberToObject(m, "ts", (double)now);
    d = cJSON_AddObjectToObject(m, "data");
    cJSON_AddNumberToObject(d, "calls", node_call_count());
    cJSON_AddNumberToObject(d, "rooms", room_count());
    cJSON_AddNumberToObject(d, "streams", 0);
    cJSON_AddNumberToObject(d, "recordings", recordings_running());
    if (settings()->files_remote)
        cJSON_AddNumberToObject(d, "waiting", files_waiting());
    if (cpu >= 0 && node.hb_cpu_us >= 0 && now > node.hb_wall_ms &&
        node.hb_wall_ms > 0) {
        double load = (double)(cpu - node.hb_cpu_us) /
                      ((double)(now - node.hb_wall_ms) * 1000.0);
        cJSON_AddNumberToObject(d, "cpu", (double)(int)(load * 1000 + 0.5) / 1000);
    }
    cJSON_AddBoolToObject(d, "draining", node_draining());
    node.hb_wall_ms = now;
    node.hb_cpu_us = cpu;
    send_json(m, PJ_FALSE);
}

static void on_heartbeat(pj_timer_heap_t *th, pj_timer_entry *e)
{
    pj_time_val delay = { (long)node.heartbeat_s, 0 };

    PJ_UNUSED_ARG(th);
    e->id = 0;
    if (!node.welcomed)
        return;
    send_heartbeat();
    pj_timer_entry_init(&node.heartbeat, 1, NULL, &on_heartbeat);
    if (pjsua_schedule_timer(&node.heartbeat, &delay) != PJ_SUCCESS)
        node.heartbeat.id = 0;
}

static void heartbeat_start(void)
{
    pj_time_val delay = { (long)node.heartbeat_s, 0 };

    heartbeat_stop();
    node.hb_wall_ms = now_ms();
    node.hb_cpu_us = cpu_us();
    send_heartbeat();                   /* the first one right away */
    pj_timer_entry_init(&node.heartbeat, 1, NULL, &on_heartbeat);
    if (pjsua_schedule_timer(&node.heartbeat, &delay) != PJ_SUCCESS)
        node.heartbeat.id = 0;
}

static void heartbeat_stop(void)
{
    if (node.heartbeat.id) {
        pjsua_cancel_timer(&node.heartbeat);
        node.heartbeat.id = 0;
    }
}

/* ---- node.configure ------------------------------------------------------- */

#define CONF_ACC_MAX   PJSUA_MAX_ACC
#define CONF_CODEC_MAX 16

/* An account of node.configure: its scenario is an inline document. */
static int parse_account(perr_t *e, const cJSON *o, unsigned i, tad_acc_spec_t *a)
{
    cfg_scenarios_t sc;
    char why[200];

    if (cfg_account(e, o, i, a, &sc) != 0)
        return -1;
    if (sc.account) {
        a->scenario = scenario_from_json(sc.account, why, sizeof(why));
        if (a->scenario == NULL)
            return cfg_bad(e, "accounts[%u].scenario.%s", i, why);
    }
    for (unsigned j = 0; j < a->nlines; j++) {
        if (sc.line[j] == NULL)
            continue;
        a->line[j].scenario = scenario_from_json(sc.line[j], why, sizeof(why));
        if (a->line[j].scenario == NULL)
            return cfg_bad(e, "accounts[%u].lines[%u].scenario.%s", i, j, why);
    }
    return 0;
}

/* A PIN of rooms[i]: 4 to 8 digits. Messages do not show it. */
static int parse_pin(perr_t *e, const cJSON *o, unsigned i, const char *name,
                     pj_bool_t required, char *dst)
{
    const cJSON *v = cJSON_GetObjectItemCaseSensitive(o, name);
    size_t n;

    if (!required && (v == NULL || cJSON_IsNull(v)))
        return 0;
    n = cJSON_IsString(v) ? strlen(v->valuestring) : 0;
    if (n < ROOM_PIN_MIN || n > ROOM_PIN_MAX ||
        strspn(v->valuestring, "0123456789") != n)
        return cfg_bad(e, "rooms[%u].%s: %d to %d digits", i, name,
                       ROOM_PIN_MIN, ROOM_PIN_MAX);
    strcpy(dst, v->valuestring);
    return 0;
}

/* Does one of two PINs begin with the other? "" is none. */
static pj_bool_t pins_clash(const char *a, const char *b)
{
    size_t n = PJ_MIN(strlen(a), strlen(b));

    return n > 0 && strncmp(a, b, n) == 0;
}

/* Does a PIN of one room begin with a PIN of the other? */
static pj_bool_t rooms_clash(const tad_room_conf_t *a, const tad_room_conf_t *b)
{
    const char *p[] = { a->pin, a->listen_pin, a->host_pin };
    const char *q[] = { b->pin, b->listen_pin, b->host_pin };

    for (unsigned i = 0; i < PJ_ARRAY_SIZE(p); i++)
        for (unsigned j = 0; j < PJ_ARRAY_SIZE(q); j++)
            if (pins_clash(p[i], q[j]))
                return PJ_TRUE;
    return PJ_FALSE;
}

/* The rooms callers find by PIN. No PIN may begin with another: the node
 * takes one as soon as it is complete. */
static int parse_rooms(perr_t *e, const cJSON *list, tad_room_conf_t **out,
                       unsigned *count)
{
    const cJSON *o, *v;
    unsigned i = 0;

    if (list == NULL || cJSON_IsNull(list))
        return 0;
    if (!cJSON_IsArray(list) || cJSON_GetArraySize(list) > ROOM_CONF_MAX)
        return cfg_bad(e, "rooms: a list of at most %d", ROOM_CONF_MAX);
    *out = calloc((size_t)cJSON_GetArraySize(list) + 1, sizeof(**out));
    if (*out == NULL)
        return cfg_bad(e, "rooms: out of memory");
    cJSON_ArrayForEach(o, list) {
        tad_room_conf_t *r = &(*out)[i];
        size_t n;

        v = cJSON_GetObjectItemCaseSensitive(o, "room");
        n = cJSON_IsString(v) ? strlen(v->valuestring) : 0;
        if (n == 0 || n >= sizeof(r->id) ||
            strspn(v->valuestring, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-.") != n)
            return cfg_bad(e, "rooms[%u].room: letters, digits, _ - .; at "
                           "most %d", i, (int)sizeof(r->id) - 1);
        strcpy(r->id, v->valuestring);
        if (parse_pin(e, o, i, "pin", PJ_TRUE, r->pin) != 0 ||
            parse_pin(e, o, i, "listen_pin", PJ_FALSE, r->listen_pin) != 0 ||
            parse_pin(e, o, i, "host_pin", PJ_FALSE, r->host_pin) != 0)
            return -1;
        v = cJSON_GetObjectItemCaseSensitive(o, "wait_for_host");
        if (v && !cJSON_IsNull(v) && !cJSON_IsBool(v))
            return cfg_bad(e, "rooms[%u].wait_for_host: true or false", i);
        r->wait_for_host = cJSON_IsTrue(v);
        v = cJSON_GetObjectItemCaseSensitive(o, "end_after_host_s");
        r->end_after_host = -1;
        if (v && !cJSON_IsNull(v)) {
            if (!cJSON_IsNumber(v) || v->valuedouble != v->valueint ||
                v->valueint < 0 || v->valueint > 3600)
                return cfg_bad(e, "rooms[%u].end_after_host_s: a whole number "
                               "0..3600", i);
            r->end_after_host = v->valueint;
        }
        if (r->host_pin[0] == '\0' && (r->wait_for_host || r->end_after_host >= 0))
            return cfg_bad(e, "rooms[%u].host_pin: missing, nobody could be "
                           "the host", i);
        v = cJSON_GetObjectItemCaseSensitive(o, "record");
        if (v && !cJSON_IsNull(v) && !cJSON_IsBool(v))
            return cfg_bad(e, "rooms[%u].record: true or false", i);
        r->record = cJSON_IsTrue(v);
        if (r->record && r->id[0] == '.')       /* it names a directory */
            return cfg_bad(e, "rooms[%u].room: cannot be recorded, begins "
                           "with a dot", i);
        v = cJSON_GetObjectItemCaseSensitive(o, "max_participants");
        if (v && !cJSON_IsNull(v)) {
            if (!cJSON_IsNumber(v) || v->valuedouble != v->valueint ||
                v->valueint < 1 || v->valueint > 1000)
                return cfg_bad(e, "rooms[%u].max_participants: a whole number "
                               "1..1000", i);
            r->max = (unsigned)v->valueint;
        }
        if (pins_clash(r->pin, r->listen_pin))
            return cfg_bad(e, "rooms[%u].listen_pin: one PIN of the room "
                           "begins with the other", i);
        if (pins_clash(r->pin, r->host_pin) ||
            pins_clash(r->listen_pin, r->host_pin))
            return cfg_bad(e, "rooms[%u].host_pin: one PIN of the room "
                           "begins with the other", i);
        for (unsigned j = 0; j < i; j++) {
            const tad_room_conf_t *q = &(*out)[j];
            if (strcmp(q->id, r->id) == 0)
                return cfg_bad(e, "rooms[%u].room: duplicate", i);
            if (rooms_clash(q, r))
                return cfg_bad(e, "rooms[%u]: a PIN begins with one of "
                               "rooms[%u], or that with it", i, j);
        }
        i++;
    }
    *count = i;
    return 0;
}

/* Everything of node.configure, checked before any of it is applied. */
typedef struct {
    tad_acc_spec_t   *accounts;
    unsigned         account_cnt;
    const char      *codecs[CONF_CODEC_MAX];
    unsigned         codec_cnt;
    pj_bool_t        has_codecs;
    int              max_calls;         /* -1: unchanged */
    unsigned         dtmf;
    unsigned         incoming_timeout_ms;
    int              fallback;          /* -1: unchanged */
    int              fallback_code;
    regex_t          dial_allow[DIAL_ALLOW_MAX];
    unsigned         dial_allow_cnt;
    pj_bool_t        has_dial_allow;
    tad_room_conf_t  *rooms;
    unsigned         room_cnt;
} conf_t;

static void conf_release(conf_t *c)
{
    for (unsigned i = 0; c->accounts && i < c->account_cnt + 1; i++)
        for (unsigned j = 0; j <= TAD_LINES_MAX; j++)
            scenario_free(j < TAD_LINES_MAX ? c->accounts[i].line[j].scenario
                                           : c->accounts[i].scenario);   /* those not taken */
    free(c->accounts);
    free(c->rooms);
    for (unsigned i = 0; i < c->dial_allow_cnt; i++)
        regfree(&c->dial_allow[i]);
    c->dial_allow_cnt = 0;
}

static int conf_parse(perr_t *e, const cJSON *data, conf_t *c)
{
    const cJSON *v, *x;
    unsigned i;

    c->max_calls = -1;
    c->fallback = -1;
    c->incoming_timeout_ms = node.incoming_timeout_ms;
    c->dtmf = TAD_DTMF_RFC4733 | TAD_DTMF_INFO;

    v = cJSON_GetObjectItemCaseSensitive(data, "accounts");
    if (v && !cJSON_IsNull(v)) {
        if (!cJSON_IsArray(v))
            return cfg_bad(e, "accounts: must be a list");
        if (cJSON_GetArraySize(v) > CONF_ACC_MAX - 1)
            return cfg_bad(e, "accounts: at most %d", CONF_ACC_MAX - 1);
        c->accounts = calloc((size_t)cJSON_GetArraySize(v) + 1, sizeof(tad_acc_spec_t));
        if (c->accounts == NULL)
            return cfg_bad(e, "accounts: out of memory");
        i = 0;
        cJSON_ArrayForEach(x, v) {
            c->account_cnt = i + 1;     /* what conf_release frees */
            if (parse_account(e, x, i, &c->accounts[i]) != 0)
                return -1;
            i++;
        }
        c->account_cnt = i;
    }

    if (parse_rooms(e, cJSON_GetObjectItemCaseSensitive(data, "rooms"),
                    &c->rooms, &c->room_cnt) != 0)
        return -1;

    v = cJSON_GetObjectItemCaseSensitive(data, "codecs");
    if (v && !cJSON_IsNull(v)) {
        if (!cJSON_IsArray(v) || cJSON_GetArraySize(v) == 0 ||
            cJSON_GetArraySize(v) > CONF_CODEC_MAX)
            return cfg_bad(e, "codecs: a list of 1 to %d names", CONF_CODEC_MAX);
        i = 0;
        cJSON_ArrayForEach(x, v) {
            if (!cJSON_IsString(x) || strchr(x->valuestring, '/') == NULL)
                return cfg_bad(e, "codecs[%u]: expected NAME/RATE", i);
            c->codecs[i++] = x->valuestring;
        }
        c->codec_cnt = i;
        c->has_codecs = PJ_TRUE;
        if (node_set_codecs(c->codecs, c->codec_cnt, PJ_FALSE, e->err, e->errlen))
            return -1;
    }

    v = cJSON_GetObjectItemCaseSensitive(data, "max_calls");
    if (v && !cJSON_IsNull(v)) {
        if (!cJSON_IsNumber(v) || v->valuedouble < 0 || v->valuedouble > 1e6)
            return cfg_bad(e, "max_calls: a number >= 0");
        c->max_calls = (int)v->valuedouble;
    }

    v = cJSON_GetObjectItemCaseSensitive(data, "dtmf_methods");
    if (v && !cJSON_IsNull(v) &&
        cfg_dtmf_list(e, v, "dtmf_methods", 0, &c->dtmf) != 0)
        return -1;

    v = cJSON_GetObjectItemCaseSensitive(data, "incoming_timeout_ms");
    if (cJSON_IsNumber(v) && v->valueint > 0)
        c->incoming_timeout_ms = (unsigned)v->valueint;

    v = cJSON_GetObjectItemCaseSensitive(data, "fallback");
    if (cJSON_IsObject(v)) {
        const cJSON *a = cJSON_GetObjectItemCaseSensitive(v, "action");
        const cJSON *code = cJSON_GetObjectItemCaseSensitive(v, "code");
        if (cJSON_IsString(a) && strcmp(a->valuestring, "reject") == 0) {
            c->fallback = FB_REJECT;
            c->fallback_code = cJSON_IsNumber(code) ? code->valueint : 503;
            if (c->fallback_code < 400 || c->fallback_code > 699)
                return cfg_bad(e, "fallback.code: 400..699");
        } else if (cJSON_IsString(a) && strcmp(a->valuestring, "scenario") == 0) {
            c->fallback = FB_SCENARIO;
        } else {
            return cfg_bad(e, "fallback.action: reject or scenario");
        }
    }

    v = cJSON_GetObjectItemCaseSensitive(data, "dial_allow");
    if (cJSON_IsArray(v)) {
        c->has_dial_allow = PJ_TRUE;
        cJSON_ArrayForEach(x, v) {
            if (c->dial_allow_cnt == DIAL_ALLOW_MAX || !cJSON_IsString(x) ||
                regcomp(&c->dial_allow[c->dial_allow_cnt], x->valuestring,
                        REG_EXTENDED | REG_NOSUB) != 0)
                return cfg_bad(e, "dial_allow: up to %d valid POSIX EREs",
                           DIAL_ALLOW_MAX);
            c->dial_allow_cnt++;
        }
    }
    return files_check(cJSON_GetObjectItemCaseSensitive(data, "sounds"), e->err,
                       e->errlen);
}

static void node_configure(const char *id, cJSON *data)
{
    conf_t c;
    char err[256];
    perr_t e = { err, sizeof(err) };
    int rc;

    memset(&c, 0, sizeof(c));
    if (conf_parse(&e, data, &c) != 0) {
        conf_release(&c);
        reply(id, "bad_request", err);
        return;
    }

    /* accounts check themselves completely before changing anything */
    rc = accounts_apply(c.accounts, c.account_cnt, err, sizeof(err));
    if (rc != 0) {
        conf_release(&c);
        reply(id, rc == -1 ? "bad_request" : "internal", err);
        return;
    }
    rooms_configure(c.rooms, c.room_cnt);
    c.rooms = NULL;                     /* now owned by the rooms */
    accounts_set_remote_dtmf(c.dtmf);
    node_set_codecs(c.has_codecs ? c.codecs : NULL, c.codec_cnt, PJ_TRUE,
                    err, sizeof(err));
    if (c.max_calls >= 0)
        node_limit_calls((unsigned)c.max_calls);
    node.incoming_timeout_ms = c.incoming_timeout_ms;
    if (c.fallback >= 0) {
        node.fallback = c.fallback;
        node.fallback_code = c.fallback == FB_REJECT ? c.fallback_code : 503;
    }
    if (c.has_dial_allow) {
        for (unsigned i = 0; i < node.dial_allow_cnt; i++)
            regfree(&node.dial_allow[i]);
        memcpy(node.dial_allow, c.dial_allow, c.dial_allow_cnt * sizeof(regex_t));
        node.dial_allow_cnt = c.dial_allow_cnt;
        c.dial_allow_cnt = 0;           /* now owned by node */
    }
    files_want(cJSON_GetObjectItemCaseSensitive(data, "sounds"));
    conf_release(&c);
    PJ_LOG(3, (THIS_FILE, "configured: %u account(s), %u room(s) from the control "
               "plane, call limit %u", c.account_cnt, c.room_cnt,
               node_call_limit()));
    reply(id, NULL, NULL);
}
/* ---- incoming messages (pjsua thread) -------------------------------------- */

static void on_cmd(cJSON *msg)
{
    const cJSON *id = cJSON_GetObjectItemCaseSensitive(msg, "id");
    const cJSON *op = cJSON_GetObjectItemCaseSensitive(msg, "op");
    const cJSON *call = cJSON_GetObjectItemCaseSensitive(msg, "call");
    cJSON *data = cJSON_GetObjectItemCaseSensitive(msg, "data");
    const char *ids = cJSON_IsString(id) ? id->valuestring : NULL;
    cmd_t c = { ids, NULL, data };

    if (ids == NULL || !cJSON_IsString(op)) {
        reply(ids, "bad_request", "id and op required");
        return;
    }
    if (strcmp(op->valuestring, "node.configure") == 0) {
        node_configure(ids, data);
        return;
    }
    if (strcmp(op->valuestring, "node.mailboxes") == 0) {
        if (files_mailboxes(cJSON_GetObjectItemCaseSensitive(data, "mailboxes")) != 0)
            reply(ids, "bad_request", "mailboxes: an object");
        else
            reply(ids, NULL, NULL);
        return;
    }
    if (strcmp(op->valuestring, "node.drain") == 0) {
        reply(ids, NULL, NULL);
        node_drain();
        return;
    }
    if (strncmp(op->valuestring, "room.", 5) == 0) {
        const cJSON *room = cJSON_GetObjectItemCaseSensitive(msg, "room");
        tad_room_t *r;
        if (!cJSON_IsString(room)) {
            reply(ids, "bad_request", "room missing");
            return;
        }
        if ((r = room_find(room->valuestring)) == NULL) {
            reply(ids, "no_such_room", room->valuestring);
            return;
        }
        if (strcmp(op->valuestring, "room.play") == 0)
            cmd_room_play(ids, r, data);
        else if (strcmp(op->valuestring, "room.close") == 0)
            cmd_room_close(ids, r, data);
        else if (strcmp(op->valuestring, "room.invite") == 0)
            cmd_room_invite(ids, r, data);
        else
            reply(ids, "unknown_op", op->valuestring);
        return;
    }
    if (strncmp(op->valuestring, "recording.", 10) == 0) {
        const cJSON *rec = cJSON_GetObjectItemCaseSensitive(msg, "recording");
        if (!cJSON_IsString(rec)) {
            reply(ids, "bad_request", "recording missing");
            return;
        }
        if (strcmp(op->valuestring, "recording.start") == 0)
            cmd_recording_start(ids, rec->valuestring, data);
        else if (strcmp(op->valuestring, "recording.stop") == 0) {
            if (rec_stop(rec->valuestring))
                reply(ids, NULL, NULL);
            else
                reply(ids, "invalid_state", "no such recording running");
        } else
            reply(ids, "unknown_op", op->valuestring);
        return;
    }
    for (unsigned i = 0; i < PJ_ARRAY_SIZE(call_ops); i++) {
        if (strcmp(op->valuestring, call_ops[i].op) != 0)
            continue;
        if (!cJSON_IsString(call)) {
            reply(ids, "bad_request", "call missing");
            return;
        }
        c.rc = rcall_find(call->valuestring);
        if (c.rc == NULL) {
            reply(ids, "no_such_call", call->valuestring);
            return;
        }
        if (c.rc->observed && call_ops[i].fn != cmd_hangup &&
            call_ops[i].fn != cmd_mute) {
            reply(ids, "invalid_state", "the node's scenario drives this "
                  "call: only call.hangup and call.mute");
            return;
        }
        call_ops[i].fn(&c);
        return;
    }
    reply(ids, "unknown_op", op->valuestring);
}

static int hello_call(tad_session_t *s, void *arg)
{
    rcall_t *rc = rcall_of(s);
    cJSON *c;

    if (rc == NULL)
        return 0;
    c = cJSON_CreateObject();
    cJSON_AddStringToObject(c, "call", rc->uuid);
    cJSON_AddStringToObject(c, "account", rc->account);
    cJSON_AddStringToObject(c, "driver", rc->observed ? "node" : "control_plane");
    cJSON_AddStringToObject(c, "state", s->leg[TAD_LEG_A].answered_ms ? "active"
                            : rc->decided ? "early" : "incoming");
    add_call(c, rc);
    if (rc->remote[0])
        cJSON_AddStringToObject(c, "remote", rc->remote);
    if (s->outgoing) {
        cJSON_AddStringToObject(c, "uri", s->leg[TAD_LEG_A].uri);
        cJSON_AddStringToObject(c, "invited_to", rc->last_room);
    }
    cJSON_AddNumberToObject(c, "created_at", (double)s->created_ms);
    if (s->leg[TAD_LEG_A].answered_ms)
        cJSON_AddNumberToObject(c, "answered_at",
                                (double)s->leg[TAD_LEG_A].answered_ms);
    if (rc->room[0]) {
        cJSON_AddStringToObject(c, "room", rc->room);
        cJSON_AddStringToObject(c, "role", room_role_name(s->member.role));
        cJSON_AddBoolToObject(c, "muted", s->member.muted);
        if (room_waiting(s))
            cJSON_AddTrueToObject(c, "waiting");
    }
    if (rc->block[0]) {
        cJSON_AddStringToObject(c, "block", rc->block);
        cJSON_AddStringToObject(c, "block_type", rc->block_type);
    }
    cJSON_AddItemToArray((cJSON *)arg, c);
    return 0;
}

static int undecided_fallback(tad_session_t *s, void *arg)
{
    rcall_t *rc = rcall_of(s);

    PJ_UNUSED_ARG(arg);
    if (rc && !rc->decided)
        fallback(rc, "control plane disconnected", NULL);
    return 0;
}

static void send_hello(void)
{
    cJSON *m = cJSON_CreateObject(), *d, *cap, *calls;

    cJSON_AddStringToObject(m, "kind", "hello");
    d = cJSON_AddObjectToObject(m, "data");
    cJSON_AddNumberToObject(d, "proto", PROTO);
    cJSON_AddStringToObject(d, "node_id", node.node_id);
    cJSON_AddStringToObject(d, "token", node.token);
    cJSON_AddStringToObject(d, "version", tad_version);
    cJSON_AddStringToObject(d, "files",
                            settings()->files_remote ? "remote" : "shared");
    cap = cJSON_AddObjectToObject(d, "capacity");
    cJSON_AddNumberToObject(cap, "max_calls", node_call_limit());
    calls = cJSON_AddArrayToObject(d, "calls");
    session_foreach(&hello_call, calls);
    /* hello goes out before welcome: send directly */
    char *text = cJSON_PrintUnformatted(m);
    cJSON_Delete(m);
    if (text) {
        ws_send_text(node.ws, text, strlen(text));
        free(text);
    }
}

static void on_welcome(cJSON *msg)
{
    const cJSON *d = cJSON_GetObjectItemCaseSensitive(msg, "data");
    const cJSON *hb = cJSON_GetObjectItemCaseSensitive(d, "heartbeat_s");
    const cJSON *proto = cJSON_GetObjectItemCaseSensitive(d, "proto");

    if (cJSON_IsNumber(proto) && proto->valueint != PROTO)
        PJ_LOG(2, (THIS_FILE, "control plane speaks protocol %d, we %d",
                   proto->valueint, PROTO));
    if (cJSON_IsNumber(hb) && hb->valueint > 0)
        ws_set_ping(node.ws, (unsigned)hb->valueint);
    node.heartbeat_s = cJSON_IsNumber(hb) && hb->valueint > 0
                       ? (unsigned)hb->valueint : 10;
    node.welcomed = PJ_TRUE;
    PJ_LOG(3, (THIS_FILE, "control plane ready"));
    backlog_flush();
    send_registrations();
    heartbeat_start();
    files_online(PJ_TRUE);
}

/* Deferred work items from the WebSocket thread. */
enum { DEF_OPEN, DEF_MESSAGE, DEF_CLOSED, DEF_SOUNDS };
typedef struct { int what; cJSON *msg; } deferred_t;

static void run_deferred(void *arg)
{
    deferred_t *d = (deferred_t *)arg;

    if (node.ws == NULL) {              /* stopping */
        cJSON_Delete(d->msg);
        free(d);
        return;
    }
    switch (d->what) {
    case DEF_OPEN:
        node.welcomed = PJ_FALSE;
        send_hello();
        break;
    case DEF_CLOSED:
        if (node.welcomed)
            PJ_LOG(3, (THIS_FILE, "control plane disconnected"));
        files_online(PJ_FALSE);
        node.welcomed = PJ_FALSE;
        heartbeat_stop();
        /* calls waiting for a decision cannot get one now */
        session_foreach(&undecided_fallback, NULL);
        break;
    case DEF_SOUNDS: {                  /* node.sounds (files.h) */
        cJSON *data, *m = event_new("node.sounds", NULL, NULL, &data);
        cJSON_ReplaceItemInObjectCaseSensitive(m, "data", d->msg);
        d->msg = NULL;
        send_event(m, PJ_FALSE);
        break;
    }
    case DEF_MESSAGE: {
        const cJSON *kind = cJSON_GetObjectItemCaseSensitive(d->msg, "kind");
        if (!cJSON_IsString(kind))
            break;
        if (strcmp(kind->valuestring, "welcome") == 0)
            on_welcome(d->msg);
        else if (strcmp(kind->valuestring, "cmd") == 0)
            on_cmd(d->msg);
        else
            PJ_LOG(4, (THIS_FILE, "ignored message kind %s", kind->valuestring));
        break;
    }
    }
    cJSON_Delete(d->msg);
    free(d);
}

static void defer(int what, cJSON *msg)
{
    deferred_t *d = malloc(sizeof(*d));

    if (d == NULL) {
        cJSON_Delete(msg);
        return;
    }
    d->what = what;
    d->msg = msg;
    if (pjsua_schedule_timer2(&run_deferred, d, 0) != PJ_SUCCESS) {
        cJSON_Delete(msg);
        free(d);
    }
}

/* ---- WebSocket callbacks (WebSocket thread) -------------------------------- */

static void sounds_loaded(cJSON *data)     /* thread of files.c */
{
    defer(DEF_SOUNDS, data);
}

static void ws_open(ws_client_t *ws, void *user)
{
    defer(DEF_OPEN, NULL);
}

static void ws_message(ws_client_t *ws, const char *text, size_t len, void *user)
{
    cJSON *msg = cJSON_ParseWithLength(text, len);

    if (msg == NULL || !cJSON_IsObject(msg)) {
        PJ_LOG(2, (THIS_FILE, "malformed message from the control plane"));
        cJSON_Delete(msg);
        return;
    }
    defer(DEF_MESSAGE, msg);
}

static pj_bool_t ws_closed(ws_client_t *ws, int code, void *user)
{
    defer(DEF_CLOSED, NULL);
    switch (code) {
    case WS_CLOSE_BAD_AUTH:
        PJ_LOG(1, (THIS_FILE, "control plane refused node id or token"));
        return PJ_FALSE;
    case 4002:
        PJ_LOG(1, (THIS_FILE, "control plane does not support protocol %d", PROTO));
        return PJ_FALSE;
    case 4003:
        PJ_LOG(1, (THIS_FILE, "another node with id %s took over", node.node_id));
        return PJ_FALSE;
    default:
        return PJ_TRUE;
    }
}

/* ---- lifecycle -------------------------------------------------------------- */

pj_bool_t remote_ready(void)
{
    return node.ws != NULL && node.welcomed && ws_is_open(node.ws);
}

int remote_start(void)
{
    const tad_settings_t *s = settings();
    const char *url = s->control_url;
    const char *id = s->node_id;
    const char *token = s->node_token;
    ws_config_t cfg = { url, SUBPROTOCOL, 10, token, s->control_ca };
    ws_callbacks_t cb = { ws_open, ws_message, ws_closed };

    static const tad_room_observer_t room_obs = {
        &on_room_play_done, &on_room_closed
    };

    accounts_set_listener(&on_registration);
    room_set_observer(&room_obs);
    tad_set_recording_observer(&on_recording);
    if (url == NULL || url[0] == '\0')
        return 0;
    if (files_start(&sounds_loaded) != 0)
        return -1;
    pj_ansi_strxcpy(node.node_id, id && id[0] ? id : "node", sizeof(node.node_id));
    pj_ansi_strxcpy(node.token, token ? token : "", sizeof(node.token));
    if (ws_start(pjsua_get_pool_factory(), &cfg, &cb, NULL, &node.ws)
        != PJ_SUCCESS) {
        node.ws = NULL;
        return -1;
    }
    PJ_LOG(3, (THIS_FILE, "control plane: %s (node %s)", url, node.node_id));
    return 0;
}

void remote_stop(void)
{
    ws_client_t *ws = node.ws;

    files_stop();
    if (ws == NULL)
        return;
    node.ws = NULL;
    node.welcomed = PJ_FALSE;
    heartbeat_stop();
    ws_stop(ws);
    for (unsigned i = 0; i < node.backlog_cnt; i++)
        free(node.backlog[i]);
    free(node.backlog);
    node.backlog = NULL;
    node.backlog_cnt = 0;
    for (unsigned i = 0; i < node.dial_allow_cnt; i++)
        regfree(&node.dial_allow[i]);
    node.dial_allow_cnt = 0;
}
