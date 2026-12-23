/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/* Account registry and registrations. See accounts.h. */
#include <stdlib.h>
#include <string.h>
#include <strings.h>

#include <pjsua-lib/pjsua.h>

#include "accounts.h"
#include "route.h"

#define THIS_FILE "accounts.c"

/* pjsua waits this long for each unregistration at shutdown */
#define UNREG_WAIT_MS 1500

static struct {
    tad_account_t       *list;
    pjsua_transport_config rtp;
    pjsua_transport_id  udp, tcp;
    unsigned            remote_dtmf;
    unsigned            retry_first, retry_next;
    tad_reg_listener_t   listener;
} reg = {
    .udp = PJSUA_INVALID_ID,
    .tcp = PJSUA_INVALID_ID,
    .remote_dtmf = TAD_DTMF_RFC4733 | TAD_DTMF_INFO,
    .retry_first = 10,
    .retry_next = 60,
};

/* ---- helpers ------------------------------------------------------------ */

static void set_text(char *dst, size_t size, const char *src)
{
    pj_ansi_strxcpy(dst, src ? src : "", size);
}

const char *account_reg_name(const tad_account_t *acc)
{
    switch (acc->reg_state) {
    case TAD_REG_REGISTERED:   return "registered";
    case TAD_REG_FAILED:       return "failed";
    case TAD_REG_UNREGISTERED: return "unregistered";
    default:                  return NULL;
    }
}

unsigned account_dtmf(const tad_account_t *acc)
{
    if (acc->from_file)
        return acc->file_dtmf;
    return acc->spec.dtmf ? acc->spec.dtmf : reg.remote_dtmf;
}

void accounts_set_remote_dtmf(unsigned methods)
{
    reg.remote_dtmf = methods;
}

void accounts_set_listener(tad_reg_listener_t fn)
{
    reg.listener = fn;
}

tad_account_t *accounts_next(tad_account_t *prev)
{
    return prev ? prev->next : reg.list;
}

void account_number(const tad_account_t *acc, const char *text, char *out)
{
    route_normalize(acc->spec.country_code, text, out);
}

/* How well the number num (canonical for a) fits line k of a, and what
 * follows; k < 0: the account's user, for an account without lines. */
static unsigned line_strength(const tad_account_t *a, int k, const char *num,
                              const char **rest)
{
    unsigned best = TAD_MATCH_NONE, st;

    *rest = "";
    if (k < 0) {
        char user[TAD_NUM_MAX];

        account_number(a, a->spec.user, user);
        return route_strength_number(num, user);
    }
    for (unsigned i = 0; i < a->spec.line[k].nnum; i++) {
        st = route_strength_number(num, a->spec.line[k].numbers[i]);
        if (st > best)
            best = st;
    }
    for (unsigned i = 0; i < a->spec.line[k].npre; i++) {
        const char *r = "";

        st = route_strength_prefix(num, a->spec.line[k].prefixes[i], &r);
        if (st > best) {
            best = st;
            *rest = r;
        }
    }
    if (best == TAD_MATCH_NONE && a->spec.line[k].any) {
        best = TAD_MATCH_ANY;
        *rest = num;
    }
    return best;
}

tad_account_t *accounts_route(const char *request_user, const char *to_user,
                             tad_route_t *r)
{
    const char *cand[2] = { request_user, to_user };
    tad_account_t *found = NULL;
    unsigned best = 0;
    int found_line = -1;
    char found_ext[TAD_NUM_MAX] = "", found_num[TAD_NUM_MAX] = "";

    for (int c = 0; c < 2; c++) {
        if (cand[c] == NULL || cand[c][0] == '\0' ||
            (c == 1 && request_user && strcmp(cand[0], cand[1]) == 0))
            continue;
        for (tad_account_t *a = reg.list; a; a = a->next) {
            char num[TAD_NUM_MAX];
            unsigned n = a->spec.nlines ? a->spec.nlines : 1;

            if (a->removed)
                continue;
            account_number(a, cand[c], num);
            for (unsigned k = 0; k < n; k++) {
                const char *rest;
                int line = a->spec.nlines ? (int)k : -1;
                unsigned st = line_strength(a, line, num, &rest);

                if (st > best) {
                    best = st;
                    found = a;
                    found_line = line;
                    pj_ansi_strxcpy(found_ext, rest, sizeof(found_ext));
                    pj_ansi_strxcpy(found_num, num, sizeof(found_num));
                }
            }
        }
    }
    if (found == NULL)
        return NULL;
    memset(r, 0, sizeof(*r));
    if (found_line < 0) {
        r->remote = found->driver == TAD_DRIVER_REMOTE;
        r->scenario = found->scenario;
    } else {
        pj_ansi_strxcpy(r->line, found->spec.line[found_line].id, sizeof(r->line));
        r->remote = found->line[found_line].driver == TAD_DRIVER_REMOTE;
        r->scenario = found->line[found_line].scenario;
    }
    pj_ansi_strxcpy(r->called, found_num, sizeof(r->called));
    pj_ansi_strxcpy(r->ext, found_ext, sizeof(r->ext));
    return found;
}

