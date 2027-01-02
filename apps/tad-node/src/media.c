/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/* Media API: primitives on a call. See media.h. */
#include <errno.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>
#include <sys/stat.h>
#include <unistd.h>
#include <pjsua-lib/pjsua.h>

#include "files.h"
#include "node.h"
#include "remote.h"
#include "session.h"
#include "settings.h"
#include "headers.h"
#include "room.h"

#define A(s) ((s)->leg[TAD_LEG_A].id)

void tad_emit(tad_session_t *s, const tad_event_t *ev)
{
    /* first, so the control plane sees the event before what the
     * scenario does about it */
    if (s->ctl != &remote_controller)
        remote_observe(s, ev);
    if (s->ctl && s->ctl->on_event)
        s->ctl->on_event(s, ev);
}

/* ---- call control ------------------------------------------------------ */

int tad_answer(tad_session_t *s, int code)
{
    if (!session_leg_up(s, TAD_LEG_A))
        return 1;
    return pjsua_call_answer(A(s), (unsigned)code, NULL, NULL) != PJ_SUCCESS;
}

void tad_hangup(tad_session_t *s)
{
    PJ_LOG(4, (TAD_NAME, "%s: hangup requested", s->uuid));
    s->local_end = PJ_TRUE;
    session_leg_end(s, TAD_LEG_A, 0);
    session_leg_end(s, TAD_LEG_B, 0);
}

int tad_reject(tad_session_t *s, int code)
{
    if (!session_leg_up(s, TAD_LEG_A) || code < 400 || code > 699 ||
        s->leg[TAD_LEG_A].state == TAD_LEG_ACTIVE)
        return 1;
    s->local_end = PJ_TRUE;
    session_leg_end(s, TAD_LEG_A, (unsigned)code);
    return 0;
}

int tad_transfer(tad_session_t *s, const char *uri)
{
    pj_str_t dst = pj_str((char *)uri);

    if (!session_leg_up(s, TAD_LEG_A))
        return 1;
    return pjsua_call_xfer(A(s), &dst, NULL) != PJ_SUCCESS;
}

pj_status_t tad_make_call(pjsua_acc_id acc, const char *uri,
                         const pjsua_msg_data *msg, pjsua_call_id *id)
{
    pj_str_t dst = pj_str((char *)uri);
    pjsua_call_setting opt;

    /* The defaults of pjsua add a real-time text stream (T.140), and home
     * routers answer such an offer with 488. */
    pjsua_call_setting_default(&opt);
    opt.aud_cnt = 1;
    opt.vid_cnt = 0;
    opt.txt_cnt = 0;
    return pjsua_call_make_call(acc, &dst, &opt, NULL, msg, id);
}

int tad_dial(tad_session_t *s, const char *uri)
{
    pjsua_call_info ci;
    pjsua_msg_data msg_data;
    pjsua_call_id id = PJSUA_INVALID_ID;

    if (!session_leg_up(s, TAD_LEG_A) ||
        pjsua_call_get_info(A(s), &ci) != PJ_SUCCESS)
        return 1;

    tad_dial_cancel(s);

    pjsua_msg_data_init(&msg_data);
    /* Keep the caller's identity in From of the outgoing leg. */
    msg_data.local_uri = ci.remote_info;
    if (tad_make_call(s->acc_id, uri, &msg_data, &id) != PJ_SUCCESS)
        return 1;
    session_leg_b_started(s, id, uri);
    PJ_LOG(4, (TAD_NAME, "%s: B leg %d to %s", s->uuid, id, uri));
    return 0;
}

void tad_dial_cancel(tad_session_t *s)
{
    if (s->leg[TAD_LEG_B].id == PJSUA_INVALID_ID)
        return;
    PJ_LOG(4, (TAD_NAME, "%s: B leg dropped", s->uuid));
    tad_play_stop(s, TAD_LEG_B);
    session_leg_b_detach(s);
}

