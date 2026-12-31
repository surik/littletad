/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/* Scenarios (src/scenario.c): parsing, checking with errors that name the
 * place, masks, variables (SPEC L1, L6; docs/scenario.md). */
#include <stdio.h>
#include <string.h>
#include <time.h>

#include "scenario.h"
#include "test.h"

static char err[512];

static scenario_t *parse(const char *json)
{
    err[0] = '\0';
    return scenario_parse(json, err, sizeof(err));
}

/* json must be refused with an error containing want */
static void refused(const char *json, const char *want)
{
    scenario_t *sc = parse(json);

    CHECK(sc == NULL);
    if (strstr(err, want) == NULL)
        fprintf(stderr, "  error \"%s\" does not contain \"%s\"\n", err, want);
    CHECK(strstr(err, want) != NULL);
    scenario_free(sc);
}

#define DOC(blocks) "{\"format\": 1, \"start\": \"a\", \"blocks\": {" blocks "}}"

static void test_demo_menu(void)
{
    scenario_t *sc = parse(
        "{\"format\": 1, \"start\": \"answer\", \"name\": \"demo\", \"blocks\": {"
        " \"answer\": {\"type\": \"answer\", \"ring_s\": 1, \"next\": \"main\"},"
        " \"main\": {\"type\": \"menu\", \"name\": \"Main menu\", \"ui\": {\"x\": 1},"
        "   \"prompt\": {\"files\": [\"menu.wav\"], \"loop\": true},"
        "   \"options\": [{\"keys\": \"1\", \"next\": \"info\"},"
        "                 {\"keys\": \"2??\", \"next\": \"pin\"},"
        "                 {\"keys\": \"9%\", \"next\": \"end\"}],"
        "   \"invalid\": {\"files\": [\"wrong.wav\"]},"
        "   \"silence\": {\"s\": 60, \"next\": \"end\"}},"
        " \"info\": {\"type\": \"message\", \"files\": [\"a.wav\", \"b.wav\"], \"next\": \"main\"},"
        " \"pin\": {\"type\": \"input\", \"digits\": 4, \"save_as\": \"pin\","
        "   \"accept\": [\"1234\", \"5678\"],"
        "   \"next\": \"room\", \"attempts\": 3, \"exhausted\": \"end\"},"
        " \"room\": {\"type\": \"room\", \"room\": \"room-${pin}-${header.P-Tag}\","
        "   \"role\": \"listener\", \"announce\": [\"joined.wav\"]},"
        " \"call\": {\"type\": \"dial\", \"uri\": \"sip:${digits}@pbx\", \"failed\": \"end\"},"
        " \"end\": {\"type\": \"hangup\"}}}");
    const sc_block_t *b;
    char unreachable[64];

    CHECK(sc != NULL);
    if (sc == NULL) {
        fprintf(stderr, "  %s\n", err);
        return;
    }
    CHECK(sc->count == 7);
    CHECK(strcmp(sc->blocks[sc->start].id, "answer") == 0);
    CHECK(sc->blocks[sc->start].ring_s == 1 &&
          sc->blocks[sc->start].pause_ms == SC_ANSWER_PAUSE_MS);

    b = &sc->blocks[scenario_find(sc, "main")];
    CHECK(b->type == SC_MENU && b->option_count == 3 && b->play.loop);
    CHECK(strcmp(b->options[1].keys, "2??") == 0);
    CHECK(b->options[1].next == scenario_find(sc, "pin"));
    CHECK(b->invalid_play.count == 1 && b->invalid_next == -1);
    CHECK(b->silence_s == 60 && b->silence_next == scenario_find(sc, "end"));

    b = &sc->blocks[scenario_find(sc, "pin")];
    CHECK(b->type == SC_INPUT && strcmp(b->mask, "????") == 0);
    CHECK(strcmp(b->save_as, "pin") == 0 && b->attempts == 3);
    CHECK(b->accept_count == 2 && strcmp(b->accept[1], "5678") == 0);

    b = &sc->blocks[scenario_find(sc, "room")];
    CHECK(b->listener && b->announce.count == 1 && b->full == -1);
    CHECK(sc->header_count == 1 && strcmp(sc->headers[0], "P-Tag") == 0);

    b = &sc->blocks[scenario_find(sc, "end")];
    CHECK(b->code == 486);

    CHECK(scenario_unreachable(sc, unreachable, sizeof(unreachable)) == 1);
    CHECK(strcmp(unreachable, "call") == 0);
    scenario_free(sc);
}

