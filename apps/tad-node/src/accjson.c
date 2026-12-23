/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/* One account as JSON. See accjson.h. */
#include <stdarg.h>
#include <stdio.h>
#include <string.h>

#include <pjlib.h>

#include "accjson.h"
#include "route.h"

int cfg_bad(perr_t *e, const char *fmt, ...)
{
    va_list ap;

    va_start(ap, fmt);
    vsnprintf(e->err, e->errlen, fmt, ap);
    va_end(ap);
    return -1;
}

static int valid_id(const char *s)
{
    size_t n = strlen(s);

    if (n == 0 || n > TAD_ACC_ID_MAX)
        return 0;
    for (; *s; s++)
        if (!(pj_isalnum(*s) || *s == '-' || *s == '_' || *s == '.'))
            return 0;
    return 1;
}

/* A user or domain: printable, no blanks, none of <>@;"' */
static int valid_token(const char *s)
{
    if (*s == '\0')
        return 0;
    for (; *s; s++)
        if ((unsigned char)*s <= ' ' || strchr("<>@;\"'", *s))
            return 0;
    return 1;
}

static int valid_sip_uri(const char *s)
{
    return (pj_ansi_strnicmp(s, "sip:", 4) == 0 ||
            pj_ansi_strnicmp(s, "sips:", 5) == 0) && strlen(s) > 5 &&
           strpbrk(s, " \t\r\n<>\"") == NULL;
}

/* field of account i: a string (required or not), or null / absent */
static int acc_str(perr_t *e, const cJSON *o, unsigned i, const char *name,
                   pj_bool_t required, char *dst, size_t size)
{
    const cJSON *v = cJSON_GetObjectItemCaseSensitive(o, name);

    if (v == NULL || cJSON_IsNull(v)) {
        if (required)
            return cfg_bad(e, "accounts[%u].%s: required", i, name);
        dst[0] = '\0';
        return 0;
    }
    if (!cJSON_IsString(v))
        return cfg_bad(e, "accounts[%u].%s: must be a string", i, name);
    if (strlen(v->valuestring) >= size)
        return cfg_bad(e, "accounts[%u].%s: too long", i, name);
    if (required && v->valuestring[0] == '\0')
        return cfg_bad(e, "accounts[%u].%s: required", i, name);
    strcpy(dst, v->valuestring);
    return 0;
}

int cfg_dtmf_list(perr_t *e, const cJSON *v, const char *where, unsigned idx,
                  unsigned *out)
{
    char path[64];
    const cJSON *x;
    unsigned n = 0;

    pj_ansi_snprintf(path, sizeof(path), where, idx);
    if (!cJSON_IsArray(v))
        return cfg_bad(e, "%s: must be a list", path);
    *out = 0;
    cJSON_ArrayForEach(x, v) {
        const char *m = cJSON_IsString(x) ? x->valuestring : "";
        if (strcmp(m, "rfc4733") == 0)
            *out |= TAD_DTMF_RFC4733;
        else if (strcmp(m, "info") == 0)
            *out |= TAD_DTMF_INFO;
        else if (strcmp(m, "inband") == 0)
            *out |= TAD_DTMF_INBAND;
        else
            return cfg_bad(e, "%s[%u]: rfc4733, info or inband", path, n);
        n++;
    }
    return 0;
}

/* "driver" and the scenario of an account or a line, in where's words */
static int driver_of(perr_t *e, const cJSON *o, const cJSON *scenario,
                     const char *where, unsigned i, unsigned j,
                     pj_bool_t *node_driven)
{
    const cJSON *v = cJSON_GetObjectItemCaseSensitive(o, "driver");
    char at[64];

    if (j == (unsigned)-1)
        pj_ansi_snprintf(at, sizeof(at), "%s[%u]", where, i);
    else
        pj_ansi_snprintf(at, sizeof(at), "%s[%u].lines[%u]", where, i, j);
    if (v == NULL || cJSON_IsNull(v))
        *node_driven = scenario != NULL;
    else if (cJSON_IsString(v) && strcmp(v->valuestring, "node") == 0)
        *node_driven = PJ_TRUE;
    else if (cJSON_IsString(v) && strcmp(v->valuestring, "control_plane") == 0)
        *node_driven = PJ_FALSE;
    else
        return cfg_bad(e, "%s.driver: node or control_plane", at);
    if (*node_driven && scenario == NULL)
        return cfg_bad(e, "%s.scenario: required with driver node", at);
    return 0;
}