typedef struct {
    int                  kind;      /* 0 number, 1 prefix, 2 catch-all */
    char                 text[TAD_NUM_MAX];
    const tad_acc_spec_t *spec;
} claim_t;

int accounts_check_lines(const tad_acc_spec_t *const *list, unsigned count,
                         char *err, size_t errlen)
{
    unsigned n = 0, cap = 0;
    claim_t *c;
    int rc = 0;

    for (unsigned i = 0; i < count; i++)
        cap += 1 + list[i]->nlines * (2 * TAD_MATCH_MAX + 1);
    c = malloc((cap + 1) * sizeof(*c));
    if (c == NULL) {
        pj_ansi_snprintf(err, errlen, "out of memory");
        return -1;
    }
    for (unsigned i = 0; i < count; i++) {
        const tad_acc_spec_t *s = list[i];

        if (s->nlines == 0) {
            c[n].kind = 0;
            route_normalize(s->country_code, s->user, c[n].text);
            c[n++].spec = s;
            continue;
        }
        for (unsigned k = 0; k < s->nlines; k++) {
            for (unsigned j = 0; j < s->line[k].nnum; j++) {
                c[n].kind = 0;
                strcpy(c[n].text, s->line[k].numbers[j]);
                c[n++].spec = s;
            }
            for (unsigned j = 0; j < s->line[k].npre; j++) {
                c[n].kind = 1;
                strcpy(c[n].text, s->line[k].prefixes[j]);
                c[n++].spec = s;
            }
            if (s->line[k].any) {
                c[n].kind = 2;
                c[n].text[0] = '\0';
                c[n++].spec = s;
            }
        }
    }
    for (unsigned i = 0; i < n && !rc; i++) {
        for (unsigned j = 0; j < i; j++) {
            if (c[i].kind != c[j].kind || strcasecmp(c[i].text, c[j].text) != 0)
                continue;
            if (c[i].kind == 2)
                pj_ansi_snprintf(err, errlen, "the catch-all is claimed by "
                                 "account %s and by account %s",
                                 c[j].spec->id, c[i].spec->id);
            else
                pj_ansi_snprintf(err, errlen, "the %s \"%s\" is claimed by "
                                 "account %s and by account %s",
                                 c[i].kind == 0 ? "number" : "prefix",
                                 c[i].text, c[j].spec->id, c[i].spec->id);
            rc = -1;
            break;
        }
    }
    free(c);
    return rc;
}

tad_account_t *accounts_find(const char *id)
{
    for (tad_account_t *a = reg.list; a; a = a->next)
        if (!a->removed && strcmp(a->id, id) == 0)
            return a;
    return NULL;
}

/* An IPv4 address in host order; 0 for another family (the node has no
 * IPv6 transport) */
static pj_uint32_t ipv4_of(const pj_sockaddr *sa)
{
    return sa->addr.sa_family == pj_AF_INET()
               ? pj_ntohl(sa->ipv4.sin_addr.s_addr) : 0;
}

pj_bool_t account_allows(const tad_account_t *acc, const pj_sockaddr *from)
{
    return sources_allow(&acc->spec.allow, ipv4_of(from), acc->reg_addr);
}

static void report(tad_account_t *a)
{
    if (reg.listener && account_reg_name(a))
        reg.listener(a);
}

/* ---- pjsua accounts ----------------------------------------------------- */

