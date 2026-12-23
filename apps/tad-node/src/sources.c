/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
#include "sources.h"

#include <arpa/inet.h>
#include <string.h>

int sources_add(tad_sources_t *s, const char *text)
{
    char addr[INET_ADDRSTRLEN];
    const char *slash = strchr(text, '/');
    size_t n = slash ? (size_t)(slash - text) : strlen(text);
    unsigned bits = 32;
    struct in_addr in;

    if (s->count == TAD_SOURCES_MAX || n >= sizeof(addr))
        return -1;
    memcpy(addr, text, n);
    addr[n] = '\0';
    if (inet_pton(AF_INET, addr, &in) != 1)
        return -1;
    if (slash) {
        const char *p = slash + 1;
        size_t len = strlen(p);

        if (len < 1 || len > 2 || strspn(p, "0123456789") != len)
            return -1;
        bits = 0;
        for (; *p; p++)
            bits = bits * 10 + (unsigned)(*p - '0');
        if (bits > 32)
            return -1;
    }
    s->net[s->count].mask = bits ? 0xffffffffu << (32 - bits) : 0;
    s->net[s->count].net = ntohl(in.s_addr) & s->net[s->count].mask;
    s->count++;
    return 0;
}

pj_bool_t sources_allow(const tad_sources_t *s, pj_uint32_t addr,
                        pj_uint32_t registrar)
{
    if (!s->registrar && s->count == 0)
        return PJ_TRUE;
    if (s->registrar && registrar != 0 && addr == registrar)
        return PJ_TRUE;
    for (unsigned i = 0; i < s->count; i++)
        if ((addr & s->net[i].mask) == s->net[i].net)
            return PJ_TRUE;
    return PJ_FALSE;
}