/* a list of numbers or prefixes of line j of account i, made canonical */
static int match_list(perr_t *e, const cJSON *o, const char *name,
                      const char *cc, unsigned i, unsigned j,
                      tad_num_t *dst, unsigned *count)
{
    const cJSON *v = cJSON_GetObjectItemCaseSensitive(o, name);
    const cJSON *x;

    *count = 0;
    if (v == NULL || cJSON_IsNull(v))
        return 0;
    if (!cJSON_IsArray(v))
        return cfg_bad(e, "accounts[%u].lines[%u].%s: must be a list", i, j, name);
    cJSON_ArrayForEach(x, v) {
        if (!cJSON_IsString(x) || x->valuestring[0] == '\0' ||
            strlen(x->valuestring) >= TAD_NUM_MAX)
            return cfg_bad(e, "accounts[%u].lines[%u].%s[%u]: a number, "
                           "at most %d characters", i, j, name, *count,
                           TAD_NUM_MAX - 1);
        if (*count == TAD_MATCH_MAX)
            return cfg_bad(e, "accounts[%u].lines[%u].%s: at most %d", i, j,
                           name, TAD_MATCH_MAX);
        route_normalize(cc, x->valuestring, dst[*count]);
        (*count)++;
    }
    return 0;
}

static int cfg_lines(perr_t *e, const cJSON *list, unsigned i,
                     tad_acc_spec_t *a, cfg_scenarios_t *sc)
{
    const cJSON *o;
    unsigned j = 0;

    if (!cJSON_IsArray(list))
        return cfg_bad(e, "accounts[%u].lines: must be a list", i);
    if ((unsigned)cJSON_GetArraySize(list) > TAD_LINES_MAX)
        return cfg_bad(e, "accounts[%u].lines: at most %d", i, TAD_LINES_MAX);
    cJSON_ArrayForEach(o, list) {
        tad_line_spec_t *l = &a->line[j];
        const cJSON *v;
        char idbuf[TAD_ACC_ID_MAX + 1];

        if (!cJSON_IsObject(o))
            return cfg_bad(e, "accounts[%u].lines[%u]: must be an object", i, j);
        v = cJSON_GetObjectItemCaseSensitive(o, "line");
        if (v == NULL || cJSON_IsNull(v)) {
            pj_ansi_snprintf(idbuf, sizeof(idbuf), "line%u", j + 1);
        } else if (cJSON_IsString(v) && strlen(v->valuestring) <= TAD_ACC_ID_MAX) {
            strcpy(idbuf, v->valuestring);
        } else {
            return cfg_bad(e, "accounts[%u].lines[%u].line: a name", i, j);
        }
        if (!valid_id(idbuf))
            return cfg_bad(e, "accounts[%u].lines[%u].line: letters, digits, "
                           "- _ . (at most %d)", i, j, TAD_ACC_ID_MAX);
        for (unsigned k = 0; k < j; k++)
            if (strcmp(a->line[k].id, idbuf) == 0)
                return cfg_bad(e, "accounts[%u].lines[%u].line: \"%s\" is "
                               "used twice", i, j, idbuf);
        strcpy(l->id, idbuf);
        if (match_list(e, o, "numbers", a->country_code, i, j, l->numbers, &l->nnum) ||
            match_list(e, o, "prefixes", a->country_code, i, j, l->prefixes, &l->npre))
            return -1;
        v = cJSON_GetObjectItemCaseSensitive(o, "any");
        if (v && !cJSON_IsNull(v)) {
            if (!cJSON_IsBool(v))
                return cfg_bad(e, "accounts[%u].lines[%u].any: true or false", i, j);
            l->any = cJSON_IsTrue(v);
        }
        if (l->nnum == 0 && l->npre == 0 && !l->any)
            return cfg_bad(e, "accounts[%u].lines[%u]: numbers, prefixes or "
                           "any: true", i, j);
        v = cJSON_GetObjectItemCaseSensitive(o, "scenario");
        if (v && !cJSON_IsNull(v))
            sc->line[j] = v;
        if (driver_of(e, o, sc->line[j], "accounts", i, j, &l->node_driven))
            return -1;
        j++;
    }
    a->nlines = j;
    return 0;
}

/* "allow_from": "any" alone, or "registrar", addresses and networks */
static int allow_from(perr_t *e, const cJSON *o, unsigned i, tad_acc_spec_t *a)
{
    const cJSON *v = cJSON_GetObjectItemCaseSensitive(o, "allow_from");
    const cJSON *x;
    unsigned n = 0;

    if (v == NULL || cJSON_IsNull(v))
        return 0;
    if (!cJSON_IsArray(v))
        return cfg_bad(e, "accounts[%u].allow_from: must be a list", i);
    if (cJSON_GetArraySize(v) == 0)
        return cfg_bad(e, "accounts[%u].allow_from: at least one", i);
    if (cJSON_GetArraySize(v) > TAD_SOURCES_MAX)
        return cfg_bad(e, "accounts[%u].allow_from: at most %d", i,
                       TAD_SOURCES_MAX);
    cJSON_ArrayForEach(x, v) {
        const char *s = cJSON_IsString(x) ? x->valuestring : "";

        if (strcmp(s, "any") == 0) {
            if (cJSON_GetArraySize(v) != 1)
                return cfg_bad(e, "accounts[%u].allow_from[%u]: any goes "
                               "alone", i, n);
        } else if (strcmp(s, "registrar") == 0) {
            if (a->registrar[0] == '\0')
                return cfg_bad(e, "accounts[%u].allow_from[%u]: the account "
                               "has no registrar", i, n);
            a->allow.registrar = PJ_TRUE;
        } else if (sources_add(&a->allow, s) != 0) {
            return cfg_bad(e, "accounts[%u].allow_from[%u]: any, registrar, "
                           "an IPv4 address or a network such as "
                           "192.0.2.0/24", i, n);
        }
        n++;
    }
    return 0;
}

