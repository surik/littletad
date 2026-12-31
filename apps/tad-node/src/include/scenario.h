/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
#ifndef TAD_SCENARIO_H
#define TAD_SCENARIO_H

/*
 * Call scenarios (docs/scenario.md): a JSON document of typed blocks,
 * parsed and checked as a whole into a read-only scenario_t. The engine
 * that runs one on a call is engine.c.
 */

#include <stddef.h>
#include <time.h>
#include <pjmedia/tonegen.h>

#include "cJSON.h"

#define SC_ID_MAX       31      /* block ids, variable names */
#define SC_BLOCKS_MAX   256
#define SC_FILES_MAX    16
/* silence between the answer and the first block: a mobile network opens the
 * audio a moment after the answer, and the first word would be lost */
#define SC_ANSWER_PAUSE_MS 500
#define SC_OPTIONS_MAX  32
#define SC_KEYS_MAX     32      /* digits of one input, mask length */
#define SC_ROOMS_MAX       256
#define SC_ACCEPT_MAX   32
#define SC_PIN_ATTEMPTS 3       /* room by PIN, unless it says otherwise */
#define SC_HEADERS_MAX  8       /* INVITE headers a scenario may refer to */
#define SC_SPANS_MAX    8       /* hours: open spans of one weekday */
#define SC_HOLIDAYS_MAX 64

typedef enum {
    SC_ANSWER, SC_MESSAGE, SC_MENU, SC_INPUT, SC_TONE, SC_ROOM, SC_DIAL,
    SC_TRANSFER, SC_WAIT, SC_HANGUP, SC_HOURS, SC_RECORD,
} sc_type_t;

/* hours: when the line is open, in the block's time zone */
typedef struct {
    unsigned short from, to;            /* minutes of the day, to up to 1440 */
} sc_span_t;

typedef struct {
    short           year;               /* 0: every year */
    unsigned char   month, day;
} sc_date_t;

typedef struct {
    struct tz      *tz;
    sc_span_t       week[7][SC_SPANS_MAX];      /* by weekday, 0 = Sunday */
    unsigned char   spans[7];
    sc_date_t       holidays[SC_HOLIDAYS_MAX];
    unsigned        holiday_count;
} sc_hours_t;

/* Files to play; strings may hold ${variables}. */
typedef struct {
    const char *files[SC_FILES_MAX];
    unsigned    count;
    int         loop;
} sc_play_t;

typedef struct {
    char    keys[SC_KEYS_MAX + 1];
    int     next;
} sc_option_t;

/* One block. Targets are block indexes, -1 for none (hang up). Only the
 * fields of its type are used. */
typedef struct {
    char        id[SC_ID_MAX + 1];
    sc_type_t   type;
    int         next;

    unsigned    ring_s;                 /* answer */
    unsigned    pause_ms;               /* answer: before the next block */
    sc_play_t   play;                   /* message files, menu/input prompt */

    sc_option_t *options;               /* menu */
    unsigned    option_count;

    unsigned    digits;                 /* input: one of digits, mask, until */
    char        mask[SC_KEYS_MAX + 1];
    char        until;                  /* record: the key that ends it */
    unsigned    max;
    char        save_as[SC_ID_MAX + 1];
    char        (*accept)[SC_KEYS_MAX + 1]; /* input: the only valid ones */
    unsigned    accept_count;           /* 0: any */

    sc_play_t   invalid_play;           /* menu, input */
    int         invalid_next;           /* -1: ask again */
    unsigned    attempts;               /* 0: no limit */
    int         exhausted;
    unsigned    silence_s;              /* 0: wait forever */
    int         silence_next;

    pjmedia_tone_desc tone;             /* tone */
    unsigned    seconds;                /* tone: 0 forever; wait */
    int         any_key;

    const char *room;                   /* room; NULL with by_pin */
    int         by_pin;                 /* the PIN says which (room.h) */
    char        (*rooms)[64];           /* by_pin: only one of these */
    unsigned    room_count;             /* 0: any */
    int         listener, muted;
    unsigned    max_participants;
    sc_play_t   announce;
    int         full;

    const char *uri;                    /* dial, transfer */
    unsigned    timeout_s;
    sc_play_t   callee;
    int         failed;

    int         code;                   /* hangup */

    sc_hours_t *hours;                  /* hours: open is next */
    int         closed, holiday;        /* holiday -1: closed */

    /* record: play is the greeting, until ends it, silence_s of silence
     * too; next, full, or empty when nobody spoke */
    char        mailbox[SC_ID_MAX + 1];
    int         beep;
    unsigned    max_s, min_s, max_messages;
    int         empty;
} sc_block_t;

typedef struct scenario {
    sc_block_t *blocks;
    unsigned    count;
    int         start;
    /* INVITE headers named by ${header.X}, read when a call arrives */
    char        headers[SC_HEADERS_MAX][SC_ID_MAX + 1];
    unsigned    header_count;
    char       *strings;                /* arena for all strings */
    size_t      strings_used, strings_size;
    char       *source;                 /* the document, unformatted */
    struct scenario *older;             /* see tad_account_t.retired */
} scenario_t;

/* Parse and check. NULL with a message naming the place on error. */
scenario_t *scenario_from_json(const cJSON *root, char *err, size_t errlen);
scenario_t *scenario_parse(const char *text, char *err, size_t errlen);
scenario_t *scenario_load(const char *path, char *err, size_t errlen);
void        scenario_free(scenario_t *sc);

int         scenario_find(const scenario_t *sc, const char *id);
/* "answer", "message", ...: the type as the document names it */
const char *sc_type_name(sc_type_t type);
/* Blocks that cannot be reached from start: their ids into out (comma
 * separated); returns how many. */
unsigned    scenario_unreachable(const scenario_t *sc, char *out, size_t size);

/* Where an hours block sends a call at the moment now: its open, closed
 * or holiday block. */
int  sc_hours_next(const sc_block_t *b, time_t now);

/* Masks (docs/scenario.md 4.1) */
int  sc_mask_valid(const char *mask);
int  sc_mask_match(const char *mask, const char *input);
/* Could a longer input starting with input still match mask? */
int  sc_mask_can_grow(const char *mask, const char *input);

/* Expand ${name} with lookup (NULL: empty). Output is cut to size. */
typedef const char *(*sc_lookup_t)(void *user, const char *name);
void sc_expand(const char *text, sc_lookup_t lookup, void *user,
               char *out, size_t size);

/* "ringback", "busy", "congestion" or {"freq", "on_ms", "off_ms"};
 * also used by the control channel's call.tone. 0 on success. */
int  sc_tone_parse(const cJSON *v, pjmedia_tone_desc *tone);

#endif /* TAD_SCENARIO_H */
