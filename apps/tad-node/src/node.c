/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/* The node: pjsua, transports, callbacks, call limit, drain, stop.
 * See node.h. */
#include <signal.h>
#include <stdio.h>
#include <string.h>
#include <strings.h>

#include <pjsua-lib/pjsua.h>

#include "accounts.h"
#include "log.h"
#include "session.h"
#include "room.h"
#include "engine.h"
#include "media.h"
#include "node.h"
#include "remote.h"
#include "settings.h"

#define THIS_FILE "node.c"

/* how long node_stop() waits for calls to end after BYE */
#define STOP_CALLS_WAIT_MS 1500

static volatile sig_atomic_t stop_requested;

static struct {
    pj_pool_t          *pool;
    pjsua_transport_id  udp, tcp;
    pjsua_acc_id        fallback_acc;
    unsigned            start_limit, limit;
    pj_bool_t           draining, drained;
    pj_bool_t           started;
} node = {
    .udp = PJSUA_INVALID_ID,
    .tcp = PJSUA_INVALID_ID,
    .fallback_acc = PJSUA_INVALID_ID,
};

/* ---- calls, limit, drain ------------------------------------------------- */

unsigned node_call_count(void)
{
    return session_count();
}

unsigned node_call_limit(void)
{
    return node.limit;
}

void node_limit_calls(unsigned max)
{
    unsigned n = max < node.start_limit ? max : node.start_limit;

    if (n != node.limit)
        PJ_LOG(3, (THIS_FILE, "call limit %u (started with %u)", n,
                   node.start_limit));
    node.limit = n;
}

pj_bool_t node_draining(void)
{
    return node.draining;
}

static void check_drained(void)
{
    if (node.draining && !node.drained && node_call_count() == 0) {
        node.drained = PJ_TRUE;
        PJ_LOG(3, (THIS_FILE, "drained: no calls left"));
        remote_drained();
    }
}

void node_drain(void)
{
    if (!node.draining)
        PJ_LOG(3, (THIS_FILE, "draining: new calls are refused, %u in progress",
                   node_call_count()));
    node.draining = PJ_TRUE;
    check_drained();
}

/* ---- codecs ------------------------------------------------------------- */

static void codecs_all_off(void)
{
    pjsua_codec_info info[64];
    unsigned n = PJ_ARRAY_SIZE(info);

    if (pjsua_enum_codecs(info, &n) != PJ_SUCCESS)
        return;
    for (unsigned i = 0; i < n; i++)
        pjsua_codec_set_priority(&info[i].codec_id, 0);
}

static void codecs_from_settings(const tad_settings_t *s)
{
    codecs_all_off();
    for (unsigned i = 0; i < TAD_CODEC_COUNT; i++) {
        pj_str_t name = pj_str((char *)tad_codec_names[i]);
        if (s->codec_prio[i] > 0)
            pjsua_codec_set_priority(&name, (pj_uint8_t)s->codec_prio[i]);
    }
}

int node_set_codecs(const char *const *names, unsigned count,
                    pj_bool_t apply, char *err, size_t errlen)
{
    pjsua_codec_info info[64];
    unsigned n = PJ_ARRAY_SIZE(info), known = 0;
    pj_uint8_t prio[64];

    if (names == NULL) {
        if (apply)
            codecs_from_settings(settings());
        return 0;
    }
    if (pjsua_enum_codecs(info, &n) != PJ_SUCCESS) {
        pj_ansi_snprintf(err, errlen, "codecs: cannot list the codecs");
        return -1;
    }
    memset(prio, 0, sizeof(prio));
    for (unsigned k = 0; k < count; k++) {
        size_t len = strlen(names[k]);
        pj_bool_t found = PJ_FALSE;

        for (unsigned i = 0; i < n; i++) {
            const pj_str_t *id = &info[i].codec_id;
            if ((size_t)id->slen >= len &&
                strncasecmp(id->ptr, names[k], len) == 0 &&
                ((size_t)id->slen == len || id->ptr[len] == '/') &&
                prio[i] == 0) {
                prio[i] = (pj_uint8_t)(PJMEDIA_CODEC_PRIO_HIGHEST - known);
                known++;
                found = PJ_TRUE;
                break;
            }
        }
        if (!found && apply)
            PJ_LOG(2, (THIS_FILE, "codec %s is not available, skipped", names[k]));
    }
    if (known == 0) {
        pj_ansi_snprintf(err, errlen, "codecs: none of them is available");
        return -1;
    }
    if (!apply)
        return 0;
    for (unsigned i = 0; i < n; i++)
        pjsua_codec_set_priority(&info[i].codec_id, prio[i]);
    return 0;
}