/* pjsua configuration of an account; the strings point into a. */
static void pj_config(tad_account_t *a, const char *registrar,
                      pjsua_acc_config *cfg)
{
    pjsua_acc_config_default(cfg);
    cfg->rtp_cfg = reg.rtp;
    cfg->id = pj_str(a->uri);
    cfg->user_data = a;
    cfg->reg_retry_interval = 0;            /* retries are ours, see below */
    cfg->unreg_timeout = UNREG_WAIT_MS;
    cfg->allow_contact_rewrite = PJ_FALSE;
    cfg->allow_via_rewrite = PJ_FALSE;
    /* When an answer names several codecs, pjsua would send an UPDATE or
     * re-INVITE with one of them right after it, and home routers
     * (Speedport) end the call at that. The first codec is used anyway. */
    cfg->lock_codec = 0;
    if (a->spec.tcp || reg.udp == PJSUA_INVALID_ID)
        cfg->transport_id = reg.tcp;
    else
        cfg->transport_id = reg.udp;
    if (registrar && registrar[0]) {
        cfg->reg_uri = pj_str((char *)registrar);
        cfg->register_on_acc_add = PJ_TRUE;
        if (a->spec.expires_s)
            cfg->reg_timeout = a->spec.expires_s;
    } else {
        cfg->register_on_acc_add = PJ_FALSE;
    }
    if (a->spec.auth_user[0] || a->spec.password[0]) {
        cfg->cred_count = 1;
        cfg->cred_info[0].realm = pj_str("*");
        cfg->cred_info[0].scheme = pj_str("digest");
        cfg->cred_info[0].username = pj_str(a->spec.auth_user);
        cfg->cred_info[0].data_type = PJSIP_CRED_DATA_PLAIN_PASSWD;
        cfg->cred_info[0].data = pj_str(a->spec.password);
    }
    if (a->spec.outbound_proxy[0]) {
        cfg->proxy_cnt = 1;
        cfg->proxy[0] = pj_str(a->spec.outbound_proxy);
    }
}

static int pj_add(tad_account_t *a, const char *registrar)
{
    pjsua_acc_config cfg;
    pj_status_t st;

    pj_config(a, registrar, &cfg);
    a->reg_state = registrar && registrar[0] ? TAD_REG_PENDING : TAD_REG_NONE;
    st = pjsua_acc_add(&cfg, PJ_FALSE, &a->pj_id);
    if (st != PJ_SUCCESS) {
        a->pj_id = PJSUA_INVALID_ID;
        pjsua_perror(THIS_FILE, "cannot add account", st);
        return -1;
    }
    return 0;
}

static void link_account(tad_account_t *a)
{
    tad_account_t **p = &reg.list;

    while (*p)
        p = &(*p)->next;
    a->next = NULL;
    *p = a;
}

static void destroy(tad_account_t *a)
{
    tad_account_t **p;

    for (p = &reg.list; *p; p = &(*p)->next) {
        if (*p == a) {
            *p = a->next;
            break;
        }
    }
    pjsua_cancel_timer(&a->retry_timer);
    if (a->pj_id != PJSUA_INVALID_ID && pjsua_acc_is_valid(a->pj_id))
        pjsua_acc_del(a->pj_id);
    PJ_LOG(4, (THIS_FILE, "account %s deleted", a->id));
    scenario_free(a->scenario);
    for (unsigned i = 0; i < TAD_LINES_MAX; i++)
        scenario_free(a->line[i].scenario);
    while (a->retired) {
        scenario_t *older = a->retired->older;
        scenario_free(a->retired);
        a->retired = older;
    }
    free(a);
}

static void delete_later_cb(void *data)
{
    destroy((tad_account_t *)data);
}

/* Free a removed account once nothing needs it any more. */
static void maybe_delete(tad_account_t *a)
{
    if (!a->removed || a->refs > 0 || a->unreg_pending || a->delete_queued)
        return;
    a->delete_queued = PJ_TRUE;
    /* not from inside pjsua's callbacks */
    if (pjsua_schedule_timer2(&delete_later_cb, a, 0) != PJ_SUCCESS)
        destroy(a);
}

void account_hold(tad_account_t *acc)
{
    acc->refs++;
}

void account_release(tad_account_t *acc)
{
    if (acc->refs > 0)
        acc->refs--;
    maybe_delete(acc);
}

