/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/* Where calls may come from (src/sources.c). */
#include "sources.h"
#include "test.h"

#define IP(a, b, c, d) \
    ((pj_uint32_t)(a) << 24 | (pj_uint32_t)(b) << 16 | (pj_uint32_t)(c) << 8 | (d))

static void test_parse(void)
{
    static const char *const bad[] = {
        "", "x", "192.0.2", "192.0.2.256", "192.0.2.1/", "192.0.2.1/33",
        "192.0.2.1/-1", "192.0.2.1/2x", "192.0.2.1/024", "2001:db8::1",
        "sip.example.com", "192.0.2.1:5060", " 192.0.2.1",
    };
    tad_sources_t s = { 0 };

    for (unsigned i = 0; i < sizeof(bad) / sizeof(bad[0]); i++)
        CHECK(sources_add(&s, bad[i]) != 0);
    CHECK(s.count == 0);
    for (unsigned i = 0; i < TAD_SOURCES_MAX; i++)
        CHECK(sources_add(&s, "192.0.2.1") == 0);
    CHECK(sources_add(&s, "192.0.2.1") != 0);           /* full */
}

static void test_allow(void)
{
    tad_sources_t any = { 0 }, reg = { .registrar = PJ_TRUE }, net = { 0 };
    tad_sources_t all = { 0 };
    const pj_uint32_t r = IP(198, 51, 100, 7);

    CHECK(sources_allow(&any, IP(203, 0, 113, 1), 0));

    CHECK(sources_allow(&reg, r, r));
    CHECK(!sources_allow(&reg, r + 1, r));
    CHECK(!sources_allow(&reg, r, 0));                  /* not registered yet */
    CHECK(!sources_allow(&reg, 0, 0));

    CHECK(sources_add(&net, "192.0.2.16/28") == 0);
    CHECK(sources_add(&net, "203.0.113.9") == 0);
    CHECK(sources_allow(&net, IP(192, 0, 2, 16), 0));
    CHECK(sources_allow(&net, IP(192, 0, 2, 31), 0));
    CHECK(!sources_allow(&net, IP(192, 0, 2, 15), 0));
    CHECK(!sources_allow(&net, IP(192, 0, 2, 32), 0));
    CHECK(sources_allow(&net, IP(203, 0, 113, 9), 0));
    CHECK(!sources_allow(&net, IP(203, 0, 113, 8), 0));
    CHECK(!sources_allow(&net, r, r));                  /* registrar not listed */
    net.registrar = PJ_TRUE;
    CHECK(sources_allow(&net, r, r));

    CHECK(sources_add(&all, "0.0.0.0/0") == 0);
    CHECK(sources_allow(&all, IP(255, 1, 2, 3), 0));
}

int main(void)
{
    test_parse();
    test_allow();
    return TEST_RESULT();
}