static void test_errors_name_the_place(void)
{
    refused("{\"format\": 1,", "not valid JSON");
    refused("[]", "a JSON object");
    refused("{\"format\": 2, \"start\": \"a\", \"blocks\": {}}", "format");
    refused(DOC("\"a\": {\"type\": \"hangup\"}") "x", "not valid JSON");
    refused("{\"format\": 1, \"start\": \"b\", \"blocks\": {\"a\": {\"type\": \"hangup\"}}}",
            "start: no block \"b\"");
    refused(DOC("\"a\": {\"type\": \"jump\"}"), "blocks.a.type");
    refused(DOC("\"a\": {\"type\": \"hangup\", \"cod\": 486}"),
            "blocks.a.cod: unknown field");
    refused(DOC("\"a\": {\"type\": \"message\", \"files\": [\"x.wav\"], \"next\": \"mian\"}"),
            "blocks.a.next: no block \"mian\"");
    refused(DOC("\"a\": {\"type\": \"message\", \"files\": []}"),
            "blocks.a.files: a list of 1..16");
    refused(DOC("\"a\": {\"type\": \"menu\", \"options\": [{\"keys\": \"1\", \"next\": \"a\"},"
                "{\"keys\": \"1x\", \"next\": \"a\"}]}"),
            "blocks.a.options[1].keys: invalid mask");
    refused(DOC("\"a\": {\"type\": \"menu\", \"options\": [{\"keys\": \"%1\", \"next\": \"a\"}]}"),
            "invalid mask");
    refused(DOC("\"a\": {\"type\": \"input\", \"digits\": 4, \"mask\": \"??\", \"next\": \"a\"}"),
            "exactly one of digits, mask, until");
    refused(DOC("\"a\": {\"type\": \"input\", \"digits\": 4, \"accept\": [], \"next\": \"a\"}"),
            "blocks.a.accept: a list of 1..32");
    refused(DOC("\"a\": {\"type\": \"input\", \"digits\": 4, \"accept\": [\"1234\", 5678], \"next\": \"a\"}"),
            "blocks.a.accept[1]: keys");
    refused(DOC("\"a\": {\"type\": \"input\", \"digits\": 4, \"accept\": [\"12?4\"], \"next\": \"a\"}"),
            "blocks.a.accept[0]: keys");
    refused(DOC("\"a\": {\"type\": \"input\", \"digits\": 4, \"accept\": [\"123\"], \"next\": \"a\"}"),
            "blocks.a.accept[0]: cannot be typed");
    refused(DOC("\"a\": {\"type\": \"input\", \"until\": \"#\", \"accept\": [\"1#2\"], \"next\": \"a\"}"),
            "blocks.a.accept[0]: cannot be typed");
    refused(DOC("\"a\": {\"type\": \"menu\", \"accept\": [\"1\"], \"options\": [{\"keys\": \"1\", \"next\": \"a\"}]}"),
            "blocks.a.accept: unknown field");
    refused(DOC("\"a\": {\"type\": \"input\", \"until\": \"5\", \"next\": \"a\"}"),
            "blocks.a.until");
    refused(DOC("\"a\": {\"type\": \"input\", \"digits\": 4, \"next\": \"a\","
                " \"silence\": {\"next\": \"a\"}}"),
            "blocks.a.silence.s: required");
    refused(DOC("\"a\": {\"type\": \"input\", \"digits\": 4, \"next\": \"a\", \"exhausted\": \"a\"}"),
            "exhausted: needs attempts");
    refused(DOC("\"a\": {\"type\": \"wait\", \"s\": 0, \"next\": \"a\"}"),
            "blocks.a.s: a whole number 1..3600");
    refused(DOC("\"a\": {\"type\": \"tone\", \"tone\": \"siren\"}"), "blocks.a.tone");
    refused(DOC("\"a\": {\"type\": \"room\", \"room\": \"r-${pin\"}"),
            "blocks.a.room: bad variable");
    refused(DOC("\"a\": {\"type\": \"room\", \"room\": \"r\", \"role\": \"boss\"}"),
            "blocks.a.role: speaker or listener");
    refused(DOC("\"a b\": {\"type\": \"hangup\"}"), "bad block id");
    refused(DOC("\"a\": {\"type\": \"hangup\", \"code\": 200}"), "blocks.a.code");
}

