/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/* WebSocket framing and handshake helpers (ws.c), call ids (remote.c). */
#include <stdint.h>
#include <pjlib.h>

#include "test.h"
#include "ws.h"
#include "remote.h"
#include "session.h"

static void test_url(void)
{
    char host[64], path[64];
    int port, tls;

    CHECK(ws_parse_url("ws://control:8080/v1/node", &tls, host, sizeof(host), &port,
                       path, sizeof(path)) == 0);
    CHECK_STR(host, "control");
    CHECK(port == 8080);
    CHECK_STR(path, "/v1/node");

    CHECK(ws_parse_url("ws://10.0.0.1", &tls, host, sizeof(host), &port,
                       path, sizeof(path)) == 0);
    CHECK_STR(host, "10.0.0.1");
    CHECK(port == 80);
    CHECK_STR(path, "/");

    CHECK(!tls);
    CHECK(ws_parse_url("wss://pbx.example.org/v1/node", &tls, host, sizeof(host),
                       &port, path, sizeof(path)) == 0);
    CHECK(tls && port == 443);
    CHECK_STR(host, "pbx.example.org");
    CHECK(ws_parse_url("wss://x:8443/", &tls, host, sizeof(host), &port, path, sizeof(path)) == 0);
    CHECK(tls && port == 8443);
    CHECK(ws_parse_url("https://x/", &tls, host, sizeof(host), &port, path, sizeof(path)) != 0);
    CHECK(ws_parse_url("wss://user@x/", &tls, host, sizeof(host), &port, path, sizeof(path)) != 0);
    CHECK(ws_parse_url("ws://:80/", &tls, host, sizeof(host), &port, path, sizeof(path)) != 0);
    CHECK(ws_parse_url("ws://x:0/", &tls, host, sizeof(host), &port, path, sizeof(path)) != 0);
    CHECK(ws_parse_url("ws://x:99999/", &tls, host, sizeof(host), &port, path, sizeof(path)) != 0);
    CHECK(ws_parse_url("ws://x:12a/", &tls, host, sizeof(host), &port, path, sizeof(path)) != 0);
}

static void test_accept(void)
{
    char out[29];

    /* RFC 6455, section 1.3 */
    ws_accept_key("dGhlIHNhbXBsZSBub25jZQ==", out);
    CHECK_STR(out, "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=");
}

static void test_header_roundtrip(void)
{
    static const uint64_t lens[] = { 0, 1, 125, 126, 127, 65535, 65536, WS_MAX_MESSAGE };
    const uint8_t mask[4] = { 1, 2, 3, 4 };

    for (unsigned i = 0; i < sizeof(lens) / sizeof(lens[0]); i++) {
        for (int m = 0; m < 2; m++) {
            uint8_t buf[14];
            ws_frame_t f;
            size_t n = ws_frame_header(buf, WS_OP_TEXT, lens[i], m ? mask : NULL);

            CHECK(n == (lens[i] < 126 ? 2 : lens[i] <= 0xffff ? 4 : 10) + (m ? 4u : 0u));
            CHECK(ws_frame_parse(buf, n - 1, &f) == 0);     /* one byte short */
            CHECK(ws_frame_parse(buf, n, &f) == 1);
            CHECK(f.fin && f.opcode == WS_OP_TEXT && f.len == lens[i]);
            CHECK(f.header == n && f.masked == m);
            if (m)
                CHECK(memcmp(f.mask, mask, 4) == 0);
        }
    }
}

static void test_masked_hello(void)
{
    /* RFC 6455, section 5.7: a masked "Hello" */
    uint8_t frame[] = { 0x81, 0x85, 0x37, 0xfa, 0x21, 0x3d,
                        0x7f, 0x9f, 0x4d, 0x51, 0x58 };
    ws_frame_t f;

    CHECK(ws_frame_parse(frame, sizeof(frame), &f) == 1);
    CHECK(f.len == 5 && f.masked && f.header == 6);
    ws_mask(frame + f.header, 5, f.mask, 0);
    CHECK(memcmp(frame + f.header, "Hello", 5) == 0);

    /* masking in two pieces gives the same result */
    uint8_t a[5] = { 'H', 'e', 'l', 'l', 'o' }, b[5];
    memcpy(b, a, 5);
    ws_mask(a, 5, f.mask, 0);
    ws_mask(b, 2, f.mask, 0);
    ws_mask(b + 2, 3, f.mask, 2);
    CHECK(memcmp(a, b, 5) == 0);
}

static void test_bad_frames(void)
{
    ws_frame_t f;
    uint8_t rsv[] = { 0xC1, 0x00 };                 /* RSV1 set */
    uint8_t long_ping[] = { 0x89, 0x7E, 0x00, 0x7E };   /* ping, 126 bytes */
    uint8_t frag_close[] = { 0x08, 0x00 };          /* close without FIN */
    uint8_t huge[] = { 0x81, 0x7F, 0, 0, 0, 0, 0x7F, 0xFF, 0xFF, 0xFF };

    CHECK(ws_frame_parse(rsv, sizeof(rsv), &f) == -1);
    CHECK(ws_frame_parse(long_ping, sizeof(long_ping), &f) == -1);
    CHECK(ws_frame_parse(frag_close, sizeof(frag_close), &f) == -1);
    CHECK(ws_frame_parse(huge, sizeof(huge), &f) == -1);
}

static void test_uuid(void)
{
    char a[37], b[37];

    session_new_uuid(a);
    session_new_uuid(b);
    CHECK(strlen(a) == 36);
    CHECK(a[8] == '-' && a[13] == '-' && a[18] == '-' && a[23] == '-');
    CHECK(a[14] == '7');                            /* version 7 */
    CHECK(strchr("89ab", a[19]) != NULL);           /* RFC 9562 variant */
    CHECK(strcmp(a, b) != 0);
    CHECK(memcmp(a, b, 8) <= 0);                    /* time-ordered */
}

int main(void)
{
    pj_init();
    test_url();
    test_accept();
    test_header_roundtrip();
    test_masked_hello();
    test_bad_frames();
    test_uuid();
    return TEST_RESULT();
}