/* ---- registration ------------------------------------------------------- */

static void on_retry(pj_timer_heap_t *th, pj_timer_entry *e)
{
    tad_account_t *a = (tad_account_t *)e->user_data;

    PJ_UNUSED_ARG(th);
    e->id = 0;
    if (a->removed || !pjsua_acc_is_valid(a->pj_id))
        return;
    PJ_LOG(3, (THIS_FILE, "account %s: registering again (attempt %u)",
               a->id, a->reg_failures + 1));
    pjsua_acc_set_registration(a->pj_id, PJ_TRUE);
}

static void schedule_retry(tad_account_t *a)
{
    pj_time_val delay = { 0, 0 };

    delay.sec = a->reg_failures <= 1 ? (long)reg.retry_first
                                     : (long)reg.retry_next;
    pjsua_cancel_timer(&a->retry_timer);
    pj_timer_entry_init(&a->retry_timer, 1, a, &on_retry);
    if (pjsua_schedule_timer(&a->retry_timer, &delay) != PJ_SUCCESS)
        a->retry_timer.id = 0;
}

void accounts_on_reg_state(pjsua_acc_id id, pjsua_reg_info *info)
{
    tad_account_t *a = (tad_account_t *)pjsua_acc_get_user_data(id);
    struct pjsip_regc_cbparam *p = info->cbparam;
    tad_reg_state_t state;
    int code;

    if (a == NULL || p == NULL)
        return;
    code = p->code > 0 ? p->code : 408;     /* transport error, timeout */

    if (p->is_unreg) {
        state = TAD_REG_UNREGISTERED;
    } else if (p->status == PJ_SUCCESS && code / 100 == 2 &&
               p->expiration > 0) {
        state = TAD_REG_REGISTERED;
        a->reg_expires = p->expiration;
        a->reg_failures = 0;
        if (p->rdata)
            a->reg_addr = ipv4_of(&p->rdata->pkt_info.src_addr);
        pjsua_cancel_timer(&a->retry_timer);
    } else if (p->status == PJ_SUCCESS && code / 100 == 2) {
        state = TAD_REG_UNREGISTERED;        /* registrar dropped us */
    } else {
        state = TAD_REG_FAILED;
    }

    if (state != a->reg_state || code != a->reg_code) {
        PJ_LOG(3, (THIS_FILE, "account %s: %s (%d)", a->id,
                   state == TAD_REG_REGISTERED ? "registered" :
                   state == TAD_REG_FAILED ? "registration failed" :
                   "unregistered", code));
        a->reg_state = state;
        a->reg_code = code;
        report(a);
    }

    if (state == TAD_REG_FAILED && !a->removed) {
        a->reg_failures++;
        schedule_retry(a);
    }
    if (p->is_unreg && a->unreg_pending) {
        a->unreg_pending = PJ_FALSE;
        maybe_delete(a);
    }
}

/* ---- file accounts ------------------------------------------------------ */