static void test_masks(void)
{
    CHECK(sc_mask_match("1", "1"));
    CHECK(!sc_mask_match("1", "2"));
    CHECK(!sc_mask_match("1", "12"));
    CHECK(!sc_mask_match("12", "1"));
    CHECK(sc_mask_match("123#", "123#"));
    CHECK(sc_mask_match("1??", "123"));
    CHECK(sc_mask_match("?", "*"));
    CHECK(!sc_mask_match("1??", "12"));
    CHECK(!sc_mask_match("1??", "1234"));
    CHECK(sc_mask_match("%", ""));
    CHECK(sc_mask_match("%", "123"));
    CHECK(sc_mask_match("9%", "9"));
    CHECK(sc_mask_match("9%", "9123"));
    CHECK(!sc_mask_match("9%", "8123"));

    CHECK(sc_mask_can_grow("1??", "12"));
    CHECK(!sc_mask_can_grow("1??", "123"));
    CHECK(!sc_mask_can_grow("1??", "2"));
    CHECK(sc_mask_can_grow("9%", "9"));
    CHECK(!sc_mask_can_grow("1", "1"));

    CHECK(sc_mask_valid("12#*AD?%"));
    CHECK(!sc_mask_valid(""));
    CHECK(!sc_mask_valid("1E"));
    CHECK(!sc_mask_valid("%1"));
}

static const char *vars(void *user, const char *name)
{
    (void)user;
    if (strcmp(name, "pin") == 0)
        return "1234";
    if (strcmp(name, "header.X-Id") == 0)
        return "abc";
    return NULL;
}

static void test_expand(void)
{
    char out[32];

    sc_expand("room-${pin}", &vars, NULL, out, sizeof(out));
    CHECK_STR(out, "room-1234");
    sc_expand("${header.X-Id}/${nope}/$x/${", &vars, NULL, out, sizeof(out));
    CHECK_STR(out, "abc//$x/${");
    sc_expand("${pin}${pin}${pin}", &vars, NULL, out, 7);
    CHECK_STR(out, "123412");
}

static time_t utc(int y, int mo, int d, int h, int mi)
{
    struct tm tm = { .tm_year = y - 1900, .tm_mon = mo - 1, .tm_mday = d,
                     .tm_hour = h, .tm_min = mi };
    return timegm(&tm);
}

#define HOURS(zone, extra) \
    DOC("\"a\": {\"type\": \"hours\", \"timezone\": \"" zone "\"," \
        " \"week\": {\"mon\": [\"09:00-12:00\", \"13:00-17:00\"], \"sat\": [\"10:00-24:00\"]}," \
        " \"holidays\": [\"12-25\", \"2027-01-04\"]," \
        " \"open\": \"o\", \"closed\": \"c\"" extra "}," \
        " \"o\": {\"type\": \"hangup\"}, \"c\": {\"type\": \"hangup\"}," \
        " \"h\": {\"type\": \"hangup\"}")