/* ---- playback ---------------------------------------------------------- */

/* End of file is reported on the media thread; finish on pjsua's thread.
 * The user data packs the session serial (high 32 bits), the player's
 * generation and the leg; the session may be gone by then. */
static void play_done(tad_session_t *s, long arg)
{
    tad_leg_t leg = (tad_leg_t)(arg & 1);
    unsigned gen = (unsigned)((arg >> 1) & 0x7fffffff);
    tad_player_t *p = &s->leg[leg].player;

    if (p->id == PJSUA_INVALID_ID || (p->gen & 0x7fffffff) != gen)
        return;                         /* stopped or replaced meanwhile */

    tad_event_t ev = { .type = TAD_EV_PLAY_DONE, .leg = leg, .tag = p->tag };
    tad_play_stop(s, leg);
    tad_emit(s, &ev);
}

static void play_eof(pjmedia_port *port, void *usr_data)
{
    pj_uint64_t v = (pj_uint64_t)(uintptr_t)usr_data;

    PJ_UNUSED_ARG(port);
    session_defer((unsigned)(v >> 32), &play_done, (long)(v & 0xffffffff));
}

static void *eof_data(tad_session_t *s, tad_leg_t leg)
{
    pj_uint64_t v = ((pj_uint64_t)s->serial << 32)
                  | ((pj_uint64_t)(s->leg[leg].player.gen & 0x7fffffff) << 1)
                  | (pj_uint64_t)leg;
    return (void *)(uintptr_t)v;
}

void tad_play_stop(tad_session_t *s, tad_leg_t leg)
{
    tad_player_t *p = &s->leg[leg].player;

    p->gen++;
    if (p->id != PJSUA_INVALID_ID) {
        pjsua_player_destroy(p->id);
        p->id = PJSUA_INVALID_ID;
        p->port = PJSUA_INVALID_ID;
    }
}

/* Connect a new player to its leg (and to the recorder for the A leg). */
static void play_attach(tad_session_t *s, tad_leg_t leg, int tag)
{
    tad_player_t *p = &s->leg[leg].player;

    p->tag = tag;
    p->port = pjsua_player_get_conf_port(p->id);
    pjsua_conf_connect(p->port, session_leg_port(s, leg));
    if (leg == TAD_LEG_A && s->recorder != PJSUA_INVALID_ID)
        pjsua_conf_connect(p->port, pjsua_recorder_get_conf_port(s->recorder));
}

/* A sound file: your own, put here or loaded from the control plane, before
 * the one that came with the package, so a file of the same name replaces
 * it. */
int tad_sound_path(const char *file, char path[256])
{
    const char *const dirs[] = { settings()->sounds_dir, files_sounds_dir(),
                                 TAD_STOCK_SOUNDS_DIR };

    for (unsigned i = 0; file[0] != '/' && i < PJ_ARRAY_SIZE(dirs); i++)
        if (dirs[i][0] &&
            pj_ansi_snprintf(path, 256, "%s/%s", dirs[i], file) < 256 &&
            access(path, R_OK) == 0)
            return 0;
    if (pj_ansi_snprintf(path, 256, "%s", file) >= 256)
        return -1;
    return access(path, R_OK);
}

