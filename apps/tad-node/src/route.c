/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
#include "route.h"

#include <ctype.h>
#include <string.h>
#include <strings.h>

pj_bool_t route_is_number(const char *s)
{
    if (*s == '+')
        s++;
    if (*s == '\0')
        return PJ_FALSE;
    for (; *s; s++)
        if (!isdigit((unsigned char)*s))
            return PJ_FALSE;
    return PJ_TRUE;
}

static void put(char *out, const char *a, const char *b)
{
    size_t n = 0;

    for (; *a && n < TAD_NUM_MAX - 1; a++)
        out[n++] = *a;
    for (; *b && n < TAD_NUM_MAX - 1; b++)
        out[n++] = *b;
    out[n] = '\0';
}

void route_normalize(const char *cc, const char *in, char *out)
{
    char s[TAD_NUM_MAX * 2];
    size_t n = 0;
    size_t cclen = cc ? strlen(cc) : 0;

    for (const char *p = in; *p && n < sizeof(s) - 1; p++)
        if (!strchr(" -/.()", *p))
            s[n++] = *p;
    s[n] = '\0';
    if (n == 0 || n >= TAD_NUM_MAX || !route_is_number(s)) {
        put(out, in, "");
        return;
    }
    if (s[0] == '+') {
        put(out, s, "");
    } else if (s[0] == '0' && s[1] == '0') {
        put(out, "+", s + 2);
    } else if (cclen && s[0] == '0') {
        char head[16] = "+";

        strncat(head, cc, sizeof(head) - 2);
        put(out, head, s + 1);
    } else if (cclen && n >= cclen + 6 && strncmp(s, cc, cclen) == 0) {
        put(out, "+", s);
    } else {
        put(out, s, "");
    }
}

unsigned route_strength_number(const char *num, const char *number)
{
    return strcasecmp(num, number) == 0 ? TAD_MATCH_NUMBER : TAD_MATCH_NONE;
}

unsigned route_strength_prefix(const char *num, const char *prefix,
                               const char **rest)
{
    size_t n = strlen(prefix);

    if (n == 0 || strncasecmp(num, prefix, n) != 0)
        return TAD_MATCH_NONE;
    if (rest)
        *rest = num + n;
    return TAD_MATCH_PREFIX + (unsigned)n;
}
