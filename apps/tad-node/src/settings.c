/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/* Node settings: defaults, JSON file, environment. See settings.h. */
#include <errno.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <strings.h>
#include <unistd.h>

#include <pjlib.h>

#include "accjson.h"
#include "log.h"
#include "settings.h"

#define THIS_FILE "settings.c"

const char *const tad_codec_names[TAD_CODEC_COUNT] = {
    "PCMA/8000", "PCMU/8000", "G722/16000", "GSM/8000", "iLBC/8000",
};

static tad_settings_t current;
static pj_bool_t current_set;

const tad_settings_t *settings(void)
{
    return current_set ? &current : NULL;
}

void settings_set_current(const tad_settings_t *s)
{
    current = *s;
    current_set = PJ_TRUE;
}

void settings_defaults(tad_settings_t *s)
{
    memset(s, 0, sizeof(*s));
    s->log_level = 3;
    s->max_calls = 10;
    s->sip_threads = 1;
    strcpy(s->bind_addr, "0.0.0.0");
    s->sip_port = 5060;
    s->transports = TAD_TP_UDP;
    strcpy(s->recordings_dir, "./");
    strcpy(s->sounds_dir, "/var/lib/littletad/sounds");
    strcpy(s->cache_dir, "/var/lib/littletad/cache");
    s->room_size = 10;
    s->rtcp_timeout = 30;
    s->rtp_min = 4000;
    s->t1 = 500;
    s->t2 = 4000;
    s->t4 = 5000;
    s->reg_retry_first = 10;
    s->reg_retry_next = 60;
    strcpy(s->node_id, "node");
    s->dtmf = TAD_DTMF_RFC4733 | TAD_DTMF_INFO;
}

/* ---- small parsers ------------------------------------------------------- */

static int fail(char *err, size_t errlen, const char *fmt, ...)
{
    va_list ap;

    va_start(ap, fmt);
    vsnprintf(err, errlen, fmt, ap);
    va_end(ap);
    return -1;
}

/* Whole string is a decimal number within [lo, hi]. */
static int parse_uint(const char *text, unsigned lo, unsigned hi, unsigned *out)
{
    char *end;
    unsigned long v;

    if (text == NULL || *text < '0' || *text > '9')
        return -1;
    errno = 0;
    v = strtoul(text, &end, 10);
    if (errno || *end != '\0' || v < lo || v > hi)
        return -1;
    *out = (unsigned)v;
    return 0;
}

static int parse_transports(const char *text, unsigned *out)
{
    if (strcasecmp(text, "udp") == 0)
        *out = TAD_TP_UDP;
    else if (strcasecmp(text, "tcp") == 0)
        *out = TAD_TP_TCP;
    else if (strcasecmp(text, "udp+tcp") == 0 || strcasecmp(text, "tcp+udp") == 0)
        *out = TAD_TP_UDP | TAD_TP_TCP;
    else
        return -1;
    return 0;
}

/* "MIN-MAX" or "MIN-" */
static int parse_port_range(const char *text, unsigned *lo, unsigned *hi)
{
    char buf[32];
    char *dash;

    if (strlen(text) >= sizeof(buf))
        return -1;
    strcpy(buf, text);
    dash = strchr(buf, '-');
    if (dash == NULL)
        return -1;
    *dash = '\0';
    if (parse_uint(buf, 1, 65535, lo) != 0)
        return -1;
    if (dash[1] == '\0') {
        *hi = 0;
        return 0;
    }
    return parse_uint(dash + 1, 1, 65535, hi);
}

/* Copy src into a fixed buffer; -1 if it does not fit. */
static int copy_str(char *dst, size_t size, const char *src)
{
    size_t n = strlen(src);

    if (n >= size)
        return -1;
    memcpy(dst, src, n + 1);
    return 0;
}

/* ---- the JSON file ------------------------------------------------------ */

typedef struct {
    char   *err;
    size_t  errlen;
} jerr_t;