int tad_play_list(tad_session_t *s, tad_leg_t leg, const char *const files[],
                 unsigned count, pj_bool_t loop, int tag)
{
    char paths[32][256];
    pj_str_t names[32];
    pj_str_t label = pj_str("playlist");
    pjmedia_port *port;
    tad_player_t *p = &s->leg[leg].player;
    pj_status_t st;

    if (count == 0 || count > PJ_ARRAY_SIZE(names))
        return 1;
    if (!session_leg_up(s, TAD_LEG_A) || !session_leg_media(s, TAD_LEG_A))
        return 1;
    if (leg == TAD_LEG_B && (!session_leg_up(s, TAD_LEG_B) ||
                            !session_leg_media(s, TAD_LEG_B)))
        return 1;
    for (unsigned i = 0; i < count; i++) {
        if (tad_sound_path(files[i], paths[i]) != 0) {
            PJ_LOG(2, (TAD_NAME, "%s: no such file %s", s->uuid, files[i]));
            return 1;
        }
        names[i] = pj_str(paths[i]);
    }

    tad_play_stop(s, leg);
    st = count == 1
         ? pjsua_player_create(&names[0], loop ? 0 : PJMEDIA_FILE_NO_LOOP,
                               &p->id)
         : pjsua_playlist_create(names, count, &label,
                                 loop ? 0 : PJMEDIA_FILE_NO_LOOP, &p->id);
    if (st != PJ_SUCCESS) {
        PJ_LOG(2, (TAD_NAME, "%s: cannot play %s (%u files)", s->uuid,
                   files[0], count));
        p->id = PJSUA_INVALID_ID;
        return 1;
    }
    if (!loop) {
        pjsua_player_get_port(p->id, &port);
        if (count == 1)
            pjmedia_wav_player_set_eof_cb2(port, eof_data(s, leg), &play_eof);
        else
            pjmedia_wav_playlist_set_eof_cb2(port, eof_data(s, leg),
                                             &play_eof);
    }
    play_attach(s, leg, tag);
    return 0;
}

/* ---- tones ------------------------------------------------------------- */

void tad_tone_stop(tad_session_t *s)
{
    session_port_drop(&s->tone_slot, &s->tone_port);
}

static int tone_start(tad_session_t *s, const pjmedia_tone_desc *tone,
                      const char *name, pj_bool_t loop)
{
    pj_str_t pname = pj_str((char *)name);
    pjsua_conf_port_id a;
    pjsua_conf_port_info info;
    unsigned options = loop ? PJMEDIA_TONEGEN_LOOP : 0;

    tad_tone_stop(s);
    a = session_leg_port(s, TAD_LEG_A);
    if (a == PJSUA_INVALID_ID || pjsua_conf_get_port_info(a, &info) != PJ_SUCCESS)
        return 1;

    /* the generator makes its own pool; s->pool only lends the factory */
    if (pjmedia_tonegen_create2(s->pool, &pname, info.clock_rate,
                                info.channel_count, info.samples_per_frame,
                                info.bits_per_sample, options,
                                &s->tone_port) != PJ_SUCCESS) {
        s->tone_port = NULL;
        return 1;
    }
    if (pjmedia_tonegen_play(s->tone_port, 1, tone, options) != PJ_SUCCESS ||
        pjsua_conf_add_port(s->pool, s->tone_port, &s->tone_slot)
        != PJ_SUCCESS) {
        s->tone_slot = PJSUA_INVALID_ID;
        tad_tone_stop(s);
        return 1;
    }

    pjsua_conf_connect(s->tone_slot, a);
    if (s->recorder != PJSUA_INVALID_ID)
        pjsua_conf_connect(s->tone_slot,
                           pjsua_recorder_get_conf_port(s->recorder));
    return 0;
}

int tad_tone(tad_session_t *s, const pjmedia_tone_desc *tone, pj_bool_t loop)
{
    return tone_start(s, tone, "tone", loop);
}

int tad_ringback(tad_session_t *s)
{
    pjmedia_tone_desc tone;

    pj_bzero(&tone, sizeof(tone));
    tone.freq1 = 425;
    tone.freq2 = 425;
    tone.on_msec = 1000;
    tone.off_msec = 4000;
    return tone_start(s, &tone, "ringback", PJ_TRUE);
}

/* ---- recording --------------------------------------------------------- */

static void (*recording_observer)(const tad_recording_t *r);

void tad_set_recording_observer(void (*fn)(const tad_recording_t *r))
{
    recording_observer = fn;
}