/* The hours block: weekdays and spans in the block's zone, holidays first. */
static void test_hours(void)
{
    scenario_t *sc = parse(HOURS("UTC", ", \"holiday\": \"h\""));
    const sc_block_t *b;
    int o, c, h;
    char out[64];

    CHECK(sc != NULL);
    if (!sc) {
        fprintf(stderr, "  %s\n", err);
        return;
    }
    b = &sc->blocks[scenario_find(sc, "a")];
    o = scenario_find(sc, "o");
    c = scenario_find(sc, "c");
    h = scenario_find(sc, "h");
    CHECK(b->type == SC_HOURS);
    CHECK_STR(sc_type_name(b->type), "hours");
    CHECK(scenario_unreachable(sc, out, sizeof(out)) == 0);

    /* Monday 2027-01-11 */
    CHECK(sc_hours_next(b, utc(2027, 1, 11, 8, 59)) == c);
    CHECK(sc_hours_next(b, utc(2027, 1, 11, 9, 0)) == o);
    CHECK(sc_hours_next(b, utc(2027, 1, 11, 11, 59)) == o);
    CHECK(sc_hours_next(b, utc(2027, 1, 11, 12, 30)) == c);     /* lunch */
    CHECK(sc_hours_next(b, utc(2027, 1, 11, 16, 59)) == o);
    CHECK(sc_hours_next(b, utc(2027, 1, 11, 17, 0)) == c);
    /* Tuesday: not listed, closed; Saturday until midnight */
    CHECK(sc_hours_next(b, utc(2027, 1, 12, 10, 0)) == c);
    CHECK(sc_hours_next(b, utc(2027, 1, 16, 23, 59)) == o);
    CHECK(sc_hours_next(b, utc(2027, 1, 17, 0, 0)) == c);
    /* holidays: a Monday that is one, and 25 December of any year (a Saturday in 2027) */
    CHECK(sc_hours_next(b, utc(2027, 1, 4, 10, 0)) == h);
    CHECK(sc_hours_next(b, utc(2027, 12, 25, 11, 0)) == h);
    CHECK(sc_hours_next(b, utc(2028, 1, 4, 10, 0)) == c);       /* a Tuesday */
    scenario_free(sc);

    /* without a holiday block holidays are closed */
    sc = parse(HOURS("UTC", ""));
    CHECK(sc != NULL);
    if (sc) {
        b = &sc->blocks[scenario_find(sc, "a")];
        CHECK(sc_hours_next(b, utc(2027, 1, 4, 10, 0)) == scenario_find(sc, "c"));
        CHECK(scenario_unreachable(sc, out, sizeof(out)) == 1);
        CHECK_STR(out, "h");
        scenario_free(sc);
    }

    /* in Berlin the same Monday opens at 08:00 UTC in winter, 07:00 in summer */
    sc = parse(HOURS("Europe/Berlin", ""));
    if (sc == NULL) {
        printf("Europe/Berlin not loaded (%s): skipped\n", err);
    } else {
        b = &sc->blocks[scenario_find(sc, "a")];
        o = scenario_find(sc, "o");
        c = scenario_find(sc, "c");
        CHECK(sc_hours_next(b, utc(2027, 1, 11, 7, 59)) == c);
        CHECK(sc_hours_next(b, utc(2027, 1, 11, 8, 0)) == o);
        CHECK(sc_hours_next(b, utc(2027, 7, 12, 6, 59)) == c);
        CHECK(sc_hours_next(b, utc(2027, 7, 12, 7, 0)) == o);
        /* Saturday 24:00 in Berlin is 23:00 UTC in winter */
        CHECK(sc_hours_next(b, utc(2027, 1, 16, 22, 59)) == o);
        CHECK(sc_hours_next(b, utc(2027, 1, 16, 23, 0)) == c);
        scenario_free(sc);
    }
}

