/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/* Numbers of incoming calls (src/route.c). */
#include "route.h"
#include "test.h"

static const char *norm(const char *cc, const char *in)
{
    static char out[TAD_NUM_MAX];

    route_normalize(cc, in, out);
    return out;
}

static void test_normalize(void)
{
    /* without a country code: only the form */
    CHECK_STR(norm("", "+49 30 1234567"), "+49301234567");
    CHECK_STR(norm("", "+49 (30) 123-45.67"), "+49301234567");
    CHECK_STR(norm("", "0049 30 1234567"), "+49301234567");
    CHECK_STR(norm("", "030 1234567"), "0301234567");     /* no cc: not guessed */
    CHECK_STR(norm("", "493012345678"), "493012345678");
    CHECK_STR(norm(NULL, "0049301234567"), "+49301234567");

    /* with one */
    CHECK_STR(norm("49", "030 1234567"), "+49301234567");
    CHECK_STR(norm("49", "017600000001"), "+4917600000001");
    CHECK_STR(norm("49", "493012345678"), "+493012345678");  /* E.164, no + */
    CHECK_STR(norm("49", "+493012345678"), "+493012345678");
    CHECK_STR(norm("49", "0049 30 12345678"), "+493012345678");
    CHECK_STR(norm("49", "4930"), "4930");                   /* too short to be one */
    CHECK_STR(norm("49", "12345678"), "12345678");           /* another country */
    CHECK_STR(norm("1", "212 555 0100"), "2125550100");

    /* not numbers: as they are */
    CHECK_STR(norm("49", "**71"), "**71");
    CHECK_STR(norm("49", "menu"), "menu");
    CHECK_STR(norm("49", "K0000000T1"), "K0000000T1");
    CHECK_STR(norm("49", "a.b"), "a.b");                      /* the dot stays */
    CHECK_STR(norm("49", "+"), "+");
    CHECK_STR(norm("49", ""), "");
}

static void test_match(void)
{
    const char *rest = NULL;

    CHECK(route_strength_number("+49301", "+49301") == TAD_MATCH_NUMBER);
    CHECK(route_strength_number("MENU", "menu") == TAD_MATCH_NUMBER);
    CHECK(route_strength_number("+493012", "+49301") == TAD_MATCH_NONE);
    CHECK(route_strength_prefix("+4930123", "+4930", &rest) == TAD_MATCH_PREFIX + 5);
    CHECK_STR(rest, "123");
    CHECK(route_strength_prefix("+4930123", "+4930123", &rest) == TAD_MATCH_PREFIX + 8);
    CHECK_STR(rest, "");
    CHECK(route_strength_prefix("+4930123", "+4931", &rest) == TAD_MATCH_NONE);
    CHECK(route_strength_prefix("+49", "+4930", &rest) == TAD_MATCH_NONE);
    CHECK(route_strength_prefix("+4930", "", &rest) == TAD_MATCH_NONE);
    /* a number beats a longer prefix beats a shorter one beats catch-all */
    CHECK(TAD_MATCH_NUMBER > TAD_MATCH_PREFIX + 31);
    CHECK(TAD_MATCH_PREFIX > TAD_MATCH_ANY);
}

int main(void)
{
    test_normalize();
    test_match();
    return TEST_RESULT();
}