int accounts_init(const tad_settings_t *s, const pjsua_transport_config *rtp,
                  pjsua_transport_id udp, pjsua_transport_id tcp,
                  char *err, size_t errlen)
{
    reg.rtp = *rtp;
    reg.udp = udp;
    reg.tcp = tcp;
    reg.retry_first = s->reg_retry_first;
    reg.retry_next = s->reg_retry_next;

    {
        const tad_acc_spec_t *claims[TAD_FILE_ACC_MAX];

        for (unsigned i = 0; i < s->acc_count; i++)
            claims[i] = &s->acc[i].spec;
        if (accounts_check_lines(claims, s->acc_count, err, errlen) != 0)
            return -1;
    }
    for (unsigned i = 0; i < s->acc_count; i++) {
        const tad_file_acc_t *f = &s->acc[i];
        tad_account_t *a = calloc(1, sizeof(*a));
        scenario_t *sc = NULL;
        char why[256];

        if (a == NULL) {
            pj_ansi_snprintf(err, errlen, "out of memory");
            return -1;
        }
        if (f->scenario_path[0])
            sc = scenario_load(f->scenario_path, why, sizeof(why));
        else if (f->scenario_json)
            sc = scenario_from_json(f->scenario_json, why, sizeof(why));
        else
            why[0] = '\0';
        if (sc == NULL && (f->scenario_path[0] || f->scenario_json)) {
            pj_ansi_snprintf(err, errlen, "account %s: %s", f->spec.id, why);
            free(a);
            return -1;
        }
        a->spec = f->spec;
        a->spec.scenario = NULL;
        for (unsigned j = 0; j < f->spec.nlines; j++) {
            scenario_t *lsc = NULL;

            a->spec.line[j].scenario = NULL;
            if (f->line_path[j][0])
                lsc = scenario_load(f->line_path[j], why, sizeof(why));
            else if (f->line_json[j])
                lsc = scenario_from_json(f->line_json[j], why, sizeof(why));
            if (lsc == NULL && (f->line_path[j][0] || f->line_json[j])) {
                pj_ansi_snprintf(err, errlen, "account %s, line %s: %s",
                                 f->spec.id, f->spec.line[j].id, why);
                scenario_free(sc);
                free(a);
                return -1;
            }
            a->line[j].scenario = lsc;
            a->line[j].driver = f->spec.line[j].node_driven ? TAD_DRIVER_SCENARIO
                                                            : TAD_DRIVER_REMOTE;
        }
        a->lines_live = f->spec.nlines;
        set_text(a->id, sizeof(a->id), f->spec.id);
        set_text(a->user, sizeof(a->user), f->spec.user);
        pj_ansi_snprintf(a->uri, sizeof(a->uri), "sip:%s@%s", f->spec.user,
                         f->spec.domain);
        a->from_file = PJ_TRUE;
        a->driver = f->spec.node_driven ? TAD_DRIVER_SCENARIO : TAD_DRIVER_REMOTE;
        a->scenario = sc;
        a->file_dtmf = f->spec.dtmf;
        a->pj_id = PJSUA_INVALID_ID;
        link_account(a);
        /* the registrar URI is copied by pjsua */
        if (pj_add(a, f->spec.registrar) != 0) {
            pj_ansi_snprintf(err, errlen, "account %s: rejected by pjsua",
                             f->spec.id);
            return -1;
        }
        PJ_LOG(3, (THIS_FILE, "account %s (%s, %s)", a->uri,
                   f->scenario_path[0] ? f->scenario_path :
                   f->scenario_json ? "inline scenario" : "no scenario",
                   a->driver == TAD_DRIVER_REMOTE ? "control plane" : "node"));
    }
    return 0;
}

void accounts_shutdown(void)
{
    for (tad_account_t *a = reg.list; a; a = a->next) {
        pjsua_cancel_timer(&a->retry_timer);
        a->removed = PJ_TRUE;
    }
    /* pjsua_destroy() sends the unregistrations and waits for them */
}

/* ---- control plane accounts --------------------------------------------- */

static pj_bool_t same_identity(const tad_account_t *a, const tad_acc_spec_t *s)
{
    return strcmp(a->spec.user, s->user) == 0 &&
           strcmp(a->spec.domain, s->domain) == 0 &&
           a->spec.tcp == s->tcp;
}

static pj_bool_t same_spec(const tad_acc_spec_t *x, const tad_acc_spec_t *y)
{
    return strcmp(x->user, y->user) == 0 &&
           strcmp(x->domain, y->domain) == 0 &&
           strcmp(x->registrar, y->registrar) == 0 &&
           strcmp(x->auth_user, y->auth_user) == 0 &&
           strcmp(x->password, y->password) == 0 &&
           strcmp(x->outbound_proxy, y->outbound_proxy) == 0 &&
           x->tcp == y->tcp && x->expires_s == y->expires_s;
}

static void remove_account(tad_account_t *a)
{
    PJ_LOG(3, (THIS_FILE, "account %s removed (%u call(s) still on it)",
               a->id, a->refs));
    a->removed = PJ_TRUE;
    pjsua_cancel_timer(&a->retry_timer);
    if (a->spec.registrar[0] && pjsua_acc_is_valid(a->pj_id) &&
        pjsua_acc_set_registration(a->pj_id, PJ_FALSE) == PJ_SUCCESS)
        a->unreg_pending = PJ_TRUE;
    maybe_delete(a);
}