static void test_hours_errors(void)
{
#define H(fields) DOC("\"a\": {\"type\": \"hours\", " fields "}, \"b\": {\"type\": \"hangup\"}")
#define OK_TARGETS "\"open\": \"b\", \"closed\": \"b\""
    refused(H("\"week\": {}, " OK_TARGETS), "blocks.a.timezone: required");
    refused(H("\"timezone\": \"Mars/Olympus\", \"week\": {}, " OK_TARGETS),
            "blocks.a.timezone: unknown time zone \"Mars/Olympus\"");
    refused(H("\"timezone\": \"../../etc/passwd\", \"week\": {}, " OK_TARGETS),
            "blocks.a.timezone: not a time zone name");
    refused(H("\"timezone\": \"UTC\", " OK_TARGETS), "blocks.a.week: required");
    refused(H("\"timezone\": \"UTC\", \"week\": {\"monday\": []}, " OK_TARGETS),
            "blocks.a.week.monday: not a weekday");
    refused(H("\"timezone\": \"UTC\", \"week\": {\"mon\": [\"9:00-17:00\"]}, " OK_TARGETS),
            "blocks.a.week.mon[0]: a span");
    refused(H("\"timezone\": \"UTC\", \"week\": {\"mon\": [\"09:00-09:00\"]}, " OK_TARGETS),
            "blocks.a.week.mon[0]");
    refused(H("\"timezone\": \"UTC\", \"week\": {\"mon\": [\"22:00-24:30\"]}, " OK_TARGETS),
            "blocks.a.week.mon[0]");
    refused(H("\"timezone\": \"UTC\", \"week\": {\"mon\": \"09:00-17:00\"}, " OK_TARGETS),
            "blocks.a.week.mon: a list");
    refused(H("\"timezone\": \"UTC\", \"week\": {}, \"holidays\": [\"2027-02-29\"], " OK_TARGETS),
            "blocks.a.holidays[0]: a date");
    refused(H("\"timezone\": \"UTC\", \"week\": {}, \"holidays\": [\"25.12\"], " OK_TARGETS),
            "blocks.a.holidays[0]");
    refused(H("\"timezone\": \"UTC\", \"week\": {}, \"open\": \"b\""),
            "blocks.a.closed: required");
    refused(H("\"timezone\": \"UTC\", \"week\": {}, \"days\": 1, " OK_TARGETS),
            "blocks.a.days: unknown field");
    /* hours blocks that send a call round to each other */
    refused(DOC("\"a\": {\"type\": \"hours\", \"timezone\": \"UTC\", \"week\": {},"
                " \"open\": \"b\", \"closed\": \"x\"},"
                " \"b\": {\"type\": \"hours\", \"timezone\": \"UTC\", \"week\": {},"
                " \"open\": \"x\", \"closed\": \"a\"},"
                " \"x\": {\"type\": \"hangup\"}"),
            "hours blocks lead back here");
    refused(DOC("\"a\": {\"type\": \"hours\", \"timezone\": \"UTC\", \"week\": {},"
                " \"open\": \"a\", \"closed\": \"x\"}, \"x\": {\"type\": \"hangup\"}"),
            "blocks.a: hours blocks lead back here");
#undef H
#undef OK_TARGETS
}

/* The record block: defaults, every field, errors. */
static void test_record(void)
{
#define X " \"x\": {\"type\": \"hangup\"}, \"y\": {\"type\": \"hangup\"}"
#define REC(more) DOC("\"a\": {\"type\": \"record\"" more "}," X)
    scenario_t *sc = parse(REC(""));
    const sc_block_t *b;
    char un[32];

    CHECK(sc != NULL);
    if (sc) {
        b = &sc->blocks[scenario_find(sc, "a")];
        CHECK(b->type == SC_RECORD && b->play.count == 0 && b->beep == 1);
        CHECK_STR(sc_type_name(b->type), "record");
        CHECK_STR(b->mailbox, "main");
        CHECK(b->until == '#' && b->max_s == 120 && b->min_s == 0);
        CHECK(b->silence_s == 5 && b->max_messages == 100);
        CHECK(b->next == -1 && b->empty == -1 && b->full == -1);
        scenario_free(sc);
    }
    sc = parse(REC(", \"prompt\": {\"files\": [\"hi.wav\"]}, \"mailbox\": \"home\","
                   " \"beep\": false, \"until\": \"*\", \"max_s\": 30, \"min_s\": 2,"
                   " \"silence_s\": 0, \"max_messages\": 5, \"empty\": \"x\","
                   " \"full\": \"y\""));
    CHECK(sc != NULL);
    if (sc) {
        b = &sc->blocks[scenario_find(sc, "a")];
        CHECK(b->play.count == 1 && b->beep == 0 && b->until == '*');
        CHECK_STR(b->mailbox, "home");
        CHECK(b->max_s == 30 && b->min_s == 2 && b->silence_s == 0);
        CHECK(b->max_messages == 5);
        CHECK(b->empty == scenario_find(sc, "x"));
        CHECK(b->full == scenario_find(sc, "y"));
        CHECK(scenario_unreachable(sc, un, sizeof(un)) == 0);
        scenario_free(sc);
    }
    /* the mailbox is a directory name */
    refused(REC(", \"mailbox\": \"../x\""), "blocks.a.mailbox: a name");
    refused(REC(", \"mailbox\": \"\""), "blocks.a.mailbox: a name");
    refused(REC(", \"until\": \"1\""), "blocks.a.until");
    refused(REC(", \"max_s\": 601"), "blocks.a.max_s: a whole number 1..600");
    refused(DOC("\"a\": {\"type\": \"answer\", \"pause_ms\": 5001, \"next\": \"e\"},"
                " \"e\": {\"type\": \"hangup\"}"),
            "blocks.a.pause_ms: a whole number 0..5000");
    refused(REC(", \"prompt\": {\"files\": [\"a\"], \"loop\": true}"),
            "blocks.a.prompt.loop");
    refused(REC(", \"next\": \"nope\""), "blocks.a.next: no block");
    refused(REC(", \"files\": []"), "blocks.a.files: unknown field");
#undef REC
#undef X
}