int cfg_account(perr_t *e, const cJSON *o, unsigned i, tad_acc_spec_t *a,
                cfg_scenarios_t *sc)
{
    char transport[8];
    const cJSON *v;

    memset(a, 0, sizeof(*a));
    memset(sc, 0, sizeof(*sc));
    if (!cJSON_IsObject(o))
        return cfg_bad(e, "accounts[%u]: must be an object", i);
    if (acc_str(e, o, i, "account", PJ_TRUE, a->id, sizeof(a->id)) ||
        acc_str(e, o, i, "user", PJ_TRUE, a->user, sizeof(a->user)) ||
        acc_str(e, o, i, "domain", PJ_TRUE, a->domain, sizeof(a->domain)) ||
        acc_str(e, o, i, "registrar", PJ_FALSE, a->registrar, sizeof(a->registrar)) ||
        acc_str(e, o, i, "auth_user", PJ_FALSE, a->auth_user, sizeof(a->auth_user)) ||
        acc_str(e, o, i, "password", PJ_FALSE, a->password, sizeof(a->password)) ||
        acc_str(e, o, i, "outbound_proxy", PJ_FALSE, a->outbound_proxy,
                sizeof(a->outbound_proxy)) ||
        acc_str(e, o, i, "country_code", PJ_FALSE, a->country_code,
                sizeof(a->country_code)) ||
        acc_str(e, o, i, "transport", PJ_FALSE, transport, sizeof(transport)))
        return -1;
    if (a->country_code[0] == '+')
        memmove(a->country_code, a->country_code + 1, strlen(a->country_code));
    if (a->country_code[0]) {
        size_t n = strlen(a->country_code);

        if (n > 4 || a->country_code[0] == '0' ||
            strspn(a->country_code, "0123456789") != n)
            return cfg_bad(e, "accounts[%u].country_code: 1 to 4 digits, "
                           "such as 49", i);
    }
    if (!valid_id(a->id))
        return cfg_bad(e, "accounts[%u].account: letters, digits, - _ . "
                       "(at most %d)", i, TAD_ACC_ID_MAX);
    if (!valid_token(a->user))
        return cfg_bad(e, "accounts[%u].user: not a SIP user", i);
    if (!valid_token(a->domain))
        return cfg_bad(e, "accounts[%u].domain: not a host", i);
    if (a->registrar[0] && !valid_sip_uri(a->registrar))
        return cfg_bad(e, "accounts[%u].registrar: not a SIP URI", i);
    if (a->outbound_proxy[0] && !valid_sip_uri(a->outbound_proxy))
        return cfg_bad(e, "accounts[%u].outbound_proxy: not a SIP URI", i);
    if (a->auth_user[0] == '\0')
        strcpy(a->auth_user, a->user);
    if (transport[0] == '\0' || strcmp(transport, "udp") == 0)
        a->tcp = PJ_FALSE;
    else if (strcmp(transport, "tcp") == 0)
        a->tcp = PJ_TRUE;
    else
        return cfg_bad(e, "accounts[%u].transport: udp or tcp", i);
    if (allow_from(e, o, i, a) != 0)
        return -1;
    v = cJSON_GetObjectItemCaseSensitive(o, "expires_s");
    if (v == NULL || cJSON_IsNull(v))
        a->expires_s = 600;
    else if (cJSON_IsNumber(v) && v->valuedouble >= 30 && v->valuedouble <= 86400)
        a->expires_s = (unsigned)v->valuedouble;
    else
        return cfg_bad(e, "accounts[%u].expires_s: 30..86400", i);
    v = cJSON_GetObjectItemCaseSensitive(o, "dtmf_methods");
    if (v && !cJSON_IsNull(v) &&
        cfg_dtmf_list(e, v, "accounts[%u].dtmf_methods", i, &a->dtmf) != 0)
        return -1;
    if (v && !cJSON_IsNull(v) && a->dtmf == 0)
        return cfg_bad(e, "accounts[%u].dtmf_methods: at least one", i);
    v = cJSON_GetObjectItemCaseSensitive(o, "scenario");
    if (v && !cJSON_IsNull(v))
        sc->account = v;
    if (driver_of(e, o, sc->account, "accounts", i, (unsigned)-1, &a->node_driven))
        return -1;
    v = cJSON_GetObjectItemCaseSensitive(o, "lines");
    if (v && !cJSON_IsNull(v)) {
        if (sc->account)
            return cfg_bad(e, "accounts[%u].scenario: not with lines (each "
                           "line has its own)", i);
        if (cfg_lines(e, v, i, a, sc) != 0)
            return -1;
        a->node_driven = PJ_FALSE;
    }
    return 0;
}
