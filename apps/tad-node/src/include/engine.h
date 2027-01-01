/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
#ifndef TAD_ENGINE_H
#define TAD_ENGINE_H

/*
 * The scenario engine: the call controller that runs an account's
 * scenario (scenario.h, docs/scenario.md). Its per-call state lives in
 * tad_session_t.engine.
 */

#include <pjsua-lib/pjsua.h>

#include "media.h"
#include "scenario.h"

#define ENGINE_VARS_MAX    16
#define ENGINE_VALUE_MAX   127

typedef struct {
    char name[SC_ID_MAX + 1 + 7];       /* header.NAME */
    char value[ENGINE_VALUE_MAX + 1];
} engine_var_t;

typedef struct {
    const scenario_t   *sc;
    int                 block;          /* current block, -1: none */
    int                 pending;        /* to run once the call is answered */
    pj_bool_t           resumed;        /* entering it again after the answer */
    pj_bool_t           pausing;        /* answered, the pause before it */
    unsigned            gen;            /* changes on every block entry */
    pj_bool_t           answer_sent, answered, over;
    pj_bool_t           connected;      /* dial: the callee answered */
    pj_bool_t           in_invalid;     /* playing the invalid message */

    pj_timer_entry      timer;          /* ring, wait, tone, silence, dial */
    pj_timer_entry      keys_timer;     /* the caller paused */
    char                keys[SC_KEYS_MAX + 1];
    unsigned            key_count;
    unsigned            invalid_count;

    pj_bool_t           asking;         /* room by PIN: for the PIN */
    char                room[64];       /* the room of the PIN */
    tad_role_t          role;           /* as what the PIN lets them in */
    unsigned            host_tries;     /* keys typed in the room */
    pj_bool_t           telling, told;  /* that the room is recorded */

    enum { REC_GREETING, REC_BEEP, REC_ON } rec;        /* record block */

    engine_var_t           vars[ENGINE_VARS_MAX];
    unsigned            var_count;
} engine_state_t;

extern const tad_controller_t scenario_controller;

#endif /* TAD_ENGINE_H */
