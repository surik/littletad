/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/* Call scenarios: parsing and checking. See docs/scenario.md. */
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "scenario.h"
#include "tz.h"

typedef struct {
    scenario_t *sc;
    char       *err;
    size_t      errlen;
    int         failed;
} ctx_t;

static void fail(ctx_t *c, const char *path, const char *field,
                 const char *what)
{
    if (c->failed)
        return;
    c->failed = 1;
    if (field)
        snprintf(c->err, c->errlen, "%s.%s: %s", path, field, what);
    else
        snprintf(c->err, c->errlen, "%s: %s", path, what);
}

/* ---- masks and variables ----------------------------------------------- */

static int is_key(char k)
{
    return k && strchr("0123456789*#ABCD", k) != NULL;
}

int sc_mask_valid(const char *mask)
{
    size_t n = strlen(mask);

    if (n == 0 || n > SC_KEYS_MAX)
        return 0;
    for (size_t i = 0; i < n; i++) {
        if (mask[i] == '%' && i == n - 1)
            continue;
        if (mask[i] != '?' && !is_key(mask[i]))
            return 0;
    }
    return 1;
}

int sc_mask_match(const char *mask, const char *input)
{
    for (; *mask; mask++, input++) {
        if (*mask == '%')
            return 1;
        if (*input == '\0' || (*mask != '?' && *mask != *input))
            return 0;
    }
    return *input == '\0';
}

int sc_mask_can_grow(const char *mask, const char *input)
{
    for (; *mask; mask++, input++) {
        if (*mask == '%' || *input == '\0')
            return 1;
        if (*mask != '?' && *mask != *input)
            return 0;
    }
    return 0;
}

static int name_char(char ch)
{
    return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') ||
           (ch >= '0' && ch <= '9') || ch == '_' || ch == '-' || ch == '.';
}

/* Length of the variable name after "${", or 0 if it is not one. */
static size_t var_name(const char *p)
{
    size_t n = 0;

    while (name_char(p[n]))
        n++;
    return (n > 0 && n <= SC_ID_MAX && p[n] == '}') ? n : 0;
}

void sc_expand(const char *text, sc_lookup_t lookup, void *user,
               char *out, size_t size)
{
    size_t o = 0;

    if (size == 0)
        return;
    while (*text && o + 1 < size) {
        size_t n;
        if (text[0] == '$' && text[1] == '{' && (n = var_name(text + 2))) {
            char name[SC_ID_MAX + 1];
            const char *v;
            memcpy(name, text + 2, n);
            name[n] = '\0';
            v = lookup ? lookup(user, name) : NULL;
            for (; v && *v && o + 1 < size; v++)
                out[o++] = *v;
            text += n + 3;
        } else {
            out[o++] = *text++;
        }
    }
    out[o] = '\0';
}

/* Check the ${...} in s; note the headers it names. */
static void check_vars(ctx_t *c, const char *s, const char *path,
                       const char *field)
{
    for (const char *p = strstr(s, "${"); p; p = strstr(p + 2, "${")) {
        size_t n = var_name(p + 2);
        scenario_t *sc = c->sc;
        char name[SC_ID_MAX + 1];
        unsigned i;

        if (n == 0) {
            fail(c, path, field, "bad variable (${name}, name: letters, "
                 "digits, _ - .; at most 31)");
            return;
        }
        if (n <= 7 || strncmp(p + 2, "header.", 7) != 0)
            continue;
        memcpy(name, p + 9, n - 7);
        name[n - 7] = '\0';
        for (i = 0; i < sc->header_count; i++)
            if (strcmp(sc->headers[i], name) == 0)
                break;
        if (i < sc->header_count)
            continue;
        if (sc->header_count == SC_HEADERS_MAX) {
            fail(c, path, field, "too many headers named (at most 8)");
            return;
        }
        strcpy(sc->headers[sc->header_count++], name);
    }
}

/* ---- tones -------------------------------------------------------------- */

int sc_tone_parse(const cJSON *v, pjmedia_tone_desc *t)
{
    static const struct { const char *name; short on, off; } named[] = {
        { "ringback", 1000, 4000 },
        { "busy", 480, 480 },
        { "congestion", 240, 240 },
    };

    memset(t, 0, sizeof(*t));
    if (cJSON_IsString(v)) {
        for (unsigned i = 0; i < sizeof(named) / sizeof(named[0]); i++) {
            if (strcmp(v->valuestring, named[i].name) == 0) {
                t->freq1 = t->freq2 = 425;
                t->on_msec = named[i].on;
                t->off_msec = named[i].off;
                return 0;
            }
        }
        return -1;
    }
    if (cJSON_IsObject(v)) {
        const cJSON *fr = cJSON_GetObjectItemCaseSensitive(v, "freq");
        const cJSON *on = cJSON_GetObjectItemCaseSensitive(v, "on_ms");
        const cJSON *off = cJSON_GetObjectItemCaseSensitive(v, "off_ms");
        const cJSON *f1, *f2;

        if (!cJSON_IsArray(fr) || cJSON_GetArraySize(fr) < 1 ||
            cJSON_GetArraySize(fr) > 2 || !cJSON_IsNumber(on) ||
            !cJSON_IsNumber(off))
            return -1;
        f1 = cJSON_GetArrayItem(fr, 0);
        f2 = cJSON_GetArrayItem(fr, 1);
        if (!cJSON_IsNumber(f1) || f1->valueint < 1 || f1->valueint > 4000 ||
            (f2 && (!cJSON_IsNumber(f2) || f2->valueint < 0 ||
                    f2->valueint > 4000)) ||
            on->valueint < 1 || on->valueint > 30000 ||
            off->valueint < 0 || off->valueint > 30000)
            return -1;
        t->freq1 = (short)f1->valueint;
        t->freq2 = (short)(f2 && f2->valueint > 0 ? f2->valueint : f1->valueint);
        t->on_msec = (short)on->valueint;
        t->off_msec = (short)off->valueint;
        return 0;
    }
    return -1;
}