/* ---- pjsua callbacks ---------------------------------------------------- */

static void refuse(pjsua_call_id call_id, unsigned code, const char *why)
{
    pj_str_t reason = pj_str((char *)why);

    PJ_LOG(3, (THIS_FILE, "incoming call %d refused: %u %s", call_id, code, why));
    pjsua_call_hangup(call_id, code, &reason, NULL);
}

/* What the INVITE says about who is called, before any routing decision, so
 * that a call refused with 404 can be explained. */
static void log_invite(pjsua_call_id call_id, pjsip_rx_data *rdata)
{
    const pjsip_msg *msg = rdata->msg_info.msg;
    char ruri[256], from[256], to[256];
    int n;

    n = pjsip_uri_print(PJSIP_URI_IN_REQ_URI, msg->line.req.uri, ruri,
                        sizeof(ruri) - 1);
    ruri[n > 0 ? n : 0] = '\0';
    from[0] = to[0] = '\0';
    if (rdata->msg_info.from) {
        n = pjsip_uri_print(PJSIP_URI_IN_FROMTO_HDR, rdata->msg_info.from->uri,
                            from, sizeof(from) - 1);
        from[n > 0 ? n : 0] = '\0';
    }
    if (rdata->msg_info.to) {
        n = pjsip_uri_print(PJSIP_URI_IN_FROMTO_HDR, rdata->msg_info.to->uri,
                            to, sizeof(to) - 1);
        to[n > 0 ? n : 0] = '\0';
    }
    PJ_LOG(3, (THIS_FILE, "INVITE (call %d) request-uri=%s from=%s to=%s",
               call_id, ruri, from, to));
    if (pj_log_get_level() >= 4) {
        char all[3000];
        pj_ssize_t k = pjsip_msg_print(msg, all, sizeof(all) - 1);

        PJ_LOG(4, (THIS_FILE, "call %d invite:\n%.*s", call_id,
                   (int)(k > 0 ? k : 0), all));
    }
}

/* The user part of a SIP URI, "" for anything else (tel:, none) */
static void user_of(const pjsip_uri *uri, char *out, size_t size)
{
    out[0] = '\0';
    if (uri == NULL)
        return;
    uri = pjsip_uri_get_uri((pjsip_uri *)uri);
    if (PJSIP_URI_SCHEME_IS_SIP(uri) || PJSIP_URI_SCHEME_IS_SIPS(uri)) {
        const pjsip_sip_uri *sip = (const pjsip_sip_uri *)uri;
        size_t n = (size_t)sip->user.slen;

        if (n >= size)
            n = size - 1;
        memcpy(out, sip->user.ptr, n);
        out[n] = '\0';
    }
}

/* The line an INVITE is for (SPEC 3.1): by the Request-URI, else by To */
static tad_account_t *route_invite(const pjsip_rx_data *rdata, tad_route_t *r)
{
    char ruri[TAD_NUM_MAX * 4], to[TAD_NUM_MAX * 4], from[TAD_NUM_MAX * 4];
    tad_account_t *acc;

    user_of(rdata->msg_info.msg->line.req.uri, ruri, sizeof(ruri));
    user_of(rdata->msg_info.to ? rdata->msg_info.to->uri : NULL, to, sizeof(to));
    acc = accounts_route(ruri, to, r);
    if (acc) {
        user_of(rdata->msg_info.from ? rdata->msg_info.from->uri : NULL,
                from, sizeof(from));
        account_number(acc, from, r->caller);
    }
    return acc;
}

/* pjsua picks the account of an INVITE by its own scores (transport,
 * domain, the users of To and the Request-URI); the account of the line
 * the call is for answers it instead. */
