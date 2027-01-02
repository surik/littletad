/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/* Messages callers leave. See voicemail.h. */
#include <dirent.h>
#include <stdio.h>
#include <string.h>

#include "accounts.h"
#include "files.h"
#include "media.h"
#include "settings.h"
#include "voicemail.h"

#define THIS_FILE "voicemail.c"

/* A level of the conference bridge (0..127, logarithmic) that counts as
 * speech: about -44 dBFS on average over a frame, quiet speech on a phone.
 * Losing a message is worse than keeping an empty one. */
#define SPEECH_LEVEL 20
/* Less sound than this is a click, of a key or a handset. */
#define CLICK_MS     60

static pj_int64_t wall_ms(void)
{
    pj_time_val now;

    pj_gettimeofday(&now);
    return (pj_int64_t)now.sec * 1000 + now.msec;
}

static unsigned ticks_ms(void)
{
    pj_time_val t;

    pj_gettickcount(&t);
    return (unsigned)PJ_TIME_VAL_MSEC(t);
}

pj_bool_t voicemail_full(const char *mailbox, unsigned max)
{
    char dir[512];
    const struct dirent *e;
    unsigned n = files_in_mailbox(mailbox);     /* and those still here: */
    DIR *d;

    pj_ansi_snprintf(dir, sizeof(dir), "%s/voicemail/%s",
                     settings()->recordings_dir, mailbox);
    d = opendir(dir);
    if (d == NULL)
        return n >= max;                /* none here yet */
    while ((e = readdir(d)) != NULL) {
        size_t l = strlen(e->d_name);
        n += l > 5 && strcmp(e->d_name + l - 5, ".json") == 0;
    }
    closedir(d);
    return n >= max;
}

void voicemail_media(tad_session_t *s)
{
    pjsua_conf_port_id a = session_leg_port(s, TAD_LEG_A);

    if (s->message.recorder != PJSUA_INVALID_ID && a != PJSUA_INVALID_ID)
        pjsua_conf_connect(a, pjsua_recorder_get_conf_port(s->message.recorder));
}

int voicemail_start(tad_session_t *s, const char *mailbox, unsigned min_s)
{
    tad_message_t *m = &s->message;
    pjsua_call_info ci;
    char name[128];

    if (m->recorder != PJSUA_INVALID_ID || !session_leg_up(s, TAD_LEG_A))
        return -1;
    session_new_uuid(m->id);
    pj_ansi_strxcpy(m->mailbox, mailbox, sizeof(m->mailbox));
    pj_ansi_snprintf(name, sizeof(name), "voicemail/%s/%s", mailbox, m->id);
    if (tad_recorder_open(s->pool, name, &m->path, &m->recorder) != 0)
        return -1;
    m->from[0] = '\0';
    if (pjsua_call_get_info(s->leg[TAD_LEG_A].id, &ci) == PJ_SUCCESS)
        pj_ansi_snprintf(m->from, sizeof(m->from), "%.*s",
                         (int)ci.remote_info.slen, ci.remote_info.ptr);
    m->at_ms = wall_ms();
    m->started = m->voice_from = m->voice_to = ticks_ms();
    m->loud = m->peak = 0;
    m->min_ms = min_s * 1000;
    voicemail_media(s);
    return 0;
}

void voicemail_listen(tad_session_t *s, unsigned *running_ms,
                      unsigned *silent_ms)
{
    tad_message_t *m = &s->message;
    pjsua_conf_port_id a = session_leg_port(s, TAD_LEG_A);
    unsigned now = ticks_ms(), tx = 0, rx = 0;

    if (a != PJSUA_INVALID_ID &&
        pjsua_conf_get_signal_level(a, &tx, &rx) == PJ_SUCCESS) {
        if (rx > m->peak)
            m->peak = rx;
        if (rx >= SPEECH_LEVEL) {
            if (m->loud++ == 0)
                m->voice_from = now;
            m->voice_to = now;
        }
    }
    *running_ms = now - m->started;
    *silent_ms = now - m->voice_to;
}

static void add_text(cJSON *o, const char *name, const char *value)
{
    if (value[0])
        cJSON_AddStringToObject(o, name, value);
}

/* What goes into <id>.json, but for the length */
static cJSON *note_of(const tad_session_t *s)
{
    const tad_message_t *m = &s->message;
    cJSON *o = cJSON_CreateObject();

    cJSON_AddStringToObject(o, "id", m->id);
    cJSON_AddStringToObject(o, "mailbox", m->mailbox);
    cJSON_AddStringToObject(o, "call", s->uuid);
    add_text(o, "account", s->account ? s->account->id : "");
    add_text(o, "line", s->route.line);
    add_text(o, "caller", s->route.caller);
    add_text(o, "from", m->from);
    add_text(o, "called", s->route.called);
    cJSON_AddNumberToObject(o, "at", (double)m->at_ms);
    return o;
}

pj_bool_t voicemail_stop(tad_session_t *s)
{
    tad_message_t *m = &s->message;

    if (m->recorder == PJSUA_INVALID_ID)
        return PJ_FALSE;
    if (m->loud * VOICEMAIL_LISTEN_MS < CLICK_MS ||
        m->voice_to - m->voice_from < m->min_ms) {
        pjsua_recorder_destroy(m->recorder);
        m->recorder = PJSUA_INVALID_ID;
        remove(m->path.ptr);
        m->dropped = m->loud * VOICEMAIL_LISTEN_MS < CLICK_MS ? "silence"
                                                              : "short";
        PJ_LOG(3, (THIS_FILE, "%s: no message for %s: %u ms of sound in %u ms, "
                   "loudest %u (speech from %u)", s->uuid, m->mailbox,
                   m->loud * VOICEMAIL_LISTEN_MS, ticks_ms() - m->started,
                   m->peak, SPEECH_LEVEL));
        return PJ_FALSE;
    }
    PJ_LOG(3, (THIS_FILE, "%s: message for %s: %s", s->uuid, m->mailbox, m->id));
    m->kept = PJ_TRUE;
    tad_recorder_close(&m->recorder, &m->path, m->id, s->uuid, NULL, note_of(s));
    return PJ_TRUE;
}