/* Only these keys may be in object o ("where" names it in the message). */
static int only_keys(jerr_t *e, const cJSON *o, const char *where,
                     const char *const *keys)
{
    const cJSON *x;

    cJSON_ArrayForEach(x, o) {
        pj_bool_t known = PJ_FALSE;

        for (unsigned i = 0; keys[i] && !known; i++)
            known = strcmp(x->string, keys[i]) == 0;
        if (!known)
            return fail(e->err, e->errlen, "%s%s%s: unknown field",
                        where, where[0] ? "." : "", x->string);
    }
    return 0;
}

static int j_uint(jerr_t *e, const cJSON *o, const char *where,
                  const char *key, unsigned lo, unsigned hi, unsigned *out)
{
    const cJSON *v = cJSON_GetObjectItemCaseSensitive(o, key);

    if (v == NULL)
        return 0;
    if (!cJSON_IsNumber(v) || v->valuedouble != (double)(long)v->valuedouble ||
        v->valuedouble < lo || v->valuedouble > hi)
        return fail(e->err, e->errlen, "%s.%s: expected a number %u..%u",
                    where, key, lo, hi);
    *out = (unsigned)v->valuedouble;
    return 0;
}

static const char *j_string(jerr_t *e, const cJSON *o, const char *where,
                            const char *key, int *bad)
{
    const cJSON *v = cJSON_GetObjectItemCaseSensitive(o, key);

    if (v == NULL || cJSON_IsNull(v))
        return NULL;
    if (!cJSON_IsString(v)) {
        *bad = fail(e->err, e->errlen, "%s.%s: expected a string", where, key);
        return NULL;
    }
    return v->valuestring;
}

static int j_text(jerr_t *e, const cJSON *o, const char *where,
                  const char *key, char *dst, size_t size)
{
    int bad = 0;
    const char *v = j_string(e, o, where, key, &bad);

    if (bad)
        return -1;
    if (v && copy_str(dst, size, v) != 0)
        return fail(e->err, e->errlen, "%s.%s: too long", where, key);
    return 0;
}

static int parse_files(const char *v, pj_bool_t *remote)
{
    *remote = strcmp(v, "remote") == 0;
    return *remote || strcmp(v, "shared") == 0 ? 0 : -1;
}