static void on_acc_find_for_incoming(const pjsip_rx_data *rdata,
                                     pjsua_acc_id *acc_id)
{
    tad_route_t r;
    tad_account_t *acc;

    if (rdata->msg_info.msg->line.req.method.id != PJSIP_INVITE_METHOD)
        return;
    acc = route_invite(rdata, &r);
    if (acc && acc->pj_id != PJSUA_INVALID_ID)
        *acc_id = acc->pj_id;
}

/* pjsua ties the dialog of a call to the transport of its account. A call
 * that came over TCP to an account that uses UDP would then get nothing the
 * node sends into it, the BYE included. Tie it to the caller's connection
 * instead: the address in a Contact is often one nobody can connect to (NAT,
 * or the port of that very connection). When the connection is closed, pjsip
 * goes by the Contact (patches/pjsip-closed-connection.patch). */
static void follow_the_caller(pjsip_rx_data *rdata)
{
    pjsip_dialog *dlg = pjsip_rdata_get_dlg(rdata);
    pjsip_transport *tp = rdata->tp_info.transport;
    pjsip_tpselector sel;

    if (dlg == NULL || (tp->flag & PJSIP_TRANSPORT_DATAGRAM))
        return;
    pj_bzero(&sel, sizeof(sel));
    sel.type = PJSIP_TPSELECTOR_TRANSPORT;
    sel.u.transport = tp;
    pjsip_dlg_set_transport(dlg, &sel);
}

static void on_incoming_call(pjsua_acc_id acc_id, pjsua_call_id call_id,
                             pjsip_rx_data *rdata)
{
    pjsip_uri *uri = rdata->msg_info.msg->line.req.uri;
    tad_route_t route;
    tad_account_t *acc;
    tad_session_t *ss;
    const char *why = NULL;
    tad_event_t ev = { .type = TAD_EV_INCOMING, .rdata = rdata };

    PJ_UNUSED_ARG(acc_id);
    log_invite(call_id, rdata);
    follow_the_caller(rdata);
    if (node.draining) {
        refuse(call_id, PJSIP_SC_SERVICE_UNAVAILABLE, "Draining");
        return;
    }
    if (!PJSIP_URI_SCHEME_IS_SIP(uri) && !PJSIP_URI_SCHEME_IS_SIPS(uri)) {
        refuse(call_id, PJSIP_SC_UNSUPPORTED_URI_SCHEME, "Unsupported URI Scheme");
        return;
    }
    acc = route_invite(rdata, &route);
    if (acc == NULL) {
        refuse(call_id, PJSIP_SC_NOT_FOUND, "Not Found");
        return;
    }
    if (!account_allows(acc, &rdata->pkt_info.src_addr)) {
        PJ_LOG(2, (THIS_FILE, "call %d for %s came from %s, which its "
                   "allow_from does not list", call_id, acc->id,
                   rdata->pkt_info.src_name));
        refuse(call_id, PJSIP_SC_FORBIDDEN, "Forbidden");
        return;
    }
    if (node_call_count() >= node.limit) {
        refuse(call_id, PJSIP_SC_BUSY_HERE, "Too Many Calls");
        return;
    }
    ss = session_open(acc, &route, call_id, &why);
    if (ss == NULL) {
        refuse(call_id, PJSIP_SC_BUSY_HERE, why);
        return;
    }
    PJ_LOG(3, (THIS_FILE, "incoming call %d for %s%s%s%s%s: %s (%s)", call_id,
               acc->id, route.line[0] ? ", line " : "", route.line,
               route.called[0] ? ", number " : "", route.called, ss->uuid,
               ss->ctl->name));
    tad_emit(ss, &ev);
}

static void on_call_state(pjsua_call_id call_id, pjsip_event *e)
{
    session_on_call_state(call_id, e);
    check_drained();                    /* the last session may be gone */
}

static void on_call_media_state(pjsua_call_id call_id)
{
    session_on_media_state(call_id);
}

/* A signalled digit of an A leg, if its account takes the method. */
static void take_digit(tad_session_t *ss, int digit, unsigned method)
{
    if (ss->account == NULL)
        return;
    if ((account_dtmf(ss->account) & method) == 0) {
        PJ_LOG(4, (THIS_FILE, "%s: digit %c by a method %s does not take",
                   ss->uuid, (char)digit, ss->account->id));
        return;
    }
    session_on_digit(ss, digit, method);
}

