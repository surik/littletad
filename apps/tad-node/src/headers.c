/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/* SIP header values by name. See headers.h. */
#include <string.h>

#include "headers.h"

static const char *after_blanks(const char *p, const char *end)
{
    while (p < end && (*p == ' ' || *p == '\t'))
        p++;
    return p;
}

static int put(const char *from, const char *to, char *out, size_t size)
{
    from = after_blanks(from, to);
    while (to > from && (to[-1] == ' ' || to[-1] == '\t' ||
                         to[-1] == '\r' || to[-1] == '\n'))
        to--;
    if ((size_t)(to - from) >= size)
        return 0;
    memcpy(out, from, (size_t)(to - from));
    out[to - from] = '\0';
    return 1;
}

int sip_header(const pjsip_msg *msg, const char *name, char *out,
               size_t size)
{
    pj_str_t hname = pj_str((char *)name);
    const pjsip_hdr *h = pjsip_msg_find_hdr_by_name(msg, &hname, NULL);
    char line[512];
    const char *colon;
    int n;

    if (h == NULL || size == 0)
        return 0;
    if (h->type == PJSIP_H_OTHER) {
        /* headers pjsip does not know keep their raw value */
        const pjsip_generic_string_hdr *g = (const pjsip_generic_string_hdr *)h;
        return put(g->hvalue.ptr, g->hvalue.ptr + g->hvalue.slen, out, size);
    }
    n = pjsip_hdr_print_on((void *)h, line, sizeof(line) - 1);
    if (n <= 0)
        return 0;
    line[n] = '\0';
    colon = strchr(line, ':');
    if (colon == NULL)
        return 0;
    return put(colon + 1, line + n, out, size);
}