static int read_node(tad_settings_t *s, const cJSON *n, jerr_t *e)
{
    static const char *const keys[] = {
        "id", "control_url", "control_ca", "log_level", "log_format", "max_calls",
        "threads", "bind", "port", "transport", "public_addr", "vad",
        "recordings_dir", "sounds_dir", "files", "cache_dir", "max_room_members", "rtcp_timeout_s", "rtp_ports",
        "timers", NULL };
    static const char *const timer_keys[] = { "t1", "t2", "t4", NULL };
    const cJSON *v;
    int bad = 0;
    const char *t;
    unsigned level = (unsigned)s->log_level;

    if (!cJSON_IsObject(n))
        return fail(e->err, e->errlen, "node: must be an object");
    if (only_keys(e, n, "node", keys) ||
        j_text(e, n, "node", "id", s->node_id, sizeof(s->node_id)) ||
        j_text(e, n, "node", "control_url", s->control_url, sizeof(s->control_url)) ||
        j_text(e, n, "node", "control_ca", s->control_ca, sizeof(s->control_ca)) ||
        j_uint(e, n, "node", "log_level", 0, 6, &level) ||
        j_uint(e, n, "node", "max_calls", 1, 100000, &s->max_calls) ||
        j_uint(e, n, "node", "threads", 0, 64, &s->sip_threads) ||
        j_text(e, n, "node", "bind", s->bind_addr, sizeof(s->bind_addr)) ||
        j_uint(e, n, "node", "port", 1, 65535, &s->sip_port) ||
        j_text(e, n, "node", "public_addr", s->public_addr, sizeof(s->public_addr)) ||
        j_text(e, n, "node", "recordings_dir", s->recordings_dir, sizeof(s->recordings_dir)) ||
        j_text(e, n, "node", "sounds_dir", s->sounds_dir, sizeof(s->sounds_dir)) ||
        j_text(e, n, "node", "cache_dir", s->cache_dir, sizeof(s->cache_dir)) ||
        j_uint(e, n, "node", "max_room_members", 1, 1000, &s->room_size) ||
        j_uint(e, n, "node", "rtcp_timeout_s", 0, 3600, &s->rtcp_timeout))
        return -1;
    s->log_level = (int)level;

    t = j_string(e, n, "node", "log_format", &bad);
    if (bad)
        return -1;
    if (t && (s->log_format = tad_log_format(t)) < 0)
        return fail(e->err, e->errlen, "node.log_format: text or json");
    t = j_string(e, n, "node", "files", &bad);
    if (bad)
        return -1;
    if (t && parse_files(t, &s->files_remote) != 0)
        return fail(e->err, e->errlen, "node.files: shared or remote");
    t = j_string(e, n, "node", "transport", &bad);
    if (bad)
        return -1;
    if (t && parse_transports(t, &s->transports) != 0)
        return fail(e->err, e->errlen, "node.transport: udp, tcp or udp+tcp");
    t = j_string(e, n, "node", "rtp_ports", &bad);
    if (bad)
        return -1;
    if (t && parse_port_range(t, &s->rtp_min, &s->rtp_max) != 0)
        return fail(e->err, e->errlen,
                    "node.rtp_ports: expected \"MIN-MAX\" or \"MIN-\"");
    v = cJSON_GetObjectItemCaseSensitive(n, "vad");
    if (v) {
        if (!cJSON_IsBool(v))
            return fail(e->err, e->errlen, "node.vad: true or false");
        s->vad = cJSON_IsTrue(v) ? PJ_TRUE : PJ_FALSE;
    }
    v = cJSON_GetObjectItemCaseSensitive(n, "timers");
    if (v) {
        if (!cJSON_IsObject(v))
            return fail(e->err, e->errlen, "node.timers: must be an object");
        if (only_keys(e, v, "node.timers", timer_keys) ||
            j_uint(e, v, "node.timers", "t1", 1, 600000, &s->t1) ||
            j_uint(e, v, "node.timers", "t2", 1, 600000, &s->t2) ||
            j_uint(e, v, "node.timers", "t4", 1, 600000, &s->t4))
            return -1;
    }
    return 0;
}

/* "codecs": names as in node.configure, best first; the others are off */
static int read_codecs(tad_settings_t *s, const cJSON *list, jerr_t *e)
{
    const cJSON *x;
    unsigned i = 0;

    if (!cJSON_IsArray(list) || cJSON_GetArraySize(list) == 0 ||
        cJSON_GetArraySize(list) > TAD_CODEC_COUNT)
        return fail(e->err, e->errlen, "codecs: a list of 1 to %d names",
                    TAD_CODEC_COUNT);
    memset(s->codec_prio, 0, sizeof(s->codec_prio));
    cJSON_ArrayForEach(x, list) {
        int found = -1;

        for (unsigned c = 0; c < TAD_CODEC_COUNT && cJSON_IsString(x); c++)
            if (strcasecmp(x->valuestring, tad_codec_names[c]) == 0)
                found = (int)c;
        if (found < 0)
            return fail(e->err, e->errlen, "codecs[%u]: one of PCMA/8000, "
                        "PCMU/8000, G722/16000, GSM/8000, iLBC/8000", i);
        if (s->codec_prio[found] != 0)
            return fail(e->err, e->errlen, "codecs[%u]: listed twice", i);
        s->codec_prio[found] = 255 - i;   /* the first is the best */
        i++;
    }
    return 0;
}

/* The scenario of an account or line in the file: a file name or the
 * document itself, or none */
