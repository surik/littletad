/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
#ifndef TAD_WS_H
#define TAD_WS_H

/*
 * WebSocket client (RFC 6455), text messages only. libcurl makes the
 * connection, for wss:// with TLS, where the server's certificate and the
 * name in it are always checked.
 *
 * The client runs in its own thread: it connects, keeps the connection
 * alive with pings and reconnects with exponential backoff and jitter
 * after any loss. Callbacks run on that thread. ws_send_text() may be
 * called from any thread.
 */

#include <stddef.h>
#include <stdint.h>
#include <pj/types.h>
#include <pj/pool.h>

typedef struct ws_client ws_client_t;

#define WS_CLOSE_BAD_AUTH 4001

typedef struct {
    /* connected and upgraded */
    void      (*on_open)(ws_client_t *ws, void *user);
    /* a complete text message; text is NUL-terminated */
    void      (*on_message)(ws_client_t *ws, const char *text, size_t len,
                            void *user);
    /* the connection is gone (or never came up). code: the peer's close
     * code, WS_CLOSE_BAD_AUTH when it answered 401, or 1006 when there was
     * none. Return PJ_FALSE to stop
     * reconnecting. */
    pj_bool_t (*on_close)(ws_client_t *ws, int code, void *user);
} ws_callbacks_t;

typedef struct {
    const char *url;            /* ws:// or wss://host[:port][/path] */
    const char *subprotocol;    /* Sec-WebSocket-Protocol, may be NULL */
    unsigned    ping_s;         /* ping interval; 3 intervals of silence
                                 * drop the connection. 0: no pings */
    const char *token;          /* Authorization: Bearer, may be NULL */
    const char *ca;             /* PEM file with the CAs to trust in place
                                 * of the system's, may be NULL */
} ws_config_t;

/* Start the client thread. The strings in cfg are copied. */
pj_status_t ws_start(pj_pool_factory *pf, const ws_config_t *cfg,
                     const ws_callbacks_t *cb, void *user, ws_client_t **out);

/* Change the ping interval (e.g. from the server's welcome). */
void ws_set_ping(ws_client_t *ws, unsigned ping_s);

/* Send a text message. PJ_EINVALIDOP when not connected. */
pj_status_t ws_send_text(ws_client_t *ws, const char *text, size_t len);

pj_bool_t ws_is_open(ws_client_t *ws);

/* Close the connection, stop the thread and free the client. */
void ws_stop(ws_client_t *ws);

/* ---- protocol helpers, exposed for the unit tests ----------------------- */

enum {
    WS_OP_CONT = 0x0, WS_OP_TEXT = 0x1, WS_OP_BINARY = 0x2,
    WS_OP_CLOSE = 0x8, WS_OP_PING = 0x9, WS_OP_PONG = 0xA,
};

#define WS_MAX_MESSAGE (1024 * 1024)

/* Split ws://host[:port][/path], or wss://. 0 on success. */
int ws_parse_url(const char *url, int *tls, char *host, size_t host_size,
                 int *port, char *path, size_t path_size);

/* Sec-WebSocket-Accept for a Sec-WebSocket-Key: base64(SHA-1(key + GUID)).
 * out gets 28 characters and a NUL. */
void ws_accept_key(const char *key, char out[29]);

/* Write a frame header (FIN set, masked when mask != NULL) into out
 * (at least 14 bytes). Returns its length. */
size_t ws_frame_header(uint8_t *out, int opcode, uint64_t len,
                       const uint8_t *mask);

/* XOR data with mask, starting at offset into the payload. */
void ws_mask(uint8_t *data, size_t len, const uint8_t mask[4], uint64_t offset);

typedef struct {
    int         fin;
    int         opcode;
    int         masked;
    uint8_t     mask[4];
    uint64_t    len;        /* payload length */
    size_t      header;     /* header length */
} ws_frame_t;

/* Parse a frame header at buf. Returns 1 when complete (f filled), 0 when
 * more bytes are needed, -1 on a protocol error. */
int ws_frame_parse(const uint8_t *buf, size_t len, ws_frame_t *f);

#endif /* TAD_WS_H */
