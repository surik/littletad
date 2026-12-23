/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/* Time zones (src/tz.c): POSIX rules, TZif files, local calendar time. */
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>

#include "tz.h"
#include "test.h"

static time_t utc(int y, int mo, int d, int h, int mi, int s)
{
    struct tm tm = { .tm_year = y - 1900, .tm_mon = mo - 1, .tm_mday = d,
                     .tm_hour = h, .tm_min = mi, .tm_sec = s };
    return timegm(&tm);
}

/* Berlin: CET, CEST from the last Sunday of March 01:00 UTC to the last
 * Sunday of October 01:00 UTC. */
static void test_rule_north(void)
{
    tz_t *tz = tz_from_rule("CET-1CEST,M3.5.0,M10.5.0/3");

    CHECK(tz != NULL);
    if (!tz)
        return;
    CHECK(tz_offset(tz, utc(2027, 1, 15, 12, 0, 0)) == 3600);
    CHECK(tz_offset(tz, utc(2027, 3, 28, 0, 59, 59)) == 3600);
    CHECK(tz_offset(tz, utc(2027, 3, 28, 1, 0, 0)) == 7200);
    CHECK(tz_offset(tz, utc(2027, 7, 1, 12, 0, 0)) == 7200);
    CHECK(tz_offset(tz, utc(2027, 10, 31, 0, 59, 59)) == 7200);
    CHECK(tz_offset(tz, utc(2027, 10, 31, 1, 0, 0)) == 3600);
    /* a year where the last Sunday is the 31st of March */
    CHECK(tz_offset(tz, utc(2024, 3, 31, 0, 59, 59)) == 3600);
    CHECK(tz_offset(tz, utc(2024, 3, 31, 1, 0, 0)) == 7200);
    tz_free(tz);
}

/* Sydney: DST over the new year, ends the first Sunday of April at 03:00
 * local DST, starts the first Sunday of October at 02:00 standard. */
static void test_rule_south(void)
{
    tz_t *tz = tz_from_rule("AEST-10AEDT,M10.1.0,M4.1.0/3");

    CHECK(tz != NULL);
    if (!tz)
        return;
    CHECK(tz_offset(tz, utc(2027, 1, 15, 0, 0, 0)) == 11 * 3600);
    CHECK(tz_offset(tz, utc(2027, 4, 3, 15, 59, 59)) == 11 * 3600);
    CHECK(tz_offset(tz, utc(2027, 4, 3, 16, 0, 0)) == 10 * 3600);
    CHECK(tz_offset(tz, utc(2027, 7, 1, 0, 0, 0)) == 10 * 3600);
    CHECK(tz_offset(tz, utc(2027, 10, 2, 15, 59, 59)) == 10 * 3600);
    CHECK(tz_offset(tz, utc(2027, 10, 2, 16, 0, 0)) == 11 * 3600);
    tz_free(tz);
}

static void test_rule_forms(void)
{
    tz_t *tz;

    tz = tz_from_rule("UTC0");
    CHECK(tz && tz_offset(tz, utc(2027, 6, 1, 0, 0, 0)) == 0);
    tz_free(tz);
    tz = tz_from_rule("<+0330>-3:30");
    CHECK(tz && tz_offset(tz, utc(2027, 6, 1, 0, 0, 0)) == 3 * 3600 + 1800);
    tz_free(tz);
    tz = tz_from_rule("<-03>3");
    CHECK(tz && tz_offset(tz, utc(2027, 6, 1, 0, 0, 0)) == -3 * 3600);
    tz_free(tz);
    /* Julian days, without and with 29 February */
    tz = tz_from_rule("XST0XDT,J60/0,J300/0");
    CHECK(tz && tz_offset(tz, utc(2028, 2, 29, 12, 0, 0)) == 0);    /* J60 is 1 March */
    CHECK(tz && tz_offset(tz, utc(2028, 3, 1, 12, 0, 0)) == 3600);
    tz_free(tz);
    tz = tz_from_rule("XST0XDT,59/0,300/0");                         /* 0-based: 29 Feb */
    CHECK(tz && tz_offset(tz, utc(2028, 2, 29, 12, 0, 0)) == 3600);
    tz_free(tz);

    CHECK(tz_from_rule("") == NULL);
    CHECK(tz_from_rule("X1") == NULL);
    CHECK(tz_from_rule("CET-1CEST,M13.1.0,M10.5.0") == NULL);
    CHECK(tz_from_rule("CET-1CEST,M3.5.0") == NULL);
    CHECK(tz_from_rule("CET-1CEST,M3.5.0,M10.5.0/3x") == NULL);
}