/* mkdir -p: every directory of path up to the last slash. */
void tad_make_dirs(char *path)
{
    for (char *p = path + 1; *p; p++) {
        if (*p != '/')
            continue;
        *p = '\0';
        if (mkdir(path, 0755) != 0 && errno != EEXIST)
            PJ_LOG(2, (TAD_NAME, "cannot create %s", path));
        *p = '/';
    }
}

int tad_recorder_open(pj_pool_t *pool, const char *name, pj_str_t *path,
                     pjsua_recorder_id *id)
{
    const char *dir = settings()->recordings_dir;
    char buf[512];

    if (dir[0] == '\0') {
        PJ_LOG(2, (TAD_NAME, "no recordings directory"));
        return -1;
    }
    /* pjsua tells the format by the extension: written as .part.wav */
    pj_ansi_snprintf(buf, sizeof(buf), "%s/%s.part.wav", dir, name);
    tad_make_dirs(buf);
    pj_strdup2_with_null(pool, path, buf);
    if (pjsua_recorder_create(path, 0, NULL, -1, 0, id) != PJ_SUCCESS) {
        PJ_LOG(2, (TAD_NAME, "cannot record to %s", buf));
        *id = PJSUA_INVALID_ID;
        return -1;
    }
    return 0;
}

/* Bytes per second from a WAV header; 0 if unreadable. */
static unsigned wav_byte_rate(const char *file)
{
    unsigned char h[32];
    FILE *f = fopen(file, "rb");
    size_t n = f ? fread(h, 1, sizeof(h), f) : 0;

    if (f)
        fclose(f);
    if (n < sizeof(h) || memcmp(h, "RIFF", 4) != 0)
        return 0;
    return (unsigned)h[28] | (unsigned)h[29] << 8 | (unsigned)h[30] << 16 |
           (unsigned)h[31] << 24;
}

/* A stopped recording whose file is not complete yet: pjmedia writes the
 * rest and the WAV header when the bridge lets go of the port, on the media
 * thread. */
typedef struct {
    char             part[512], file[512];
    char             rec_id[64], call[37], room[64];
    cJSON           *note;
} finishing_t;

static unsigned finishing;              /* how many; pjsua's thread only */

unsigned tad_recordings_finishing(void)
{
    return finishing;
}

/* <name>.json next to <name>.wav: note with the length and size. */
static void write_note(cJSON *note, const char *wav, const tad_recording_t *r)
{
    char file[520], part[528];
    char *text;
    int ok = 0;
    FILE *f;

    cJSON_AddNumberToObject(note, "duration_ms", r->duration_ms);
    cJSON_AddNumberToObject(note, "bytes", (double)r->bytes);
    text = cJSON_PrintUnformatted(note);
    pj_ansi_snprintf(file, sizeof(file), "%.*s.json", (int)strlen(wav) - 4, wav);
    pj_ansi_snprintf(part, sizeof(part), "%s.part", file);
    f = text ? fopen(part, "w") : NULL;
    if (f) {
        ok = fputs(text, f) >= 0;
        ok = fclose(f) == 0 && ok;
        ok = ok && rename(part, file) == 0;
    }
    cJSON_free(text);
    if (!ok)
        PJ_LOG(1, (TAD_NAME, "cannot write %s", file));
}

/* The file is complete: give it its name and report it. */
static void finished(void *data)
{
    finishing_t *f = data;
    const char *dir = settings()->recordings_dir;
    size_t dl = strlen(dir);
    tad_recording_t r = { .rec_id = f->rec_id, .note = f->note };
    unsigned rate;

    finishing--;
    if (f->call[0])
        r.call = f->call;
    if (f->room[0])
        r.room = f->room;
    if (rename(f->part, f->file) != 0)
        PJ_LOG(1, (TAD_NAME, "cannot rename %s", f->part));
    r.bytes = pj_file_size(f->file);
    if (r.bytes < 0)
        r.bytes = 0;
    rate = wav_byte_rate(f->file);
    r.duration_ms = rate && r.bytes > 44
                    ? (unsigned)((r.bytes - 44) * 1000 / rate) : 0;
    r.file = strncmp(f->file, dir, dl) == 0 ? f->file + dl : f->file;
    while (*r.file == '/' && r.file != f->file)
        r.file++;
    if (f->note) {
        write_note(f->note, f->file, &r);
        files_recorded();
    }
    PJ_LOG(3, (TAD_NAME, "recording %s done: %s, %u ms", r.rec_id, r.file,
               r.duration_ms));
    if (recording_observer)
        recording_observer(&r);
    cJSON_Delete(f->note);
    free(f);
}