static int file_scenario(jerr_t *e, const cJSON *sc, const char *where,
                         unsigned i, unsigned j, char *path, size_t size,
                         const cJSON **json)
{
    char at[96];

    snprintf(at, sizeof(at), where, i, j);
    if (sc == NULL)
        return 0;
    if (cJSON_IsString(sc)) {
        if (copy_str(path, size, sc->valuestring) != 0 || sc->valuestring[0] == '\0')
            return fail(e->err, e->errlen, "%s: not a file name", at);
    } else if (cJSON_IsObject(sc)) {
        *json = sc;
    } else {
        return fail(e->err, e->errlen, "%s: a file name or a scenario "
                    "document", at);
    }
    return 0;
}

static int read_accounts(tad_settings_t *s, const cJSON *list, jerr_t *e)
{
    const cJSON *x;
    perr_t pe = { e->err, e->errlen };
    unsigned i = 0;

    if (!cJSON_IsArray(list))
        return fail(e->err, e->errlen, "accounts: must be a list");
    if (cJSON_GetArraySize(list) > TAD_FILE_ACC_MAX)
        return fail(e->err, e->errlen, "accounts: at most %d", TAD_FILE_ACC_MAX);
    s->acc_count = 0;
    cJSON_ArrayForEach(x, list) {
        tad_file_acc_t *a = &s->acc[i];
        cfg_scenarios_t sc;

        memset(a, 0, sizeof(*a));
        if (cfg_account(&pe, x, i, &a->spec, &sc) != 0)
            return -1;
        if (file_scenario(e, sc.account, "accounts[%u].scenario", i, 0,
                          a->scenario_path, sizeof(a->scenario_path),
                          &a->scenario_json) != 0)
            return -1;
        for (unsigned j = 0; j < a->spec.nlines; j++)
            if (file_scenario(e, sc.line[j], "accounts[%u].lines[%u].scenario",
                              i, j, a->line_path[j], sizeof(a->line_path[j]),
                              &a->line_json[j]) != 0)
                return -1;
        if (a->spec.dtmf == 0)
            a->spec.dtmf = s->dtmf;
        for (unsigned j = 0; j < i; j++) {
            if (strcmp(s->acc[j].spec.id, a->spec.id) == 0)
                return fail(e->err, e->errlen,
                            "accounts[%u].account: \"%s\" is already used",
                            i, a->spec.id);
            if (strcasecmp(s->acc[j].spec.user, a->spec.user) == 0)
                return fail(e->err, e->errlen,
                            "accounts[%u].user: \"%s\" is already used",
                            i, a->spec.user);
        }
        i++;
        s->acc_count = i;
    }
    return 0;
}

int settings_read_file(tad_settings_t *s, const char *path,
                       char *err, size_t errlen)
{
    static const char *const top[] = { "node", "codecs", "dtmf_methods",
                                       "accounts", NULL };
    jerr_t e = { err, errlen };
    perr_t pe = { err, errlen };
    FILE *f;
    long size;
    char *buf;
    cJSON *root;
    const cJSON *v;
    char msg[512];

    if (copy_str(s->file, sizeof(s->file), path) != 0)
        return fail(err, errlen, "%s: path too long", path);
    f = fopen(path, "rb");
    if (f == NULL)
        return fail(err, errlen, "%s: %s", path, strerror(errno));
    if (fseek(f, 0, SEEK_END) != 0 || (size = ftell(f)) < 0 ||
        size > 1024 * 1024 || fseek(f, 0, SEEK_SET) != 0) {
        fclose(f);
        return fail(err, errlen, "%s: cannot read (or larger than 1 MiB)", path);
    }
    buf = malloc((size_t)size + 1);
    if (buf == NULL || fread(buf, 1, (size_t)size, f) != (size_t)size) {
        free(buf);
        fclose(f);
        return fail(err, errlen, "%s: read error", path);
    }
    fclose(f);
    buf[size] = '\0';

    root = cJSON_Parse(buf);
    if (root == NULL) {
        const char *at = cJSON_GetErrorPtr();
        long off = at ? (long)(at - buf) : 0;

        fail(err, errlen, "%s: not valid JSON (byte %ld)", path, off);
        free(buf);
        return -1;
    }
    free(buf);

    if (!cJSON_IsObject(root)) {
        fail(err, errlen, "%s: must be a JSON object", path);
        goto bad;
    }
    if (only_keys(&e, root, "", top))
        goto prefixed;
    if ((v = cJSON_GetObjectItemCaseSensitive(root, "node")) != NULL &&
        read_node(s, v, &e) != 0)
        goto prefixed;
    if ((v = cJSON_GetObjectItemCaseSensitive(root, "dtmf_methods")) != NULL) {
        if (cfg_dtmf_list(&pe, v, "dtmf_methods", 0, &s->dtmf) != 0)
            goto prefixed;
        if (s->dtmf == 0) {
            fail(err, errlen, "dtmf_methods: at least one");
            goto prefixed;
        }
    }
    if ((v = cJSON_GetObjectItemCaseSensitive(root, "codecs")) != NULL &&
        read_codecs(s, v, &e) != 0)
        goto prefixed;
    if ((v = cJSON_GetObjectItemCaseSensitive(root, "accounts")) != NULL &&
        read_accounts(s, v, &e) != 0)
        goto prefixed;
    s->file_json = root;
    return 0;

prefixed:
    pj_ansi_strxcpy(msg, err, sizeof(msg));
    fail(err, errlen, "%s: %s", path, msg);
bad:
    cJSON_Delete(root);
    return -1;
}