static void test_local(void)
{
    tz_t *tz = tz_from_rule("CET-1CEST,M3.5.0,M10.5.0/3");
    tz_local_t l;

    tz_local(tz, utc(2027, 3, 28, 0, 30, 0), &l);       /* 01:30 CET */
    CHECK(l.year == 2027 && l.month == 3 && l.day == 28 && l.wday == 0 &&
          l.minute == 90);
    tz_local(tz, utc(2027, 3, 28, 1, 30, 0), &l);       /* 03:30 CEST */
    CHECK(l.minute == 210);
    tz_local(tz, utc(2027, 12, 31, 23, 30, 0), &l);     /* the new year already */
    CHECK(l.year == 2028 && l.month == 1 && l.day == 1 && l.wday == 6 &&
          l.minute == 30);
    tz_local(tz, utc(2024, 2, 29, 12, 0, 0), &l);
    CHECK(l.month == 2 && l.day == 29 && l.wday == 4);
    tz_local(tz, utc(1969, 12, 31, 12, 0, 0), &l);      /* before the epoch */
    CHECK(l.year == 1969 && l.month == 12 && l.day == 31 && l.wday == 3);
    tz_free(tz);
}

static void test_files(void)
{
    char err[512], path[512];
    const char *dir = getenv("TAD_ZONEINFO");
    FILE *f;
    tz_t *tz;

    CHECK(tz_load("../etc/passwd", err, sizeof(err)) == NULL);
    CHECK(strstr(err, "not a time zone name") != NULL);
    CHECK(tz_load("/etc/localtime", err, sizeof(err)) == NULL);
    CHECK(tz_load("Nowhere/Atlantis", err, sizeof(err)) == NULL);
    CHECK(strstr(err, "unknown time zone") != NULL);
    tz = tz_load("UTC", err, sizeof(err));
    CHECK(tz && tz_offset(tz, utc(2027, 6, 1, 0, 0, 0)) == 0);
    tz_free(tz);

    snprintf(path, sizeof(path), "%s/Europe/Berlin", dir && *dir ? dir : "/usr/share/zoneinfo");
    f = fopen(path, "rb");
    if (f == NULL) {
        printf("no %s: zone files not checked\n", path);
        return;
    }
    fclose(f);
    tz = tz_load("Europe/Berlin", err, sizeof(err));
    CHECK(tz != NULL);
    if (!tz)
        return;
    CHECK(tz_offset(tz, utc(1990, 7, 1, 12, 0, 0)) == 7200);   /* listed changes */
    CHECK(tz_offset(tz, utc(2010, 1, 1, 12, 0, 0)) == 3600);
    CHECK(tz_offset(tz, utc(2027, 3, 28, 0, 59, 59)) == 3600); /* rule or list */
    CHECK(tz_offset(tz, utc(2027, 3, 28, 1, 0, 0)) == 7200);
    CHECK(tz_offset(tz, utc(2045, 7, 1, 12, 0, 0)) == 7200);   /* the rule */
    CHECK(tz_offset(tz, utc(2045, 12, 1, 12, 0, 0)) == 3600);
    tz_free(tz);

    tz = tz_load("America/New_York", err, sizeof(err));
    CHECK(tz && tz_offset(tz, utc(2045, 7, 1, 12, 0, 0)) == -4 * 3600);
    CHECK(tz && tz_offset(tz, utc(2045, 1, 1, 12, 0, 0)) == -5 * 3600);
    tz_free(tz);
}

int main(void)
{
    test_rule_north();
    test_rule_south();
    test_rule_forms();
    test_local();
    test_files();
    return TEST_RESULT();
}