/* arg: the call and the digit. The call is checked: pjsua gives a call it
 * makes for a REFER the user data, our serial, of the one that asked. */
static void rtp_digit(tad_session_t *ss, long arg)
{
    if (ss->leg[TAD_LEG_A].id == (pjsua_call_id)(arg >> 8))
        take_digit(ss, (int)(arg & 0xff), TAD_DTMF_RFC4733);
}

/* RFC 4733 digits come on the media thread, while pjsua's may be ending
 * the call and freeing the session: only the serial is touched here. */
static void on_dtmf_digit2(pjsua_call_id call_id, const pjsua_dtmf_info *info)
{
    tad_leg_t leg;
    tad_session_t *ss;

    if (info->method == PJSUA_DTMF_METHOD_RFC2833) {
        unsigned serial = session_serial_of_call(call_id);

        if (serial)                     /* 0: a B leg, not reported */
            session_defer(serial, &rtp_digit,
                          (long)call_id << 8 | (info->digit & 0xff));
    } else if (info->method == PJSUA_DTMF_METHOD_SIP_INFO) {
        ss = session_of_call(call_id, &leg);
        if (ss && leg == TAD_LEG_A)
            take_digit(ss, (int)info->digit, TAD_DTMF_INFO);
    }
}

/* REFER progress: once the far end reports success, the transferred leg
 * is done (SPEC S15). */
static void on_call_transfer_status(pjsua_call_id call_id, int st_code,
                                    const pj_str_t *st_text, pj_bool_t final,
                                    pj_bool_t *p_cont)
{
    tad_leg_t leg;
    tad_session_t *ss = session_of_call(call_id, &leg);

    PJ_LOG(4, (THIS_FILE, "call %d: transfer status %d %.*s%s", call_id,
               st_code, (int)st_text->slen, st_text->ptr, final ? " (final)" : ""));
    if (st_code / 100 != 2)
        return;
    *p_cont = PJ_FALSE;
    if (ss && leg == TAD_LEG_A) {
        session_on_transfer_done(ss);
    } else if (pjsua_call_is_active(call_id)) {
        pjsua_call_hangup(call_id, 0, NULL, NULL);
    }
}

static void on_reg_state2(pjsua_acc_id acc_id, pjsua_reg_info *info)
{
    accounts_on_reg_state(acc_id, info);
}

/* ---- start and stop ----------------------------------------------------- */

static void on_signal(int sig)
{
    PJ_UNUSED_ARG(sig);
    stop_requested = 1;
}

/* Answer a UDP request to where it came from, also when its Via has no
 * "rport": the port in the Via is then used otherwise (RFC 3261, 18.2.2), and
 * nobody is there when a NAT or Docker's port mapping changed the source.
 * Some home routers send no rport. */
static pj_bool_t reply_to_source(pjsip_rx_data *rdata)
{
    pjsip_via_hdr *via = rdata->msg_info.via;

    if (!PJSIP_TRANSPORT_IS_RELIABLE(rdata->tp_info.transport) &&
        via->rport_param < 0 && via->sent_by.port != rdata->pkt_info.src_port)
        via->rport_param = rdata->pkt_info.src_port;
    return PJ_FALSE;                    /* the other modules handle it */
}

static pjsip_module reply_to_source_module = {
    .name = { "mod-tad-reply", 13 },
    .id = -1,
    .priority = PJSIP_MOD_PRIORITY_TSX_LAYER - 1,
    .on_rx_request = &reply_to_source,
};

static int add_transport(pjsip_transport_type_e type, const tad_settings_t *s,
                         pjsua_transport_id *id)
{
    pjsua_transport_config tc;
    pj_status_t st;

    pjsua_transport_config_default(&tc);
    tc.port = s->sip_port;
    if (s->bind_addr[0] && strcmp(s->bind_addr, "0.0.0.0") != 0)
        tc.bound_addr = pj_str((char *)s->bind_addr);
    if (s->public_addr[0])
        tc.public_addr = pj_str((char *)s->public_addr);
    st = pjsua_transport_create(type, &tc, id);
    if (st != PJ_SUCCESS) {
        pjsua_perror(THIS_FILE, type == PJSIP_TRANSPORT_TCP
                     ? "cannot open the SIP TCP port"
                     : "cannot open the SIP UDP port", st);
        return -1;
    }
    return 0;
}

