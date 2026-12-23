/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/* Log format. See log.h. */
#include <ctype.h>
#include <string.h>
#include <time.h>
#include <sys/time.h>

#include <pj/log.h>

#include "log.h"

int tad_log_format(const char *name)
{
    if (strcmp(name, "text") == 0)
        return TAD_LOG_TEXT;
    if (strcmp(name, "json") == 0)
        return TAD_LOG_JSON;
    return -1;
}

/* pjlib levels to the names Go's log/slog uses */
static const char *level_name(int level)
{
    if (level <= 1)
        return "ERROR";
    if (level == 2)
        return "WARN";
    if (level == 3)
        return "INFO";
    return "DEBUG";
}

static void put_escaped(FILE *f, const char *s, size_t n)
{
    for (size_t i = 0; i < n; i++) {
        unsigned char c = (unsigned char)s[i];

        if (c == '"' || c == '\\') {
            putc('\\', f);
            putc(c, f);
        } else if (c == '\n') {
            fputs("\\n", f);
        } else if (c == '\t') {
            fputs("\\t", f);
        } else if (c == '\r') {
            fputs("\\r", f);
        } else if (c < 0x20 || c == 0x7f) {
            fprintf(f, "\\u%04x", c);
        } else {
            putc(c, f);
        }
    }
}

/* A call's uuid at the start of the message ("<uuid>: ..."), as the
 * node's own messages put it: its length, or 0. */
static size_t uuid_at(const char *s, size_t n)
{
    if (n < 36 || (n > 36 && s[36] != ':' && s[36] != ' '))
        return 0;
    for (size_t i = 0; i < 36; i++) {
        if (i == 8 || i == 13 || i == 18 || i == 23) {
            if (s[i] != '-')
                return 0;
        } else if (!isxdigit((unsigned char)s[i])) {
            return 0;
        }
    }
    return 36;
}

void tad_log_json_write(FILE *f, int level, const char *data, int len)
{
    enum { W = PJ_LOG_SENDER_WIDTH };
    const char *src = data, *msg = data;
    size_t src_len = 0, msg_len, n = len > 0 ? (size_t)len : 0;
    struct timeval tv;
    struct tm tm;
    char ts[32];
    size_t call;

    /* the sender, right-aligned in W columns, then a space (pjsua_dump
     * turns the decoration off for its lines) */
    if ((pj_log_get_decor() & PJ_LOG_HAS_SENDER) && n > W && data[W] == ' ') {
        while (src_len < W && *src == ' ')
            src++, src_len++;
        src_len = W - src_len;
        msg = data + W + 1;
    }
    msg_len = n - (size_t)(msg - data);
    while (msg_len && (msg[msg_len - 1] == '\n' || msg[msg_len - 1] == '\r'))
        msg_len--;

    gettimeofday(&tv, NULL);
    gmtime_r(&tv.tv_sec, &tm);
    strftime(ts, sizeof(ts), "%Y-%m-%dT%H:%M:%S", &tm);

    flockfile(f);
    fprintf(f, "{\"time\":\"%s.%03dZ\",\"level\":\"%s\",\"app\":\"node\"", ts,
            (int)(tv.tv_usec / 1000), level_name(level));
    if (src_len) {
        fputs(",\"src\":\"", f);
        put_escaped(f, src, src_len);
        putc('"', f);
    }
    call = uuid_at(msg, msg_len);
    if (call) {
        fputs(",\"call\":\"", f);
        put_escaped(f, msg, call);
        putc('"', f);
    }
    fputs(",\"msg\":\"", f);
    put_escaped(f, msg, msg_len);
    fputs("\"}\n", f);
    fflush(f);
    funlockfile(f);
}

static void json_writer(int level, const char *data, int len)
{
    tad_log_json_write(stdout, level, data, len);
}

static int format_in_use = TAD_LOG_TEXT;

void tad_log_use(int format)
{
    format_in_use = format;
    if (format == TAD_LOG_JSON) {
        pj_log_set_decor(PJ_LOG_HAS_SENDER);
        pj_log_set_log_func(&json_writer);
    }
}

void (*tad_log_writer(void))(int level, const char *data, int len)
{
    return format_in_use == TAD_LOG_JSON ? &json_writer : NULL;
}
