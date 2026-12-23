/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/* JSON log lines (src/log.c). */
#include <stdio.h>
#include <string.h>

#include <pj/log.h>

#include "log.h"
#include "test.h"

static char line[1024];

/* What the writer makes of a message pjlib decorated with its sender. */
static const char *json(int level, const char *sender, const char *msg)
{
    char data[512];
    FILE *f = tmpfile();
    size_t n;

    snprintf(data, sizeof(data), "%*.*s %s", PJ_LOG_SENDER_WIDTH,
             PJ_LOG_SENDER_WIDTH, sender, msg);
    tad_log_json_write(f, level, data, (int)strlen(data));
    rewind(f);
    n = fread(line, 1, sizeof(line) - 1, f);
    line[n] = '\0';
    fclose(f);
    return line;
}

/* the part after the time */
static const char *rest(const char *s)
{
    const char *p = strstr(s, "\",\"level\"");
    return p ? p + 2 : "";
}

static void test_lines(void)
{
    const char *s;

    pj_log_set_decor(PJ_LOG_HAS_SENDER);

    s = json(3, "node.c", "ready: SIP udp port 5060");
    CHECK(strncmp(s, "{\"time\":\"", 9) == 0);
    CHECK(s[9 + 4] == '-' && s[9 + 10] == 'T' && s[9 + 23] == 'Z');
    CHECK_STR(rest(s), "\"level\":\"INFO\",\"app\":\"node\",\"src\":\"node.c\","
              "\"msg\":\"ready: SIP udp port 5060\"}\n");

    s = json(1, "accounts.c", "cannot add \"x\"\tnow\\");
    CHECK_STR(rest(s), "\"level\":\"ERROR\",\"app\":\"node\",\"src\":\"accounts.c\","
              "\"msg\":\"cannot add \\\"x\\\"\\tnow\\\\\"}\n");

    /* the call's uuid gets its own field */
    s = json(4, "session.c", "01a2942c-df05-7297-8442-2977bc52b4b6: digit 3");
    CHECK_STR(rest(s), "\"level\":\"DEBUG\",\"app\":\"node\",\"src\":\"session.c\","
              "\"call\":\"01a2942c-df05-7297-8442-2977bc52b4b6\","
              "\"msg\":\"01a2942c-df05-7297-8442-2977bc52b4b6: digit 3\"}\n");
    s = json(2, "room.c", "01a2942c-df05-7297-8442-2977bc52b4b6x left");
    CHECK(strstr(s, "\"call\"") == NULL);
    CHECK(strstr(s, "\"level\":\"WARN\"") != NULL);

    /* a call dump: lines and control bytes stay inside the string */
    s = json(3, "pjsua_media.c", "[DISCONNECTED]\n  #0 audio G722\x01\n");
    CHECK_STR(rest(s), "\"level\":\"INFO\",\"app\":\"node\",\"src\":\"pjsua_media.c\","
              "\"msg\":\"[DISCONNECTED]\\n  #0 audio G722\\u0001\"}\n");

    /* a sender longer than its column is cut, as pjlib does */
    s = json(3, "a_very_long_sender_name_for_the_column.c", "hi");
    CHECK(strstr(s, "\"src\":\"a_very_long_se") != NULL);
    CHECK(strstr(s, "\"msg\":\"hi\"") != NULL);

    /* lines without the decoration (pjsua_dump) keep all their text */
    pj_log_set_decor(0);
    s = json(3, "x", "abc");
    CHECK(strstr(s, "\"src\"") == NULL);
    CHECK(strstr(s, "x abc\"}") != NULL && strstr(s, "\"msg\":\" ") != NULL);
}

static void test_format_names(void)
{
    CHECK(tad_log_format("text") == TAD_LOG_TEXT);
    CHECK(tad_log_format("json") == TAD_LOG_JSON);
    CHECK(tad_log_format("JSON") < 0);
    CHECK(tad_log_format("") < 0);
}

int main(void)
{
    test_lines();
    test_format_names();
    return TEST_RESULT();
}
