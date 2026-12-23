/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/* Time zones from tzdata files. See tz.h.
 *
 * A TZif file (RFC 8536) lists the moments the zone's offset changed, each
 * with the offset from then on, and ends with a POSIX TZ rule that gives
 * the offsets after the last listed change. Recent tzdata builds list only
 * the changes up to about now and leave the rest to the rule, so both are
 * needed for dates in the coming years.
 */
#include <ctype.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "settings.h"
#include "tz.h"

#define FILE_MAX  (256 * 1024)
#define NAME_MAX_ 64

/* When a POSIX rule switches: day by month, week and weekday (M), by day
 * of the year 1-365 never counting 29 February (J), or 0-365 counting it. */
typedef struct {
    char kind;                  /* 'M', 'J', 'N' */
    int  month, week, wday;     /* M */
    int  yday;                  /* J, N */
    long at;                    /* seconds after local midnight; may be <0 or >24h */
} switch_t;

typedef struct {
    long     std_off, dst_off;  /* seconds east of UTC */
    int      has_dst;
    switch_t start, end;        /* start in standard time, end in DST */
} rule_t;

struct tz {
    int64_t       *times;       /* changes, ascending */
    unsigned char *type;        /* the offset each change brings, index into offs */
    long          *offs;
    unsigned       ntimes, ntypes;
    int            has_rule;
    rule_t         rule;
};

/* ---- calendar --------------------------------------------------------------- */

static int64_t floor_div(int64_t a, int64_t b)
{
    int64_t q = a / b;
    return (a % b != 0 && (a < 0) != (b < 0)) ? q - 1 : q;
}

static int leap(int64_t y)
{
    return (y % 4 == 0 && y % 100 != 0) || y % 400 == 0;
}

static int month_days(int64_t y, int m)
{
    static const int n[] = { 31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31 };
    return m == 2 && leap(y) ? 29 : n[m - 1];
}

/* Days from 1970-01-01 to y-m-d (proleptic Gregorian), counted through
 * 400-year eras that start on 1 March so that the leap day comes last. */
static int64_t days_of(int64_t y, int m, int d)
{
    int64_t era, yoe, doy, doe;

    if (m <= 2)
        y--;
    era = floor_div(y, 400);
    yoe = y - era * 400;                                    /* 0..399 */
    doy = (153 * (m > 2 ? m - 3 : m + 9) + 2) / 5 + d - 1;  /* 0..365 */
    doe = yoe * 365 + yoe / 4 - yoe / 100 + doy;            /* 0..146096 */
    return era * 146097 + doe - 719468;
}

static void date_of(int64_t days, int64_t *y, int *m, int *d)
{
    int64_t z = days + 719468, era = floor_div(z, 146097);
    int64_t doe = z - era * 146097;
    int64_t yoe = (doe - doe / 1460 + doe / 36524 - doe / 146096) / 365;
    int64_t doy = doe - (365 * yoe + yoe / 4 - yoe / 100);
    int64_t mp = (5 * doy + 2) / 153;

    *d = (int)(doy - (153 * mp + 2) / 5 + 1);
    *m = (int)(mp < 10 ? mp + 3 : mp - 9);
    *y = yoe + era * 400 + (*m <= 2);
}

static int weekday(int64_t days)
{
    return (int)(((days % 7) + 7 + 4) % 7);    /* 1970-01-01 was a Thursday */
}

/* ---- POSIX TZ rules --------------------------------------------------------- */

static const char *rule_name(const char *p)
{
    const char *s = p;

    if (*p == '<') {
        while (*p && *p != '>')
            p++;
        return *p == '>' && p - s > 1 ? p + 1 : NULL;
    }
    while (isalpha((unsigned char)*p))
        p++;
    return p - s >= 3 ? p : NULL;
}

/* [+-]hh[:mm[:ss]]; hours up to max */
static const char *rule_hms(const char *p, long *out, int max)
{
    long sign = 1, h = 0, m = 0, s = 0;

    if (*p == '+' || *p == '-')
        sign = *p++ == '-' ? -1 : 1;
    if (!isdigit((unsigned char)*p))
        return NULL;
    while (isdigit((unsigned char)*p))
        h = h * 10 + (*p++ - '0');
    if (h > max)
        return NULL;
    if (*p == ':') {
        if (!isdigit((unsigned char)p[1]) || !isdigit((unsigned char)p[2]))
            return NULL;
        m = (p[1] - '0') * 10 + (p[2] - '0');
        p += 3;
        if (*p == ':') {
            if (!isdigit((unsigned char)p[1]) || !isdigit((unsigned char)p[2]))
                return NULL;
            s = (p[1] - '0') * 10 + (p[2] - '0');
            p += 3;
        }
        if (m > 59 || s > 59)
            return NULL;
    }
    *out = sign * (h * 3600 + m * 60 + s);
    return p;
}

static const char *rule_num(const char *p, int *out)
{
    int n = 0;

    if (!isdigit((unsigned char)*p))
        return NULL;
    while (isdigit((unsigned char)*p) && n < 1000)
        n = n * 10 + (*p++ - '0');
    *out = n;
    return p;
}