static int add_remote(const tad_acc_spec_t *s)
{
    tad_account_t *a = calloc(1, sizeof(*a));

    if (a == NULL)
        return -1;
    a->spec = *s;
    set_text(a->id, sizeof(a->id), s->id);
    set_text(a->user, sizeof(a->user), s->user);
    pj_ansi_snprintf(a->uri, sizeof(a->uri), "sip:%s@%s", s->user, s->domain);
    a->driver = TAD_DRIVER_REMOTE;
    a->pj_id = PJSUA_INVALID_ID;
    link_account(a);
    if (pj_add(a, a->spec.registrar) != 0) {
        a->removed = PJ_TRUE;
        maybe_delete(a);
        return -1;
    }
    PJ_LOG(3, (THIS_FILE, "account %s added: %s%s%s", a->id, a->uri,
               a->spec.registrar[0] ? ", registrar " : "", a->spec.registrar));
    return 0;
}

static int modify_remote(tad_account_t *a, const tad_acc_spec_t *s)
{
    pjsua_acc_config cfg;

    /* another registrar: its address is not known until it answers */
    if (strcmp(a->spec.registrar, s->registrar) != 0 ||
        strcmp(a->spec.outbound_proxy, s->outbound_proxy) != 0)
        a->reg_addr = 0;
    a->spec = *s;
    a->reg_failures = 0;
    pjsua_cancel_timer(&a->retry_timer);
    pj_config(a, a->spec.registrar, &cfg);
    if (!a->spec.registrar[0]) {
        /* registration turned off: unregister, keep the account */
        if (a->reg_state != TAD_REG_NONE)
            pjsua_acc_set_registration(a->pj_id, PJ_FALSE);
        a->reg_state = TAD_REG_NONE;
    }
    if (pjsua_acc_modify(a->pj_id, &cfg) != PJ_SUCCESS)
        return -1;
    if (a->spec.registrar[0]) {
        a->reg_state = TAD_REG_PENDING;
        a->reg_code = 0;
    }
    PJ_LOG(3, (THIS_FILE, "account %s changed, registering again", a->id));
    return 0;
}

static const tad_account_t *file_account(const char *id, const char *user)
{
    for (const tad_account_t *a = reg.list; a; a = a->next) {
        if (!a->from_file)
            continue;
        if ((id && strcmp(a->id, id) == 0) ||
            (user && strcasecmp(a->user, user) == 0))
            return a;
    }
    return NULL;
}

/* A new scenario for a; the one in use is kept for calls running it. */
static void set_scenario(tad_account_t *a, scenario_t **sc)
{
    if (a == NULL)
        return;
    a->spec.scenario = NULL;            /* the account's copy of the spec */
    if (a->scenario == *sc)
        return;
    if (a->scenario && *sc && strcmp(a->scenario->source, (*sc)->source) == 0)
        return;                         /* the same: keep the old one */
    if (a->scenario) {
        a->scenario->older = a->retired;
        a->retired = a->scenario;
    }
    a->scenario = *sc;
    *sc = NULL;
}

/* The country code and lines of s for a: what they match, and a scenario
 * for each, taken from s. The ones in use are kept for the calls running
 * them. */
static void take_routing(tad_account_t *a, tad_acc_spec_t *s)
{
    unsigned live = a->lines_live > s->nlines ? a->lines_live : s->nlines;

    memcpy(a->spec.country_code, s->country_code, sizeof(a->spec.country_code));
    for (unsigned i = 0; i < live; i++) {
        scenario_t **fresh = i < s->nlines ? &s->line[i].scenario : NULL;
        scenario_t *old = a->line[i].scenario;

        if (fresh && *fresh && old && strcmp(old->source, (*fresh)->source) == 0)
            fresh = NULL;                       /* the same: keep the old one */
        else if (fresh == NULL || *fresh != old) {
            if (old) {
                old->older = a->retired;
                a->retired = old;
            }
            a->line[i].scenario = fresh ? *fresh : NULL;
            if (fresh)
                *fresh = NULL;
        }
        a->line[i].driver = i < s->nlines && s->line[i].node_driven
                                ? TAD_DRIVER_SCENARIO : TAD_DRIVER_REMOTE;
    }
    a->lines_live = s->nlines;
    a->spec.nlines = s->nlines;
    for (unsigned i = 0; i < s->nlines; i++) {
        a->spec.line[i] = s->line[i];
        a->spec.line[i].scenario = NULL;
    }
}