/* ---- environment -------------------------------------------------------- */

const char *settings_getenv(const char *name)
{
    const char *v = getenv(name);

    return v && v[0] ? v : NULL;
}

static const char *env(const char *name)
{
    return settings_getenv(name);
}

static int env_uint(const char *name, unsigned lo, unsigned hi, unsigned *out,
                    char *err, size_t errlen)
{
    const char *v = env(name);

    if (v == NULL)
        return 0;
    if (parse_uint(v, lo, hi, out) != 0)
        return fail(err, errlen, "%s=\"%s\": expected a number %u..%u",
                     name, v, lo, hi);
    return 0;
}

static int env_text(const char *name, char *dst, size_t size,
                    char *err, size_t errlen)
{
    const char *v = env(name);

    if (v && copy_str(dst, size, v) != 0)
        return fail(err, errlen, "%s: too long", name);
    return 0;
}

int settings_read_env(tad_settings_t *s, char *err, size_t errlen)
{
    const char *v;
    unsigned level = (unsigned)s->log_level;

    if (env_text("TAD_CONTROL_URL", s->control_url, sizeof(s->control_url), err, errlen) ||
        env_text("TAD_CONTROL_CA", s->control_ca, sizeof(s->control_ca), err, errlen) ||
        env_text("TAD_NODE_ID", s->node_id, sizeof(s->node_id), err, errlen) ||
        env_text("TAD_NODE_TOKEN", s->node_token, sizeof(s->node_token), err, errlen) ||
        env_uint("TAD_SIP_PORT", 1, 65535, &s->sip_port, err, errlen) ||
        env_text("TAD_BIND_ADDR", s->bind_addr, sizeof(s->bind_addr), err, errlen) ||
        env_text("TAD_PUBLIC_ADDR", s->public_addr, sizeof(s->public_addr), err, errlen) ||
        env_uint("TAD_MAX_CALLS", 1, 100000, &s->max_calls, err, errlen) ||
        env_text("TAD_RECORDINGS_DIR", s->recordings_dir, sizeof(s->recordings_dir), err, errlen) ||
        env_text("TAD_SOUNDS_DIR", s->sounds_dir, sizeof(s->sounds_dir), err, errlen) ||
        env_text("TAD_CACHE_DIR", s->cache_dir, sizeof(s->cache_dir), err, errlen) ||
        env_uint("TAD_LOG_LEVEL", 0, 6, &level, err, errlen))
        return -1;
    s->log_level = (int)level;

    v = env("TAD_LOG_FORMAT");
    if (v && (s->log_format = tad_log_format(v)) < 0)
        return fail(err, errlen, "TAD_LOG_FORMAT=\"%s\": text or json", v);

    v = env("TAD_FILES");
    if (v && parse_files(v, &s->files_remote) != 0)
        return fail(err, errlen, "TAD_FILES=\"%s\": shared or remote", v);

    v = env("TAD_SIP_TRANSPORT");
    if (v && parse_transports(v, &s->transports) != 0)
        return fail(err, errlen, "TAD_SIP_TRANSPORT=\"%s\": udp, tcp or udp+tcp", v);

    v = env("TAD_RTP_PORTS");
    if (v && parse_port_range(v, &s->rtp_min, &s->rtp_max) != 0)
        return fail(err, errlen, "TAD_RTP_PORTS=\"%s\": expected MIN-MAX or MIN-", v);

    v = env("TAD_REG_RETRY_S");
    if (v) {
        unsigned a, b;
        char buf[32], *comma;
        if (strlen(v) >= sizeof(buf))
            return fail(err, errlen, "TAD_REG_RETRY_S: too long");
        strcpy(buf, v);
        comma = strchr(buf, ',');
        if (comma)
            *comma = '\0';
        if (parse_uint(buf, 1, 86400, &a) != 0 ||
            (comma && parse_uint(comma + 1, 1, 86400, &b) != 0))
            return fail(err, errlen,
                        "TAD_REG_RETRY_S=\"%s\": expected FIRST[,NEXT] seconds", v);
        s->reg_retry_first = a;
        s->reg_retry_next = comma ? b : a;
    }

    /* an example nobody filled in, as YOUR_ADDRESS, is no address or name */
    if (s->public_addr[strspn(s->public_addr, "0123456789abcdefghijklmnopqrstuvwxyz"
                              "ABCDEFGHIJKLMNOPQRSTUVWXYZ.:-")])
        return fail(err, errlen, "public address \"%s\" (TAD_PUBLIC_ADDR or "
                    "node.public_addr): expected the address of this machine, "
                    "as 192.168.2.20", s->public_addr);

    /* combinations */
    if (s->max_calls > TAD_BUILD_MAX_CALLS) {
        PJ_LOG(2, (THIS_FILE, "max_calls %u is above the build limit, using %u",
                   s->max_calls, TAD_BUILD_MAX_CALLS));
        s->max_calls = TAD_BUILD_MAX_CALLS;
    }
    if (s->rtp_min % 2 != 0)
        return fail(err, errlen, "RTP ports: the first port %u must be even "
                    "(TAD_RTP_PORTS or node.rtp_ports)", s->rtp_min);
    if (s->rtp_max != 0) {
        unsigned ports = s->rtp_max >= s->rtp_min ? s->rtp_max - s->rtp_min + 1 : 0;
        if (ports < 2 * s->max_calls)
            return fail(err, errlen, "RTP ports %u-%u: %u ports for %u calls, "
                        "need at least 2 per call (TAD_RTP_PORTS or "
                        "node.rtp_ports)", s->rtp_min, s->rtp_max, ports,
                        s->max_calls);
    }
    if (s->control_url[0] && strncmp(s->control_url, "ws://", 5) != 0 &&
        strncmp(s->control_url, "wss://", 6) != 0)
        return fail(err, errlen, "TAD_CONTROL_URL=\"%s\": expected "
                    "ws://host:port/path or wss://host/path", s->control_url);
    if (s->control_ca[0] && access(s->control_ca, R_OK) != 0)
        return fail(err, errlen, "TAD_CONTROL_CA: cannot read %s",
                    s->control_ca);
    for (const char *c = s->node_token; *c; c++)    /* it goes into a header */
        if ((unsigned char)*c < 0x20 || *c == 0x7f)
            return fail(err, errlen, "TAD_NODE_TOKEN: a control character in it");
    for (const char *c = s->node_id; *c; c++)       /* so does this */
        if ((unsigned char)*c < 0x20 || *c == 0x7f)
            return fail(err, errlen, "TAD_NODE_ID: a control character in it");
    if (s->files_remote && !s->control_url[0])
        return fail(err, errlen, "TAD_FILES=remote (or node.files) needs "
                    "TAD_CONTROL_URL");
    return 0;
}
