/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
#ifndef TAD_SOURCES_H
#define TAD_SOURCES_H

/*
 * Where an account takes calls from: allow_from (SPEC S23). IPv4, as the
 * node's transports; addresses in host byte order.
 *
 * Pure functions, no pjsua.
 */

#include <pj/types.h>

#define TAD_SOURCES_MAX 16

/* All zero: from anywhere */
typedef struct {
    pj_bool_t   registrar;          /* from where the registrar answers */
    unsigned    count;
    struct {
        pj_uint32_t net, mask;
    } net[TAD_SOURCES_MAX];
} tad_sources_t;

/* Add an address ("192.0.2.1") or a network ("192.0.2.0/24"); -1 if text
 * is neither, or the list is full. */
int sources_add(tad_sources_t *s, const char *text);

/* May a call come from addr? registrar: its address, 0 if not known. */
pj_bool_t sources_allow(const tad_sources_t *s, pj_uint32_t addr,
                        pj_uint32_t registrar);

#endif /* TAD_SOURCES_H */
