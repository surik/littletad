/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
#ifndef TAD_SETTINGS_H
#define TAD_SETTINGS_H

/*
 * Node settings: built-in defaults, then the JSON file (SPEC 1.1), then
 * the environment (SPEC 1.2). Filled once at start; read-only afterwards,
 * except the call limit, which the control plane may lower (accounts.h).
 */

#include <stddef.h>
#include <pj/types.h>

#include <cJSON.h>

#include "scenario.h"
#include "route.h"
#include "sources.h"

#ifndef PJSUA_MAX_CALLS
#  define TAD_BUILD_MAX_CALLS 256
#else
#  define TAD_BUILD_MAX_CALLS PJSUA_MAX_CALLS
#endif

/* SIP transports */
enum { TAD_TP_UDP = 1, TAD_TP_TCP = 2 };

/* DTMF methods, as a bit set */
enum { TAD_DTMF_RFC4733 = 1, TAD_DTMF_INFO = 2, TAD_DTMF_INBAND = 4 };

/* Codecs the file can rank, in the order of tad_codec_names */
enum { TAD_CODEC_PCMA, TAD_CODEC_PCMU, TAD_CODEC_G722, TAD_CODEC_GSM,
       TAD_CODEC_ILBC, TAD_CODEC_COUNT };

/* Text fields, sized by what they hold */
typedef char tad_text_t[256];    /* paths, URIs, URLs, tokens */
typedef char tad_name_t[128];    /* host names, users, secrets */
typedef char tad_word_t[64];     /* addresses, ids */

#define TAD_ACC_ID_MAX 64
typedef char tad_acc_id_t[TAD_ACC_ID_MAX + 1];

/* A line of an account (SPEC 3.1): the numbers it answers, and what runs on
 * its calls. Numbers and prefixes are canonical (route.h) for the account's
 * country code. */
#define TAD_LINES_MAX 8
#define TAD_MATCH_MAX 8
typedef char tad_num_t[TAD_NUM_MAX];

typedef struct {
    tad_acc_id_t id;
    unsigned    nnum, npre;
    tad_num_t    numbers[TAD_MATCH_MAX];
    tad_num_t    prefixes[TAD_MATCH_MAX];
    pj_bool_t   any;                /* catch-all */
    scenario_t *scenario;           /* NULL: none */
    pj_bool_t   node_driven;        /* as for the account */
} tad_line_spec_t;

/* What an account is told: from node.configure (protocol.md 3.1) or from
 * the file (SPEC 1.1) */
typedef struct {
    tad_acc_id_t id;
    tad_name_t   user;
    tad_name_t   domain;
    tad_text_t   registrar;          /* empty: no registration */
    tad_name_t   auth_user;
    tad_name_t   password;
    tad_text_t   outbound_proxy;
    pj_bool_t   tcp;
    unsigned    expires_s;
    scenario_t *scenario;           /* NULL: none */
    pj_bool_t   node_driven;        /* driver "node": the node runs scenario,
                                     * else the control plane drives calls
                                     * and scenario is the fallback */
    unsigned    dtmf;               /* TAD_DTMF_*; 0: the default */
    tad_word_t   country_code;       /* "49"; empty: numbers are compared as
                                     * written */
    tad_sources_t allow;            /* allow_from: where calls may come from */
    unsigned    nlines;             /* 0: the account is one line, for its
                                     * user, and runs scenario */
    tad_line_spec_t line[TAD_LINES_MAX];
} tad_acc_spec_t;

/* An account of the file: its scenario is a file or an inline document
 * (owned by the settings' parsed file), loaded when the node starts */
typedef struct {
    tad_acc_spec_t       spec;       /* scenario is NULL here */
    tad_text_t           scenario_path;   /* empty: inline, or none */
    const cJSON        *scenario_json;
    tad_text_t           line_path[TAD_LINES_MAX];    /* as scenario_*, per line */
    const cJSON        *line_json[TAD_LINES_MAX];
} tad_file_acc_t;

#define TAD_FILE_ACC_MAX 32

typedef struct {
    /* general */
    int         log_level;
    int         log_format;        /* TAD_LOG_TEXT or TAD_LOG_JSON (log.h) */
    unsigned    max_calls;
    unsigned    sip_threads;

    /* transport */
    tad_word_t   bind_addr;
    unsigned    sip_port;
    unsigned    transports;        /* TAD_TP_* */
    tad_name_t   public_addr;       /* empty: as pjsua sees it */

    /* media */
    pj_bool_t   vad;
    tad_text_t   recordings_dir;
    tad_text_t   sounds_dir;
    pj_bool_t   files_remote;      /* no directories shared with the control
                                    * plane (files.h) */
    tad_text_t   cache_dir;         /* then: what it gave us */
    unsigned    room_size;
    unsigned    rtcp_timeout;
    unsigned    rtp_min, rtp_max;  /* rtp_max 0: no upper bound */

    /* codec priorities, 0 disables */
    unsigned    codec_prio[TAD_CODEC_COUNT];

    /* SIP timers, ms */
    unsigned    t1, t2, t4;

    /* registration retries, s: first after a failure, then every */
    unsigned    reg_retry_first, reg_retry_next;

    /* control plane */
    tad_text_t   control_url;
    tad_text_t   control_ca;        /* empty: the system's CAs */
    tad_word_t   node_id;
    tad_text_t   node_token;

    /* the file */
    tad_text_t   file;              /* empty: none */
    cJSON      *file_json;         /* the parsed file; lives as long as the node */
    unsigned    dtmf;              /* DTMF methods of the file's accounts */
    unsigned    acc_count;
    tad_file_acc_t acc[TAD_FILE_ACC_MAX];
} tad_settings_t;

/* pjmedia names of the codecs, "PCMA/8000" ... */
extern const char *const tad_codec_names[TAD_CODEC_COUNT];

void settings_defaults(tad_settings_t *s);

/* Read the JSON file into s. On error returns -1 with a message in err. */
int settings_read_file(tad_settings_t *s, const char *path,
                       char *err, size_t errlen);

/* Apply TAD_* environment variables, then check the combination.
 * -1 with a message naming the setting on error. */
int settings_read_env(tad_settings_t *s, char *err, size_t errlen);

/* getenv() that treats an empty value as unset. */
const char *settings_getenv(const char *name);

/* The settings the node runs with (set by node_start). */
const tad_settings_t *settings(void);
void settings_set_current(const tad_settings_t *s);

#endif /* TAD_SETTINGS_H */