/* room: one it names, or the one of the PIN the caller types */
static void test_room(void)
{
#define ROOM(more) DOC("\"a\": {\"type\": \"room\"" more "}, \"x\": {\"type\": \"hangup\"}")
    scenario_t *sc = parse(ROOM(", \"by_pin\": true, \"prompt\": {\"files\": [\"p.wav\"]},"
                                " \"invalid\": {\"files\": [\"w.wav\"]}, \"exhausted\": \"x\","
                                " \"announce\": [\"j.wav\"], \"full\": \"x\""));
    const sc_block_t *b;

    CHECK(sc != NULL);
    if (sc) {
        b = &sc->blocks[scenario_find(sc, "a")];
        CHECK(b->type == SC_ROOM && b->by_pin && b->room == NULL);
        CHECK(b->attempts == 3 && b->play.count == 1 && b->invalid_play.count == 1);
        CHECK(b->announce.count == 1);
        CHECK(b->exhausted == scenario_find(sc, "x") && b->full == b->exhausted);
        scenario_free(sc);
    }
    sc = parse(ROOM(", \"by_pin\": false, \"room\": \"meeting\""));
    CHECK(sc != NULL);
    if (sc) {
        b = &sc->blocks[scenario_find(sc, "a")];
        CHECK(!b->by_pin && b->attempts == 0);
        CHECK_STR(b->room, "meeting");
        scenario_free(sc);
    }
    refused(ROOM(""), "blocks.a.room: required");
    refused(ROOM(", \"by_pin\": 1, \"room\": \"m\""), "blocks.a.by_pin: true or false");
    sc = parse(ROOM(", \"by_pin\": true, \"rooms\": [\"meeting\", \"club\"]"));
    CHECK(sc != NULL);
    if (sc) {
        CHECK(sc->blocks[0].room_count == 2 && !strcmp(sc->blocks[0].rooms[1], "club"));
        scenario_free(sc);
    }
    refused(ROOM(", \"by_pin\": true, \"room\": \"m\""), "blocks.a.room: unknown field");
    refused(ROOM(", \"by_pin\": true, \"rooms\": []"), "blocks.a.rooms: a list");
    refused(ROOM(", \"by_pin\": true, \"rooms\": [1]"), "blocks.a.rooms[0]: the id");
    refused(ROOM(", \"room\": \"m\", \"rooms\": [\"m\"]"), "blocks.a.rooms: unknown field");
    refused(ROOM(", \"by_pin\": true, \"role\": \"listener\""), "blocks.a.role: unknown field");
    refused(ROOM(", \"room\": \"m\", \"prompt\": {\"files\": [\"p\"]}"), "blocks.a.prompt: unknown field");
#undef ROOM
}

int main(void)
{
    test_room();
    test_record();
    test_hours();
    test_hours_errors();
    test_demo_menu();
    test_errors_name_the_place();
    test_masks();
    test_expand();
    return TEST_RESULT();
}