/* Settings every pjsua account gets: RTP ports and addresses. */
static void account_base(const tad_settings_t *s, pjsua_acc_config *cfg)
{
    pjsua_acc_config_default(cfg);
    cfg->rtp_cfg.port = s->rtp_min;
    /* RTP may use up to rtp_max - 1, its RTCP rtp_max */
    cfg->rtp_cfg.port_range = s->rtp_max ? s->rtp_max - s->rtp_min - 1 : 0;
    if (s->bind_addr[0] && strcmp(s->bind_addr, "0.0.0.0") != 0)
        cfg->rtp_cfg.bound_addr = pj_str((char *)s->bind_addr);
    if (s->public_addr[0])
        cfg->rtp_cfg.public_addr = pj_str((char *)s->public_addr);
}

/* pjsua needs an account for every incoming INVITE; the node routes by
 * itself, so this one only catches what no account matches (then 404). */
static int add_fallback_account(const pjsua_acc_config *base)
{
    pjsua_acc_config cfg;
    pjsua_transport_id tp = node.udp != PJSUA_INVALID_ID ? node.udp : node.tcp;

    if (pjsua_acc_add_local(tp, PJ_TRUE, &node.fallback_acc) != PJ_SUCCESS)
        return -1;
    pjsua_acc_get_config(node.fallback_acc, node.pool, &cfg);
    cfg.rtp_cfg = base->rtp_cfg;
    return pjsua_acc_modify(node.fallback_acc, &cfg) == PJ_SUCCESS ? 0 : -1;
}

