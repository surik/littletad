/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
#ifndef TAD_TZ_H
#define TAD_TZ_H

/*
 * Time zones for the scenarios' `hours` block: the UTC offset of an IANA
 * zone (Europe/Berlin) at a given moment, from the system's tzdata files
 * (TZif, RFC 8536) and the POSIX TZ rule at their end for later years.
 * Independent of the process's own TZ and safe to use from any thread
 * once loaded.
 */

#include <stddef.h>
#include <time.h>

typedef struct tz tz_t;

/* Load a zone by its IANA name. The files are looked up in $TAD_ZONEINFO,
 * else /usr/share/zoneinfo; "UTC" works without them. NULL with a
 * message on error. */
tz_t *tz_load(const char *name, char *err, size_t errlen);

/* A zone from a POSIX TZ rule alone, e.g. "CET-1CEST,M3.5.0,M10.5.0/3"
 * (for tests). NULL if it cannot be parsed. */
tz_t *tz_from_rule(const char *rule);

void  tz_free(tz_t *tz);

/* Seconds east of UTC in the zone at the moment t. */
long  tz_offset(const tz_t *tz, time_t t);

/* The local calendar time in the zone at t. */
typedef struct {
    int year, month, day;       /* month 1-12, day 1-31 */
    int wday;                   /* 0 = Sunday */
    int minute;                 /* of the day, 0-1439 */
} tz_local_t;

void  tz_local(const tz_t *tz, time_t t, tz_local_t *out);

#endif /* TAD_TZ_H */