/* ---- fields --------------------------------------------------------------- */

static const char *keep(ctx_t *c, const char *s)
{
    scenario_t *sc = c->sc;
    size_t n = strlen(s) + 1;
    char *p;

    if (sc->strings_used + n > sc->strings_size)
        return "";                      /* cannot happen: sized to the text */
    p = sc->strings + sc->strings_used;
    memcpy(p, s, n);
    sc->strings_used += n;
    return p;
}

static const cJSON *item(const cJSON *o, const char *field)
{
    return cJSON_GetObjectItemCaseSensitive(o, field);
}

static int find_id(const scenario_t *sc, const char *id)
{
    for (unsigned i = 0; i < sc->count; i++)
        if (strcmp(sc->blocks[i].id, id) == 0)
            return (int)i;
    return -1;
}

/* A block id in field: -1 when absent (and allowed). */
static int target(ctx_t *c, const cJSON *o, const char *field,
                  const char *path, int required)
{
    const cJSON *v = item(o, field);
    int i;

    if (v == NULL) {
        if (required)
            fail(c, path, field, "required");
        return -1;
    }
    if (!cJSON_IsString(v)) {
        fail(c, path, field, "a block id");
        return -1;
    }
    i = find_id(c->sc, v->valuestring);
    if (i < 0) {
        char what[80];
        snprintf(what, sizeof(what), "no block \"%.40s\"", v->valuestring);
        fail(c, path, field, what);
    }
    return i;
}

static unsigned number(ctx_t *c, const cJSON *o, const char *field,
                       const char *path, unsigned lo, unsigned hi,
                       unsigned def)
{
    const cJSON *v = item(o, field);
    char what[48];

    if (v == NULL)
        return def;
    if (cJSON_IsNumber(v) && v->valuedouble == (double)v->valueint &&
        v->valueint >= (int)lo && v->valueint <= (int)hi)
        return (unsigned)v->valueint;
    snprintf(what, sizeof(what), "a whole number %u..%u", lo, hi);
    fail(c, path, field, what);
    return def;
}

static int flag(ctx_t *c, const cJSON *o, const char *field, const char *path)
{
    const cJSON *v = item(o, field);

    if (v == NULL)
        return 0;
    if (!cJSON_IsBool(v))
        fail(c, path, field, "true or false");
    return cJSON_IsTrue(v);
}

static const char *text(ctx_t *c, const cJSON *o, const char *field,
                        const char *path, int required)
{
    const cJSON *v = item(o, field);

    if (v == NULL) {
        if (required)
            fail(c, path, field, "required");
        return NULL;
    }
    if (!cJSON_IsString(v) || v->valuestring[0] == '\0' ||
        strlen(v->valuestring) > 255) {
        fail(c, path, field, "a non-empty string (at most 255)");
        return NULL;
    }
    check_vars(c, v->valuestring, path, field);
    return keep(c, v->valuestring);
}

static void files(ctx_t *c, const cJSON *v, const char *path,
                  const char *field, sc_play_t *p)
{
    char where[96];
    const cJSON *f;

    if (!cJSON_IsArray(v) || cJSON_GetArraySize(v) < 1 ||
        cJSON_GetArraySize(v) > SC_FILES_MAX) {
        fail(c, path, field, "a list of 1..16 file names");
        return;
    }
    snprintf(where, sizeof(where), "%s.%s", path, field);
    cJSON_ArrayForEach(f, v) {
        if (!cJSON_IsString(f) || f->valuestring[0] == '\0' ||
            strlen(f->valuestring) > 255) {
            fail(c, where, NULL, "file names are non-empty strings");
            return;
        }
        check_vars(c, f->valuestring, where, NULL);
        p->files[p->count++] = keep(c, f->valuestring);
    }
}

/* Only these fields (and type, name, ui) are allowed in o. */
static void only(ctx_t *c, const cJSON *o, const char *path,
                 const char *const allowed[])
{
    const cJSON *f;

    cJSON_ArrayForEach(f, o) {
        int ok = !strcmp(f->string, "type") || !strcmp(f->string, "name") ||
                 !strcmp(f->string, "ui");
        for (unsigned i = 0; !ok && allowed[i]; i++)
            ok = !strcmp(f->string, allowed[i]);
        if (!ok)
            fail(c, path, f->string, "unknown field");
    }
}