int node_start(const tad_settings_t *in)
{
    const tad_settings_t *s;
    pjsua_config ua;
    pjsua_logging_config log;
    pjsua_media_config media;
    pjsua_acc_config base;
    char err[512];
    static char user_agent[64];

    settings_set_current(in);
    s = settings();
    node.start_limit = node.limit = s->max_calls;

    if (pjsua_create() != PJ_SUCCESS) {
        fprintf(stderr, "cannot create pjsua\n");
        return -1;
    }
    node.pool = pjsua_pool_create("node", 4096, 4096);

    pjsua_config_default(&ua);
    pj_ansi_snprintf(user_agent, sizeof(user_agent), "%s/%s", TAD_NAME,
                     tad_version);
    ua.user_agent = pj_str(user_agent);
    ua.max_calls = TAD_BUILD_MAX_CALLS;
    ua.thread_cnt = s->sip_threads;
    ua.cb.on_incoming_call = &on_incoming_call;
    ua.cb.on_acc_find_for_incoming = &on_acc_find_for_incoming;
    ua.cb.on_call_state = &on_call_state;
    ua.cb.on_call_media_state = &on_call_media_state;
    ua.cb.on_dtmf_digit2 = &on_dtmf_digit2;
    ua.cb.on_call_transfer_status = &on_call_transfer_status;
    ua.cb.on_reg_state2 = &on_reg_state2;

    pjsua_logging_config_default(&log);
    log.level = (unsigned)s->log_level;
    log.console_level = (unsigned)s->log_level;
    log.cb = tad_log_writer();
    if (log.cb)
        log.decor = PJ_LOG_HAS_SENDER;

    pjsua_media_config_default(&media);
    media.no_vad = !s->vad;
    media.ec_tail_len = 0;

    if (pjsua_init(&ua, &log, &media) != PJ_SUCCESS) {
        PJ_LOG(1, (THIS_FILE, "cannot initialise pjsua"));
        return -1;
    }
    if (pjsip_endpt_register_module(pjsua_get_pjsip_endpt(),
                                    &reply_to_source_module) != PJ_SUCCESS) {
        PJ_LOG(1, (THIS_FILE, "cannot set up SIP replies"));
        return -1;
    }
    pjsip_tsx_set_timers(s->t1, s->t2, s->t4, 64 * s->t1);

    if (((s->transports & TAD_TP_UDP) &&
         add_transport(PJSIP_TRANSPORT_UDP, s, &node.udp) != 0) ||
        ((s->transports & TAD_TP_TCP) &&
         add_transport(PJSIP_TRANSPORT_TCP, s, &node.tcp) != 0))
        return -1;

    if (pjsua_start() != PJ_SUCCESS) {
        PJ_LOG(1, (THIS_FILE, "cannot start pjsua"));
        return -1;
    }
    node.started = PJ_TRUE;
    pjsua_set_null_snd_dev();
    codecs_from_settings(s);

    if (session_module_init(s->max_calls) != 0) {
        PJ_LOG(1, (THIS_FILE, "cannot set up sessions"));
        return -1;
    }
    if (room_module_init() != 0) {
        PJ_LOG(1, (THIS_FILE, "cannot set up rooms"));
        return -1;
    }

    account_base(s, &base);
    if (add_fallback_account(&base) != 0) {
        PJ_LOG(1, (THIS_FILE, "cannot add the local account"));
        return -1;
    }
    if (accounts_init(s, &base.rtp_cfg, node.udp, node.tcp, err,
                      sizeof(err)) != 0) {
        PJ_LOG(1, (THIS_FILE, "%s", err));
        return -1;
    }
    if (remote_start() != 0) {
        PJ_LOG(1, (THIS_FILE, "cannot start the control plane connection"));
        return -1;
    }

    char rtp[32];
    if (s->rtp_max)
        pj_ansi_snprintf(rtp, sizeof(rtp), "%u-%u", s->rtp_min, s->rtp_max);
    else
        pj_ansi_snprintf(rtp, sizeof(rtp), "%u-", s->rtp_min);
    PJ_LOG(3, (THIS_FILE, "%s %s ready: SIP %s port %u, RTP %s, %u calls, "
               "%u account(s) from the file%s%s", TAD_NAME, tad_version,
               s->transports == (TAD_TP_UDP | TAD_TP_TCP) ? "udp+tcp" :
               (s->transports & TAD_TP_TCP) ? "tcp" : "udp", s->sip_port, rtp,
               s->max_calls, s->acc_count,
               s->control_url[0] ? ", control plane " : "", s->control_url));
    if (s->public_addr[0])
        PJ_LOG(3, (THIS_FILE, "public address %s", s->public_addr));
    return 0;
}

void node_run(void)
{
    struct sigaction sa;

    memset(&sa, 0, sizeof(sa));
    sa.sa_handler = &on_signal;
    sigemptyset(&sa.sa_mask);
    sigaction(SIGINT, &sa, NULL);
    sigaction(SIGTERM, &sa, NULL);
    signal(SIGPIPE, SIG_IGN);

    while (!stop_requested) {
        if (settings()->sip_threads == 0)
            pjsua_handle_events(20);
        else
            pj_thread_sleep(50);
    }
    PJ_LOG(3, (THIS_FILE, "signal received, stopping"));
}

static void wait_ms(unsigned ms)
{
    if (settings()->sip_threads == 0)
        pjsua_handle_events(ms);
    else
        pj_thread_sleep(ms);
}

void node_stop(void)
{
    pj_time_val start, now;

    if (node.started) {
        unsigned n = node_call_count();

        node.draining = PJ_TRUE;        /* nothing new from here on */
        node.drained = PJ_TRUE;         /* and no node.drained */
        if (n)
            PJ_LOG(3, (THIS_FILE, "ending %u call(s)", n));
        pjsua_call_hangup_all();
        pj_gettimeofday(&start);
        for (;;) {
            pj_gettimeofday(&now);
            PJ_TIME_VAL_SUB(now, start);
            if (pjsua_call_get_count() == 0 ||
                PJ_TIME_VAL_MSEC(now) >= STOP_CALLS_WAIT_MS)
                break;
            wait_ms(20);
        }
        accounts_shutdown();
        /* messages callers were leaving */
        for (int i = 0; i < 50 && tad_recordings_finishing(); i++)
            wait_ms(20);
    }
    remote_stop();
    pjsua_destroy();
    session_module_shutdown();
    node.started = PJ_FALSE;
}