/* pjmedia has closed the file (media thread): go on on pjsua's. */
static void file_closed(void *data)
{
    if (pjsua_schedule_timer2(&finished, data, 0) != PJ_SUCCESS)
        PJ_LOG(1, (TAD_NAME, "a recording stays unfinished"));
}

void tad_recorder_close(pjsua_recorder_id *id, const pj_str_t *path,
                       const char *rec_id, const char *call,
                       const char *room, cJSON *note)
{
    finishing_t *f;
    pjmedia_port *port = NULL;

    if (*id == PJSUA_INVALID_ID)
        return;
    f = calloc(1, sizeof(*f));
    /* written as <name>.part.wav (tad_recorder_open) */
    pj_ansi_snprintf(f->part, sizeof(f->part), "%.*s", (int)path->slen, path->ptr);
    pj_ansi_snprintf(f->file, sizeof(f->file), "%.*s.wav",
                     (int)path->slen - 9, path->ptr);
    pj_ansi_strxcpy(f->rec_id, rec_id ? rec_id : "", sizeof(f->rec_id));
    pj_ansi_strxcpy(f->call, call ? call : "", sizeof(f->call));
    pj_ansi_strxcpy(f->room, room ? room : "", sizeof(f->room));
    f->note = note;
    finishing++;
    if (pjsua_recorder_get_port(*id, &port) != PJ_SUCCESS ||
        pjmedia_port_add_destroy_handler(port, f, &file_closed) != PJ_SUCCESS)
        file_closed(f);
    pjsua_recorder_destroy(*id);
    *id = PJSUA_INVALID_ID;
}

static void rec_connect(tad_session_t *from, tad_leg_t leg,
                        pjsua_recorder_id rec)
{
    pjsua_conf_port_id p = session_leg_port(from, leg);

    if (p != PJSUA_INVALID_ID && rec != PJSUA_INVALID_ID)
        pjsua_conf_connect(p, pjsua_recorder_get_conf_port(rec));
}

/* Everything the call hears and says goes to its recorder. */
static void record_wire(tad_session_t *s)
{
    rec_connect(s, TAD_LEG_A, s->recorder);
    rec_connect(s, TAD_LEG_B, s->recorder);
    if (s->leg[TAD_LEG_A].player.id != PJSUA_INVALID_ID)
        pjsua_conf_connect(s->leg[TAD_LEG_A].player.port,
                           pjsua_recorder_get_conf_port(s->recorder));
    if (s->tone_port)
        pjsua_conf_connect(s->tone_slot,
                           pjsua_recorder_get_conf_port(s->recorder));
    room_member_media(s);       /* the rest of the room */
}

int tad_record_start_as(tad_session_t *s, const char *rec_id, const char *name)
{
    if (s->recorder != PJSUA_INVALID_ID || !session_leg_up(s, TAD_LEG_A))
        return 1;
    if (tad_recorder_open(s->pool, name, &s->rec_path, &s->recorder) != 0)
        return 1;
    pj_ansi_strxcpy(s->rec_id, rec_id, sizeof(s->rec_id));
    record_wire(s);
    return 0;
}

int tad_record_stop(tad_session_t *s)
{
    tad_recorder_close(&s->recorder, &s->rec_path, s->rec_id, s->uuid, NULL,
                      NULL);
    s->rec_id[0] = '\0';
    return 0;
}