int accounts_apply(tad_acc_spec_t *specs, unsigned count,
                   char *err, size_t errlen)
{
    unsigned live = 0, keep = 0;

    /* check everything first: all or nothing */
    for (unsigned i = 0; i < count; i++) {
        const tad_acc_spec_t *s = &specs[i];

        if (file_account(s->id, NULL)) {
            pj_ansi_snprintf(err, errlen, "accounts[%u].account: \"%s\" is an "
                             "account of the configuration file", i, s->id);
            return -1;
        }
        if (file_account(NULL, s->user)) {
            pj_ansi_snprintf(err, errlen, "accounts[%u].user: \"%s\" is used by "
                             "the configuration file", i, s->user);
            return -1;
        }
        for (unsigned j = 0; j < i; j++) {
            if (strcmp(specs[j].id, s->id) == 0) {
                pj_ansi_snprintf(err, errlen, "accounts[%u].account: duplicate", i);
                return -1;
            }
            if (strcasecmp(specs[j].user, s->user) == 0) {
                pj_ansi_snprintf(err, errlen, "accounts[%u].user: duplicate", i);
                return -1;
            }
        }
        if (s->tcp && reg.tcp == PJSUA_INVALID_ID) {
            pj_ansi_snprintf(err, errlen, "accounts[%u].transport: the node "
                             "has no TCP transport", i);
            return -1;
        }
    }
    {
        const tad_acc_spec_t **claims = malloc((count + PJSUA_MAX_ACC) * sizeof(*claims));
        unsigned n = 0;
        int rc;

        if (claims == NULL) {
            pj_ansi_snprintf(err, errlen, "out of memory");
            return -1;
        }
        for (const tad_account_t *a = reg.list; a; a = a->next)
            if (a->from_file && !a->removed)
                claims[n++] = &a->spec;
        for (unsigned i = 0; i < count; i++)
            claims[n++] = &specs[i];
        rc = accounts_check_lines(claims, n, err, errlen);
        free(claims);
        if (rc != 0)
            return -1;
    }
    /* pjsua slots: everything kept plus what is new, plus the removed
     * ones still waiting for their calls */
    for (tad_account_t *a = reg.list; a; a = a->next) {
        live++;
        if (!a->from_file && !a->removed) {
            pj_bool_t listed = PJ_FALSE;
            for (unsigned i = 0; i < count && !listed; i++)
                listed = strcmp(specs[i].id, a->id) == 0 &&
                         same_identity(a, &specs[i]);
            keep += listed;
        }
    }
    if (live + count - keep + 1 > PJSUA_MAX_ACC) {
        pj_ansi_snprintf(err, errlen, "accounts: at most %d on this node "
                         "(including removed ones with calls)",
                         PJSUA_MAX_ACC - 1);
        return -1;
    }

    /* removals first, so a user moving to another id routes to the new one */
    for (tad_account_t *a = reg.list, *next; a; a = next) {
        next = a->next;
        if (a->from_file || a->removed)
            continue;
        const tad_acc_spec_t *s = NULL;
        for (unsigned i = 0; i < count && !s; i++)
            if (strcmp(specs[i].id, a->id) == 0)
                s = &specs[i];
        if (s == NULL || !same_identity(a, s))
            remove_account(a);
    }
    for (unsigned i = 0; i < count; i++) {
        tad_account_t *a = accounts_find(specs[i].id);
        int rc;

        if (a == NULL)
            rc = add_remote(&specs[i]);
        else if (!same_spec(&a->spec, &specs[i]))
            rc = modify_remote(a, &specs[i]);
        else
            rc = 0;
        if (rc != 0) {
            pj_ansi_snprintf(err, errlen, "accounts[%u]: pjsua refused the "
                             "account", i);
            return -2;
        }
        a = accounts_find(specs[i].id);
        a->spec.node_driven = specs[i].node_driven;
        a->spec.dtmf = specs[i].dtmf;
        a->spec.allow = specs[i].allow;
        a->driver = specs[i].node_driven ? TAD_DRIVER_SCENARIO : TAD_DRIVER_REMOTE;
        set_scenario(a, &specs[i].scenario);
        take_routing(a, &specs[i]);
    }
    return 0;
}