/* Fields of objects inside blocks (prompt, invalid, silence, options). */
static void only_in(ctx_t *c, const cJSON *o, const char *path,
                    const char *const allowed[])
{
    const cJSON *f;

    cJSON_ArrayForEach(f, o) {
        int ok = 0;
        for (unsigned i = 0; !ok && allowed[i]; i++)
            ok = !strcmp(f->string, allowed[i]);
        if (!ok)
            fail(c, path, f->string, "unknown field");
    }
}

static int id_valid(const char *id)
{
    size_t n = strlen(id);

    return n > 0 && n <= SC_ID_MAX &&
           strspn(id, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-") == n;
}

/* ---- blocks --------------------------------------------------------------- */

static void prompt(ctx_t *c, const cJSON *b, const char *path, sc_play_t *p)
{
    static const char *const fields[] = { "files", "loop", NULL };
    const cJSON *v = item(b, "prompt");
    char where[96];

    if (v == NULL)
        return;
    snprintf(where, sizeof(where), "%s.prompt", path);
    if (!cJSON_IsObject(v)) {
        fail(c, path, "prompt", "{\"files\": [...], \"loop\": false}");
        return;
    }
    only_in(c, v, where, fields);
    files(c, item(v, "files"), where, "files", p);
    p->loop = flag(c, v, "loop", where);
}

/* prompt, invalid, attempts (if not given: attempts), exhausted, silence:
 * shared by menu, input and a room by PIN */
static void collect_common(ctx_t *c, const cJSON *b, const char *path,
                           sc_block_t *blk, unsigned attempts)
{
    static const char *const inv_fields[] = { "files", "next", NULL };
    static const char *const sil_fields[] = { "s", "next", NULL };
    const cJSON *v;
    char where[96];

    prompt(c, b, path, &blk->play);
    blk->invalid_next = -1;
    v = item(b, "invalid");
    if (v) {
        snprintf(where, sizeof(where), "%s.invalid", path);
        if (!cJSON_IsObject(v)) {
            fail(c, path, "invalid", "{\"files\": [...], \"next\": block}");
        } else {
            only_in(c, v, where, inv_fields);
            if (item(v, "files"))
                files(c, item(v, "files"), where, "files", &blk->invalid_play);
            blk->invalid_next = target(c, v, "next", where, 0);
        }
    }
    blk->attempts = number(c, b, "attempts", path, 0, 100, attempts);
    blk->exhausted = target(c, b, "exhausted", path, 0);
    if (item(b, "exhausted") && blk->attempts == 0)
        fail(c, path, "exhausted", "needs attempts");
    blk->silence_next = -1;
    v = item(b, "silence");
    if (v) {
        snprintf(where, sizeof(where), "%s.silence", path);
        if (!cJSON_IsObject(v)) {
            fail(c, path, "silence", "{\"s\": seconds, \"next\": block}");
        } else {
            only_in(c, v, where, sil_fields);
            if (item(v, "s") == NULL)
                fail(c, where, "s", "required");
            blk->silence_s = number(c, v, "s", where, 1, 3600, 0);
            blk->silence_next = target(c, v, "next", where, 0);
        }
    }
}

static void parse_menu(ctx_t *c, const cJSON *b, const char *path,
                       sc_block_t *blk)
{
    static const char *const fields[] = { "prompt", "options", "invalid",
        "attempts", "exhausted", "silence", NULL };
    static const char *const opt_fields[] = { "keys", "next", NULL };
    const cJSON *opts = item(b, "options"), *o;
    unsigned n = 0;

    only(c, b, path, fields);
    collect_common(c, b, path, blk, 0);
    if (!cJSON_IsArray(opts) || cJSON_GetArraySize(opts) < 1 ||
        cJSON_GetArraySize(opts) > SC_OPTIONS_MAX) {
        fail(c, path, "options", "a list of 1..32 options");
        return;
    }
    blk->options = calloc((size_t)cJSON_GetArraySize(opts), sizeof(sc_option_t));
    cJSON_ArrayForEach(o, opts) {
        char where[96];
        const cJSON *k = item(o, "keys");
        snprintf(where, sizeof(where), "%s.options[%u]", path, n);
        if (!cJSON_IsObject(o)) {
            fail(c, where, NULL, "{\"keys\": \"1\", \"next\": block}");
            return;
        }
        only_in(c, o, where, opt_fields);
        if (!cJSON_IsString(k) || !sc_mask_valid(k->valuestring))
            fail(c, where, "keys", "invalid mask");
        else
            strcpy(blk->options[n].keys, k->valuestring);
        blk->options[n].next = target(c, o, "next", where, 1);
        n++;
    }
    blk->option_count = n;
}

/* input: the values it takes, each one that could be typed */
static void parse_accept(ctx_t *c, const cJSON *b, const char *path,
                         sc_block_t *blk)
{
    const cJSON *list = item(b, "accept"), *v;
    unsigned n = 0;

    if (list == NULL)
        return;
    if (!cJSON_IsArray(list) || cJSON_GetArraySize(list) < 1 ||
        cJSON_GetArraySize(list) > SC_ACCEPT_MAX) {
        fail(c, path, "accept", "a list of 1..32 inputs");
        return;
    }
    blk->accept = calloc((size_t)cJSON_GetArraySize(list), sizeof(*blk->accept));
    cJSON_ArrayForEach(v, list) {
        const char *s = cJSON_IsString(v) ? v->valuestring : "";
        size_t len = strlen(s);
        char where[32];

        snprintf(where, sizeof(where), "accept[%u]", n);
        if (len == 0 || len > SC_KEYS_MAX ||
            strspn(s, "0123456789*#ABCD") != len) {
            fail(c, path, where, "keys, such as \"1234\"");
            return;
        }
        if (blk->until ? len > blk->max || strchr(s, blk->until) != NULL
                       : !sc_mask_match(blk->mask, s)) {
            fail(c, path, where, "cannot be typed here (digits, mask, until)");
            return;
        }
        strcpy(blk->accept[n++], s);
    }
    blk->accept_count = n;
}

static void parse_input(ctx_t *c, const cJSON *b, const char *path,
                        sc_block_t *blk)
{
    static const char *const fields[] = { "prompt", "digits", "mask", "until",
        "max", "accept", "save_as", "next", "invalid", "attempts",
        "exhausted", "silence", NULL };
    const cJSON *v;
    int ways = !!item(b, "digits") + !!item(b, "mask") + !!item(b, "until");

    only(c, b, path, fields);
    collect_common(c, b, path, blk, 0);
    if (ways != 1)
        fail(c, path, NULL, "needs exactly one of digits, mask, until");
    blk->digits = number(c, b, "digits", path, 1, SC_KEYS_MAX, 0);
    v = item(b, "mask");
    if (v) {
        if (!cJSON_IsString(v) || !sc_mask_valid(v->valuestring))
            fail(c, path, "mask", "invalid mask");
        else
            strcpy(blk->mask, v->valuestring);
    }
    v = item(b, "until");
    if (v) {
        if (!cJSON_IsString(v) || (strcmp(v->valuestring, "#") &&
                                   strcmp(v->valuestring, "*")))
            fail(c, path, "until", "\"#\" or \"*\"");
        else
            blk->until = v->valuestring[0];
    }
    if (item(b, "max") && !blk->until)
        fail(c, path, "max", "only with until");
    blk->max = number(c, b, "max", path, 1, SC_KEYS_MAX, SC_KEYS_MAX);
    if (blk->digits) {
        /* a fixed length is a mask of ? */
        memset(blk->mask, '?', blk->digits);
        blk->mask[blk->digits] = '\0';
    }
    parse_accept(c, b, path, blk);
    strcpy(blk->save_as, "digits");
    v = item(b, "save_as");
    if (v) {
        if (!cJSON_IsString(v) || v->valuestring[0] == '\0' ||
            strlen(v->valuestring) > SC_ID_MAX ||
            strspn(v->valuestring, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-")
                != strlen(v->valuestring))
            fail(c, path, "save_as", "a name: letters, digits, _ -; at most 31");
        else
            strcpy(blk->save_as, v->valuestring);
    }
    blk->next = target(c, b, "next", path, 1);
}

static void parse_record(ctx_t *c, const cJSON *b, const char *path,
                         sc_block_t *blk)
{
    static const char *const fields[] = { "prompt", "mailbox", "beep", "until",
        "max_s", "min_s", "silence_s", "max_messages", "next", "empty",
        "full", NULL };
    const cJSON *v;

    only(c, b, path, fields);
    prompt(c, b, path, &blk->play);
    if (blk->play.loop)
        fail(c, path, "prompt.loop", "a greeting ends, it cannot loop");
    strcpy(blk->mailbox, "main");
    v = item(b, "mailbox");
    if (v) {
        if (!cJSON_IsString(v) || !id_valid(v->valuestring))
            fail(c, path, "mailbox", "a name: letters, digits, _ -; at most 31");
        else
            strcpy(blk->mailbox, v->valuestring);
    }
    blk->beep = item(b, "beep") ? flag(c, b, "beep", path) : 1;
    blk->until = '#';
    v = item(b, "until");
    if (v) {
        if (!cJSON_IsString(v) || (strcmp(v->valuestring, "#") &&
                                   strcmp(v->valuestring, "*")))
            fail(c, path, "until", "\"#\" or \"*\"");
        else
            blk->until = v->valuestring[0];
    }
    blk->max_s = number(c, b, "max_s", path, 1, 600, 120);
    blk->min_s = number(c, b, "min_s", path, 0, 60, 0);
    blk->silence_s = number(c, b, "silence_s", path, 0, 60, 5);
    blk->max_messages = number(c, b, "max_messages", path, 1, 1000, 100);
    blk->next = target(c, b, "next", path, 0);
    blk->empty = target(c, b, "empty", path, 0);
    blk->full = target(c, b, "full", path, 0);
}

/* the rooms whose PINs are taken */
static void parse_rooms(ctx_t *c, const cJSON *b, const char *path,
                        sc_block_t *blk)
{
    const cJSON *list = item(b, "rooms"), *v;
    unsigned n = 0;

    if (list == NULL)
        return;
    if (!cJSON_IsArray(list) || cJSON_GetArraySize(list) < 1 ||
        cJSON_GetArraySize(list) > SC_ROOMS_MAX) {
        fail(c, path, "rooms", "a list of 1..256 rooms");
        return;
    }
    blk->rooms = calloc((size_t)cJSON_GetArraySize(list), sizeof(*blk->rooms));
    cJSON_ArrayForEach(v, list) {
        const char *s = cJSON_IsString(v) ? v->valuestring : "";
        char where[32];

        if (s[0] == '\0' || strlen(s) >= sizeof(*blk->rooms)) {
            snprintf(where, sizeof(where), "rooms[%u]", n);
            fail(c, path, where, "the id of a room");
            return;
        }
        strcpy(blk->rooms[n++], s);
    }
    blk->room_count = n;
}

static void parse_room(ctx_t *c, const cJSON *b, const char *path,
                       sc_block_t *blk)
{
    static const char *const fields[] = { "by_pin", "room", "role", "muted",
        "max_participants", "announce", "full", NULL };
    /* the room of the PIN says who may speak and how many there may be */
    static const char *const pin_fields[] = { "by_pin", "rooms", "prompt",
        "invalid", "attempts", "exhausted", "silence", "muted", "announce", "full", NULL };
    const cJSON *v;

    blk->by_pin = flag(c, b, "by_pin", path);
    if (blk->by_pin) {
        only(c, b, path, pin_fields);
        collect_common(c, b, path, blk, SC_PIN_ATTEMPTS);
        parse_rooms(c, b, path, blk);
    } else {
        only(c, b, path, fields);
        blk->room = text(c, b, "room", path, 1);
    }
    v = item(b, "role");
    if (v && (!cJSON_IsString(v) || (strcmp(v->valuestring, "speaker") &&
                                     strcmp(v->valuestring, "listener"))))
        fail(c, path, "role", "speaker or listener");
    blk->listener = v && cJSON_IsString(v) &&
                    !strcmp(v->valuestring, "listener");
    blk->muted = flag(c, b, "muted", path);
    blk->max_participants = number(c, b, "max_participants", path, 1, 1000, 0);
    if (item(b, "announce"))
        files(c, item(b, "announce"), path, "announce", &blk->announce);
    blk->full = target(c, b, "full", path, 0);
}

/* "HH:MM-HH:MM", 00:00 to 24:00, from before to */
static int span_parse(const char *s, sc_span_t *sp)
{
    int h1, m1, h2, m2;
    char tail;

    if (strlen(s) != 11 || s[2] != ':' || s[5] != '-' || s[8] != ':' ||
        sscanf(s, "%2d:%2d-%2d:%2d%c", &h1, &m1, &h2, &m2, &tail) != 4 ||
        strspn(s, "0123456789:-") != 11)
        return -1;
    if (h1 > 23 || m1 > 59 || h2 > 24 || m2 > 59 || (h2 == 24 && m2 != 0))
        return -1;
    sp->from = (unsigned short)(h1 * 60 + m1);
    sp->to = (unsigned short)(h2 * 60 + m2);
    return sp->from < sp->to ? 0 : -1;
}

/* "YYYY-MM-DD", or "MM-DD" for every year */
static int date_parse(const char *s, sc_date_t *d)
{
    static const int days[] = { 31, 29, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31 };
    int y = 0, m, dd;
    size_t n = strlen(s);

    if (strspn(s, "0123456789-") != n)
        return -1;
    if (n == 10 && s[4] == '-' && s[7] == '-')
        sscanf(s, "%4d-%2d-%2d", &y, &m, &dd);
    else if (n == 5 && s[2] == '-')
        sscanf(s, "%2d-%2d", &m, &dd);
    else
        return -1;
    if ((n == 10 && (y < 1970 || y > 9999)) || m < 1 || m > 12 || dd < 1 ||
        dd > days[m - 1])
        return -1;
    if (y && m == 2 && dd == 29 && !((y % 4 == 0 && y % 100 != 0) || y % 400 == 0))
        return -1;
    d->year = (short)y;
    d->month = (unsigned char)m;
    d->day = (unsigned char)dd;
    return 0;
}

static void parse_hours(ctx_t *c, const cJSON *b, const char *path,
                        sc_block_t *blk)
{
    static const char *const days[] = { "sun", "mon", "tue", "wed", "thu",
                                        "fri", "sat" };
    const cJSON *zone = item(b, "timezone"), *week = item(b, "week");
    const cJSON *hol = item(b, "holidays"), *d, *v;
    sc_hours_t *h;
    char where[96], tzerr[400];

    blk->hours = h = calloc(1, sizeof(*h));
    if (!cJSON_IsString(zone)) {
        fail(c, path, "timezone", "required: a time zone such as Europe/Berlin");
        return;
    }
    h->tz = tz_load(zone->valuestring, tzerr, sizeof(tzerr));
    if (h->tz == NULL) {
        fail(c, path, "timezone", tzerr);
        return;
    }
    if (!cJSON_IsObject(week)) {
        fail(c, path, "week", "required: an object of weekdays (mon..sun) "
             "with their open hours");
        return;
    }
    cJSON_ArrayForEach(d, week) {
        int w = -1;

        for (int k = 0; k < 7; k++)
            if (!strcmp(d->string, days[k]))
                w = k;
        snprintf(where, sizeof(where), "%s.week", path);
        if (w < 0) {
            fail(c, where, d->string, "not a weekday: mon, tue, wed, thu, fri, sat, sun");
            return;
        }
        if (!cJSON_IsArray(d) || cJSON_GetArraySize(d) > SC_SPANS_MAX) {
            fail(c, where, d->string, "a list of up to 8 spans like \"09:00-17:00\"");
            return;
        }
        h->spans[w] = 0;
        cJSON_ArrayForEach(v, d) {
            if (!cJSON_IsString(v) ||
                span_parse(v->valuestring, &h->week[w][h->spans[w]]) != 0) {
                snprintf(where, sizeof(where), "%s.week.%s[%u]", path, d->string,
                         h->spans[w]);
                fail(c, where, NULL, "a span like \"09:00-17:00\" (to 24:00 at "
                     "most, from before to)");
                return;
            }
            h->spans[w]++;
        }
    }
    if (hol) {
        if (!cJSON_IsArray(hol) || cJSON_GetArraySize(hol) > SC_HOLIDAYS_MAX) {
            fail(c, path, "holidays", "a list of up to 64 dates");
            return;
        }
        cJSON_ArrayForEach(v, hol) {
            if (!cJSON_IsString(v) ||
                date_parse(v->valuestring, &h->holidays[h->holiday_count]) != 0) {
                snprintf(where, sizeof(where), "%s.holidays[%u]", path,
                         h->holiday_count);
                fail(c, where, NULL, "a date: \"2026-12-24\", or \"12-25\" for "
                     "every year");
                return;
            }
            h->holiday_count++;
        }
    }
    blk->next = target(c, b, "open", path, 1);
    blk->closed = target(c, b, "closed", path, 1);
    blk->holiday = target(c, b, "holiday", path, 0);
}

int sc_hours_next(const sc_block_t *b, time_t now)
{
    const sc_hours_t *h = b->hours;
    tz_local_t l;

    tz_local(h->tz, now, &l);
    for (unsigned i = 0; i < h->holiday_count; i++) {
        const sc_date_t *d = &h->holidays[i];
        if ((d->year == 0 || d->year == l.year) && d->month == l.month &&
            d->day == l.day)
            return b->holiday >= 0 ? b->holiday : b->closed;
    }
    for (unsigned i = 0; i < h->spans[l.wday]; i++)
        if (l.minute >= h->week[l.wday][i].from && l.minute < h->week[l.wday][i].to)
            return b->next;
    return b->closed;
}

/* An hours block decides at once, so hours blocks that send a call round
 * to each other would never stop: refuse such a ring. */
static int hours_ring(const scenario_t *sc, int i, char *state)
{
    const sc_block_t *b = &sc->blocks[i];
    int to[3] = { b->next, b->closed, b->holiday };

    if (state[i] == 1)
        return 1;
    if (state[i] == 2)
        return 0;
    state[i] = 1;
    for (int k = 0; k < 3; k++)
        if (to[k] >= 0 && sc->blocks[to[k]].type == SC_HOURS &&
            hours_ring(sc, to[k], state))
            return 1;
    state[i] = 2;
    return 0;
}

static void parse_block(ctx_t *c, const cJSON *b, sc_block_t *blk)
{
    static const char *const f_answer[] = { "ring_s", "pause_ms", "next", NULL };
    static const char *const f_message[] = { "files", "loop", "next", NULL };
    static const char *const f_tone[] = { "tone", "s", "next", "any_key", NULL };
    static const char *const f_dial[] = { "uri", "timeout_s", "play_to_callee",
        "failed", NULL };
    static const char *const f_transfer[] = { "uri", NULL };
    static const char *const f_wait[] = { "s", "next", NULL };
    static const char *const f_hangup[] = { "code", NULL };
    static const char *const f_hours[] = { "timezone", "week", "holidays",
        "open", "closed", "holiday", NULL };
    char path[64];
    const cJSON *t = item(b, "type"), *v;
    const char *type;

    snprintf(path, sizeof(path), "blocks.%s", blk->id);
    blk->next = blk->exhausted = blk->silence_next = blk->invalid_next = -1;
    blk->any_key = blk->full = blk->failed = -1;
    blk->closed = blk->holiday = blk->empty = -1;
    if (!cJSON_IsObject(b)) {
        fail(c, path, NULL, "a block is an object");
        return;
    }
    if (!cJSON_IsString(t)) {
        fail(c, path, "type", "required");
        return;
    }
    v = item(b, "name");
    if (v && !cJSON_IsString(v))
        fail(c, path, "name", "a string");
    type = t->valuestring;

    if (!strcmp(type, "answer")) {
        blk->type = SC_ANSWER;
        only(c, b, path, f_answer);
        blk->ring_s = number(c, b, "ring_s", path, 0, 60, 0);
        blk->pause_ms = number(c, b, "pause_ms", path, 0, 5000,
                               SC_ANSWER_PAUSE_MS);
        blk->next = target(c, b, "next", path, 1);
    } else if (!strcmp(type, "message")) {
        blk->type = SC_MESSAGE;
        only(c, b, path, f_message);
        files(c, item(b, "files"), path, "files", &blk->play);
        blk->play.loop = flag(c, b, "loop", path);
        blk->next = target(c, b, "next", path, 0);
    } else if (!strcmp(type, "menu")) {
        blk->type = SC_MENU;
        parse_menu(c, b, path, blk);
    } else if (!strcmp(type, "input")) {
        blk->type = SC_INPUT;
        parse_input(c, b, path, blk);
    } else if (!strcmp(type, "tone")) {
        blk->type = SC_TONE;
        only(c, b, path, f_tone);
        if (sc_tone_parse(item(b, "tone"), &blk->tone) != 0)
            fail(c, path, "tone", "ringback, busy, congestion or "
                 "{\"freq\": [f1, f2], \"on_ms\": n, \"off_ms\": n}");
        blk->seconds = number(c, b, "s", path, 0, 3600, 0);
        blk->next = target(c, b, "next", path, 0);
        blk->any_key = target(c, b, "any_key", path, 0);
        if (blk->seconds && item(b, "next") == NULL)
            fail(c, path, "next", "required with s");
    } else if (!strcmp(type, "room")) {
        blk->type = SC_ROOM;
        parse_room(c, b, path, blk);
    } else if (!strcmp(type, "dial")) {
        blk->type = SC_DIAL;
        only(c, b, path, f_dial);
        blk->uri = text(c, b, "uri", path, 1);
        blk->timeout_s = number(c, b, "timeout_s", path, 1, 600, 60);
        if (item(b, "play_to_callee"))
            files(c, item(b, "play_to_callee"), path, "play_to_callee",
                  &blk->callee);
        blk->failed = target(c, b, "failed", path, 0);
    } else if (!strcmp(type, "transfer")) {
        blk->type = SC_TRANSFER;
        only(c, b, path, f_transfer);
        blk->uri = text(c, b, "uri", path, 1);
    } else if (!strcmp(type, "wait")) {
        blk->type = SC_WAIT;
        only(c, b, path, f_wait);
        if (item(b, "s") == NULL)
            fail(c, path, "s", "required");
        blk->seconds = number(c, b, "s", path, 1, 3600, 1);
        blk->next = target(c, b, "next", path, 1);
    } else if (!strcmp(type, "hangup")) {
        blk->type = SC_HANGUP;
        only(c, b, path, f_hangup);
        blk->code = (int)number(c, b, "code", path, 400, 699, 486);
    } else if (!strcmp(type, "hours")) {
        blk->type = SC_HOURS;
        only(c, b, path, f_hours);
        parse_hours(c, b, path, blk);
    } else if (!strcmp(type, "record")) {
        blk->type = SC_RECORD;
        parse_record(c, b, path, blk);
    } else {
        fail(c, path, "type", "answer, message, menu, input, tone, room, "
             "dial, transfer, wait, hangup, hours or record");
    }
}

/* ---- documents ------------------------------------------------------------ */

void scenario_free(scenario_t *sc)
{
    if (sc == NULL)
        return;
    for (unsigned i = 0; i < sc->count; i++) {
        free(sc->blocks[i].options);
        free(sc->blocks[i].accept);
        free(sc->blocks[i].rooms);
        if (sc->blocks[i].hours) {
            tz_free(sc->blocks[i].hours->tz);
            free(sc->blocks[i].hours);
        }
    }
    free(sc->blocks);
    free(sc->strings);
    free(sc->source);
    free(sc);
}

scenario_t *scenario_from_json(const cJSON *root, char *err, size_t errlen)
{
    ctx_t c = { NULL, err, errlen, 0 };
    const cJSON *blocks, *b, *f;
    char *printed;
    unsigned n = 0;

    if (!cJSON_IsObject(root)) {
        snprintf(err, errlen, "a scenario is a JSON object");
        return NULL;
    }
    c.sc = calloc(1, sizeof(scenario_t));
    printed = cJSON_PrintUnformatted(root);
    c.sc->source = printed ? printed : calloc(1, 1);
    c.sc->strings_size = strlen(c.sc->source) + 1;
    c.sc->strings = calloc(1, c.sc->strings_size);

    cJSON_ArrayForEach(f, root) {
        if (strcmp(f->string, "format") && strcmp(f->string, "start") &&
            strcmp(f->string, "blocks") && strcmp(f->string, "name") &&
            strcmp(f->string, "ui"))
            fail(&c, f->string, NULL, "unknown field");
    }
    f = item(root, "format");
    if (!cJSON_IsNumber(f) || f->valueint != 1)
        fail(&c, "format", NULL, "must be 1");
    blocks = item(root, "blocks");
    if (!cJSON_IsObject(blocks) || cJSON_GetArraySize(blocks) < 1 ||
        cJSON_GetArraySize(blocks) > SC_BLOCKS_MAX)
        fail(&c, "blocks", NULL, "an object of 1..256 blocks");
    if (c.failed)
        goto bad;

    c.sc->count = (unsigned)cJSON_GetArraySize(blocks);
    c.sc->blocks = calloc(c.sc->count, sizeof(sc_block_t));
    cJSON_ArrayForEach(b, blocks) {
        if (!id_valid(b->string)) {
            char what[96];
            snprintf(what, sizeof(what), "bad block id \"%.40s\" (letters, "
                     "digits, _ -; at most 31)", b->string);
            fail(&c, "blocks", NULL, what);
            goto bad;
        }
        if (find_id(c.sc, b->string) >= 0) {
            fail(&c, "blocks", b->string, "duplicate");
            goto bad;
        }
        strcpy(c.sc->blocks[n++].id, b->string);
    }
    n = 0;
    cJSON_ArrayForEach(b, blocks)
        parse_block(&c, b, &c.sc->blocks[n++]);
    if (c.failed)
        goto bad;
    {
        char *state = calloc(c.sc->count, 1);
        for (unsigned i = 0; i < c.sc->count && !c.failed; i++) {
            if (c.sc->blocks[i].type == SC_HOURS && hours_ring(c.sc, (int)i, state)) {
                char path[64];
                snprintf(path, sizeof(path), "blocks.%s", c.sc->blocks[i].id);
                fail(&c, path, NULL, "hours blocks lead back here without "
                     "anything in between");
            }
        }
        free(state);
        if (c.failed)
            goto bad;
    }

    f = item(root, "start");
    if (!cJSON_IsString(f)) {
        fail(&c, "start", NULL, "required: a block id");
        goto bad;
    }
    c.sc->start = find_id(c.sc, f->valuestring);
    if (c.sc->start < 0) {
        char what[80];
        snprintf(what, sizeof(what), "no block \"%.40s\"", f->valuestring);
        fail(&c, "start", NULL, what);
        goto bad;
    }
    return c.sc;

bad:
    scenario_free(c.sc);
    return NULL;
}

scenario_t *scenario_parse(const char *text, char *err, size_t errlen)
{
    const char *at = NULL;
    cJSON *root = cJSON_ParseWithOpts(text, &at, 1);
    scenario_t *sc;

    if (root == NULL) {
        int line = 1;
        for (const char *p = text; at && p < at; p++)
            line += *p == '\n';
        snprintf(err, errlen, "not valid JSON (line %d)", line);
        return NULL;
    }
    sc = scenario_from_json(root, err, errlen);
    cJSON_Delete(root);
    return sc;
}

scenario_t *scenario_load(const char *path, char *err, size_t errlen)
{
    FILE *f = fopen(path, "rb");
    char *buf;
    long size;
    scenario_t *sc;
    char inner[200];

    if (f == NULL) {
        snprintf(err, errlen, "%s: cannot be read", path);
        return NULL;
    }
    fseek(f, 0, SEEK_END);
    size = ftell(f);
    fseek(f, 0, SEEK_SET);
    if (size < 0 || size > 1024 * 1024) {
        fclose(f);
        snprintf(err, errlen, "%s: too large (at most 1 MiB)", path);
        return NULL;
    }
    buf = malloc((size_t)size + 1);
    size = (long)fread(buf, 1, (size_t)size, f);
    buf[size] = '\0';
    fclose(f);
    sc = scenario_parse(buf, inner, sizeof(inner));
    free(buf);
    if (sc == NULL)
        snprintf(err, errlen, "%s: %s", path, inner);
    return sc;
}

int scenario_find(const scenario_t *sc, const char *id)
{
    return find_id(sc, id);
}

static void mark(const scenario_t *sc, int i, char *seen)
{
    const sc_block_t *b;

    if (i < 0 || seen[i])
        return;
    seen[i] = 1;
    b = &sc->blocks[i];
    mark(sc, b->next, seen);
    mark(sc, b->invalid_next, seen);
    mark(sc, b->exhausted, seen);
    mark(sc, b->silence_next, seen);
    mark(sc, b->any_key, seen);
    mark(sc, b->full, seen);
    mark(sc, b->failed, seen);
    mark(sc, b->closed, seen);
    mark(sc, b->holiday, seen);
    mark(sc, b->empty, seen);
    for (unsigned k = 0; k < b->option_count; k++)
        mark(sc, b->options[k].next, seen);
}

unsigned scenario_unreachable(const scenario_t *sc, char *out, size_t size)
{
    char *seen = calloc(sc->count, 1);
    unsigned n = 0;
    size_t o = 0;

    if (size)
        out[0] = '\0';
    mark(sc, sc->start, seen);
    for (unsigned i = 0; i < sc->count; i++) {
        if (seen[i])
            continue;
        if (o < size)
            o += (size_t)snprintf(out + o, size - o, "%s%s", n ? ", " : "",
                                  sc->blocks[i].id);
        n++;
    }
    free(seen);
    return n;
}

const char *sc_type_name(sc_type_t type)
{
    static const char *const names[] = {
        "answer", "message", "menu", "input", "tone", "room", "dial",
        "transfer", "wait", "hangup", "hours", "record",
    };
    return (unsigned)type < PJ_ARRAY_SIZE(names) ? names[type] : "?";
}