static const char *rule_switch(const char *p, switch_t *sw)
{
    if (*p == 'M') {
        sw->kind = 'M';
        if (!(p = rule_num(p + 1, &sw->month)) || *p++ != '.' ||
            !(p = rule_num(p, &sw->week)) || *p++ != '.' ||
            !(p = rule_num(p, &sw->wday)))
            return NULL;
        if (sw->month < 1 || sw->month > 12 || sw->week < 1 || sw->week > 5 ||
            sw->wday > 6)
            return NULL;
    } else if (*p == 'J') {
        sw->kind = 'J';
        if (!(p = rule_num(p + 1, &sw->yday)) || sw->yday < 1 || sw->yday > 365)
            return NULL;
    } else {
        sw->kind = 'N';
        if (!(p = rule_num(p, &sw->yday)) || sw->yday > 365)
            return NULL;
    }
    sw->at = 2 * 3600;
    if (*p == '/' && !(p = rule_hms(p + 1, &sw->at, 167)))
        return NULL;
    return p;
}

static int rule_parse(const char *p, rule_t *r)
{
    long off;

    memset(r, 0, sizeof(*r));
    if (!(p = rule_name(p)) || !(p = rule_hms(p, &off, 24)))
        return -1;
    r->std_off = -off;                  /* POSIX counts west as positive */
    if (*p == '\0')
        return 0;
    if (!(p = rule_name(p)))
        return -1;
    r->has_dst = 1;
    r->dst_off = r->std_off + 3600;
    if (*p && *p != ',') {
        if (!(p = rule_hms(p, &off, 24)))
            return -1;
        r->dst_off = -off;
    }
    if (*p == '\0') {
        /* no dates: POSIX leaves them to the system; take the US ones */
        p = ",M3.2.0,M11.1.0";
    }
    if (*p++ != ',' || !(p = rule_switch(p, &r->start)) || *p++ != ',' ||
        !(p = rule_switch(p, &r->end)) || *p != '\0')
        return -1;
    return 0;
}

/* The UTC moment of a switch in year y, while the offset off is in effect. */
static int64_t switch_at(int64_t y, const switch_t *sw, long off)
{
    int64_t day;

    switch (sw->kind) {
    case 'M': {
        int64_t first = days_of(y, sw->month, 1);
        int d = 1 + (sw->wday - weekday(first) + 7) % 7 + (sw->week - 1) * 7;
        while (d > month_days(y, sw->month))
            d -= 7;
        day = first + d - 1;
        break;
    }
    case 'J':
        day = days_of(y, 1, 1) + sw->yday - 1 + (leap(y) && sw->yday >= 60);
        break;
    default:
        day = days_of(y, 1, 1) + sw->yday;
        break;
    }
    return day * 86400 + sw->at - off;
}

static long rule_offset(const rule_t *r, int64_t t)
{
    int64_t y, start, end;
    int m, d;

    if (!r->has_dst)
        return r->std_off;
    date_of(floor_div(t + r->std_off, 86400), &y, &m, &d);
    start = switch_at(y, &r->start, r->std_off);
    end = switch_at(y, &r->end, r->dst_off);
    if (start < end)
        return t >= start && t < end ? r->dst_off : r->std_off;
    /* southern hemisphere: DST over the new year */
    return t >= end && t < start ? r->std_off : r->dst_off;
}

/* ---- TZif files ------------------------------------------------------------- */

static uint32_t be32(const unsigned char *p)
{
    return (uint32_t)p[0] << 24 | (uint32_t)p[1] << 16 | (uint32_t)p[2] << 8 | p[3];
}

static int64_t be64(const unsigned char *p)
{
    return (int64_t)((uint64_t)be32(p) << 32 | be32(p + 4));
}

typedef struct {
    uint32_t isut, isstd, leap, time, type, chars;
} counts_t;

static int header(const unsigned char *p, size_t len, counts_t *c)
{
    if (len < 44 || memcmp(p, "TZif", 4) != 0)
        return -1;
    c->isut = be32(p + 20);
    c->isstd = be32(p + 24);
    c->leap = be32(p + 28);
    c->time = be32(p + 32);
    c->type = be32(p + 36);
    c->chars = be32(p + 40);
    if (c->type == 0 || c->type > 256 || c->time > 100000 || c->leap > 10000 ||
        c->chars > 10000 || (c->isut && c->isut != c->type) ||
        (c->isstd && c->isstd != c->type))
        return -1;
    return 0;
}

static size_t body_size(const counts_t *c, int wide)
{
    size_t t = wide ? 8 : 4;
    return c->time * t + c->time + c->type * 6 + c->chars + c->leap * (t + 4) +
           c->isstd + c->isut;
}

