/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
#ifndef TAD_ROUTE_H
#define TAD_ROUTE_H

/*
 * Numbers of incoming calls (SPEC 3.1): what the INVITE names is brought to
 * one form, so that "030 1234567", "+49 30 1234567", "0049301234567" and
 * "49301234567" are the same number, and lines can name a number as the
 * provider's customer thinks of it.
 *
 * Pure functions, no pjsua.
 */

#include <stddef.h>
#include <pj/types.h>

#define TAD_NUM_MAX 32           /* a number or prefix, with its end byte */

/* The canonical form of what a call or a line names, for an account whose
 * country code is cc ("49"; "" if none), into out (TAD_NUM_MAX bytes):
 *
 *   - spaces and - / . ( ) are dropped, if what is left is a number: digits,
 *     with a + before them or not;
 *   - +digits stays as it is;
 *   - 00digits becomes +digits;
 *   - with cc: 0digits becomes +cc digits; digits that begin with cc and are
 *     at least 6 longer become +digits (some providers send E.164 without +);
 *   - anything else (**71, menu, a login) stays as it is: it is compared
 *     without regard to case.
 *
 * A text too long for out stays as it is, cut. */
void route_normalize(const char *cc, const char *in, char *out);

/* Is s a canonical number: + and digits? */
pj_bool_t route_is_number(const char *s);

/* The best a text can do for a line: the strength of a match of the
 * canonical number num against the line's numbers, prefixes and catch-all:
 * 0 none, else TAD_MATCH_ANY < TAD_MATCH_PREFIX + length < TAD_MATCH_NUMBER.
 * *rest gets what follows a prefix (num for the others). */
enum { TAD_MATCH_NONE = 0, TAD_MATCH_ANY = 1, TAD_MATCH_PREFIX = 100,
       TAD_MATCH_NUMBER = 1000 };
unsigned route_strength_number(const char *num, const char *number);
unsigned route_strength_prefix(const char *num, const char *prefix,
                               const char **rest);


/* Which line took a call and what it was told (SPEC 3.1) */
typedef struct tad_route {
    char            line[65];       /* the line's name, "" for an account
                                     * without lines */
    pj_bool_t       remote;         /* the control plane drives the call */
    struct scenario *scenario;      /* of the line; kept by the account */
    char            called[32];     /* the number, canonical */
    char            ext[32];        /* what follows the prefix */
    char            caller[32];     /* From, canonical */
} tad_route_t;

#endif /* TAD_ROUTE_H */
