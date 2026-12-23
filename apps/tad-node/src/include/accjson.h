/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
#ifndef TAD_ACCJSON_H
#define TAD_ACCJSON_H

/*
 * One account as JSON, the same in node.configure (protocol.md 3.1) and in
 * the node's file (SPEC 1.1): checked here, the same messages in both.
 */

#include <stddef.h>
#include <cJSON.h>

#include "settings.h"

/* Where a message goes */
typedef struct {
    char    *err;
    size_t   errlen;
} perr_t;

/* Print a message into e; always -1. */
int cfg_bad(perr_t *e, const char *fmt, ...);

/* A list of DTMF method names (rfc4733, info, inband) into a bit set;
 * where: the field, with one %u for idx. */
int cfg_dtmf_list(perr_t *e, const cJSON *v, const char *where, unsigned idx,
                  unsigned *out);

/* The scenarios of an account and its lines: not loaded, but handed back
 * (NULL: none) for the caller to read, as inline JSON or as a file. */
typedef struct {
    const cJSON *account;
    const cJSON *line[TAD_LINES_MAX];
} cfg_scenarios_t;

/* Account i of a list: everything but the scenarios. node_driven (of the
 * account and of each line) follows "driver" or, without it, whether there
 * is a scenario. Numbers and prefixes are made canonical. -1 with a
 * message naming the field. */
int cfg_account(perr_t *e, const cJSON *o, unsigned i, tad_acc_spec_t *a,
                cfg_scenarios_t *sc);

#endif /* TAD_ACCJSON_H */