static tz_t *parse_tzif(const unsigned char *p, size_t len)
{
    counts_t c;
    int wide;
    size_t t, need;
    const unsigned char *times, *idx, *types;
    tz_t *tz;

    if (header(p, len, &c) != 0)
        return NULL;
    wide = p[4] >= '2';
    if (wide) {
        /* skip the 32-bit data, use the 64-bit one that follows */
        need = 44 + body_size(&c, 0);
        if (need > len)
            return NULL;
        p += need;
        len -= need;
        if (header(p, len, &c) != 0)
            return NULL;
    }
    t = wide ? 8 : 4;
    need = 44 + body_size(&c, wide);
    if (need > len)
        return NULL;
    times = p + 44;
    idx = times + c.time * t;
    types = idx + c.time;

    tz = calloc(1, sizeof(*tz));
    tz->ntimes = c.time;
    tz->ntypes = c.type;
    tz->times = calloc(c.time ? c.time : 1, sizeof(int64_t));
    tz->type = calloc(c.time ? c.time : 1, 1);
    tz->offs = calloc(c.type, sizeof(long));
    for (uint32_t i = 0; i < c.time; i++) {
        tz->times[i] = wide ? be64(times + i * 8) : (int32_t)be32(times + i * 4);
        tz->type[i] = idx[i];
        if (idx[i] >= c.type || (i && tz->times[i] <= tz->times[i - 1])) {
            tz_free(tz);
            return NULL;
        }
    }
    for (uint32_t i = 0; i < c.type; i++) {
        long off = (int32_t)be32(types + i * 6);
        if (off < -25 * 3600 || off > 26 * 3600) {
            tz_free(tz);
            return NULL;
        }
        tz->offs[i] = off;
    }

    /* the footer: "\n" rule "\n" */
    p += need;
    len -= need;
    if (wide && len >= 2 && p[0] == '\n') {
        const unsigned char *nl = memchr(p + 1, '\n', len - 1);
        char rule[128];
        size_t n = nl ? (size_t)(nl - p - 1) : 0;

        if (nl && n > 0 && n < sizeof(rule)) {
            memcpy(rule, p + 1, n);
            rule[n] = '\0';
            tz->has_rule = rule_parse(rule, &tz->rule) == 0;
        }
    }
    return tz;
}

static int name_valid(const char *name)
{
    size_t n = strlen(name);

    return n > 0 && n <= NAME_MAX_ && name[0] != '/' && strstr(name, "..") == NULL &&
           strspn(name, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
                        "0123456789/_+-") == n;
}

tz_t *tz_load(const char *name, char *err, size_t errlen)
{
    const char *dir = settings_getenv("TAD_ZONEINFO");
    char path[512];
    unsigned char *buf;
    size_t len;
    FILE *f;
    tz_t *tz;

    if (!name_valid(name)) {
        snprintf(err, errlen, "not a time zone name");
        return NULL;
    }
    snprintf(path, sizeof(path), "%s/%s", dir && *dir ? dir : "/usr/share/zoneinfo", name);
    f = fopen(path, "rb");
    if (f == NULL) {
        if (!strcmp(name, "UTC") || !strcmp(name, "Etc/UTC"))
            return tz_from_rule("UTC0");
        snprintf(err, errlen, "unknown time zone \"%.64s\" (no %.300s)", name, path);
        return NULL;
    }
    buf = malloc(FILE_MAX);
    len = fread(buf, 1, FILE_MAX, f);
    fclose(f);
    tz = len < FILE_MAX ? parse_tzif(buf, len) : NULL;
    free(buf);
    if (tz == NULL)
        snprintf(err, errlen, "%.300s: not a time zone file", path);
    return tz;
}

tz_t *tz_from_rule(const char *rule)
{
    tz_t *tz = calloc(1, sizeof(*tz));

    if (rule_parse(rule, &tz->rule) != 0) {
        free(tz);
        return NULL;
    }
    tz->has_rule = 1;
    return tz;
}

void tz_free(tz_t *tz)
{
    if (tz == NULL)
        return;
    free(tz->times);
    free(tz->type);
    free(tz->offs);
    free(tz);
}

long tz_offset(const tz_t *tz, time_t when)
{
    int64_t t = (int64_t)when;
    unsigned lo, hi;

    if (tz->ntimes == 0 || t >= tz->times[tz->ntimes - 1]) {
        if (tz->has_rule)
            return rule_offset(&tz->rule, t);
        if (tz->ntimes == 0)
            return tz->ntypes ? tz->offs[0] : 0;
    }
    if (t < tz->times[0])
        return tz->offs[0];
    /* the last change at or before t */
    lo = 0;
    hi = tz->ntimes - 1;
    while (lo < hi) {
        unsigned mid = lo + (hi - lo + 1) / 2;
        if (tz->times[mid] <= t)
            lo = mid;
        else
            hi = mid - 1;
    }
    return tz->offs[tz->type[lo]];
}

void tz_local(const tz_t *tz, time_t t, tz_local_t *out)
{
    int64_t local = (int64_t)t + tz_offset(tz, t);
    int64_t days = floor_div(local, 86400), y;

    date_of(days, &y, &out->month, &out->day);
    out->year = (int)y;
    out->wday = weekday(days);
    out->minute = (int)((local - days * 86400) / 60);
}
