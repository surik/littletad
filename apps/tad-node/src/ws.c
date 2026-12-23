/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/* WebSocket client on pjlib sockets. See ws.h. */
#include <ctype.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <sys/time.h>

#include <pjlib.h>
#include <pjlib-util/base64.h>
#include <pjlib-util/sha1.h>

#include "ws.h"

#define THIS_FILE   "ws.c"
#define WS_GUID     "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
#define HS_MAX      8192            /* handshake response */
#define HS_TIMEOUT  5000            /* ms */
#define SEND_TIMEOUT 5              /* s; also for connect() */
#define POLL_MS     200
#define BACKOFF_MIN 500
#define BACKOFF_MAX 10000

struct ws_client {
    char            *url, *subprotocol;
    char             host[256], path[512];
    int              port;
    volatile unsigned ping_s;

    ws_callbacks_t   cb;
    void            *user;

    pj_pool_t       *pool;
    pj_thread_t     *thread;
    pj_mutex_t      *lock;          /* sock, open, sending */
    pj_sock_t        sock;
    volatile pj_bool_t open;
    volatile pj_bool_t stop;

    /* receive side, thread only */
    uint8_t         *rbuf;
    size_t           rlen, rcap;
    char            *msg;           /* fragmented message being assembled */
    size_t           mlen;
    int              close_code;
};

/* ---- helpers --------------------------------------------------------------- */

int ws_parse_url(const char *url, char *host, size_t host_size, int *port,
                 char *path, size_t path_size)
{
    const char *p, *h, *colon, *slash;
    size_t hl;

    if (strncmp(url, "ws://", 5) != 0)
        return -1;
    h = url + 5;
    slash = strchr(h, '/');
    if (slash == NULL)
        slash = h + strlen(h);
    colon = memchr(h, ':', (size_t)(slash - h));
    hl = (size_t)((colon ? colon : slash) - h);
    if (hl == 0 || hl >= host_size)
        return -1;
    memcpy(host, h, hl);
    host[hl] = '\0';
    *port = 80;
    if (colon) {
        char *end;
        long v = strtol(colon + 1, &end, 10);
        if (end != slash || v <= 0 || v > 65535)
            return -1;
        *port = (int)v;
    }
    p = *slash ? slash : "/";
    if (strlen(p) >= path_size)
        return -1;
    strcpy(path, p);
    return 0;
}

void ws_accept_key(const char *key, char out[29])
{
    pj_sha1_context ctx;
    pj_uint8_t digest[PJ_SHA1_DIGEST_SIZE];
    int len = 29;

    pj_sha1_init(&ctx);
    pj_sha1_update(&ctx, (const pj_uint8_t *)key, (unsigned)strlen(key));
    pj_sha1_update(&ctx, (const pj_uint8_t *)WS_GUID, sizeof(WS_GUID) - 1);
    pj_sha1_final(&ctx, digest);
    pj_base64_encode(digest, sizeof(digest), out, &len);
    out[len] = '\0';
}

size_t ws_frame_header(uint8_t *out, int opcode, uint64_t len,
                       const uint8_t *mask)
{
    size_t n = 0;

    out[n++] = (uint8_t)(0x80 | (opcode & 0x0f));
    if (len < 126) {
        out[n++] = (uint8_t)len;
    } else if (len <= 0xffff) {
        out[n++] = 126;
        out[n++] = (uint8_t)(len >> 8);
        out[n++] = (uint8_t)len;
    } else {
        out[n++] = 127;
        for (int i = 7; i >= 0; i--)
            out[n++] = (uint8_t)(len >> (8 * i));
    }
    if (mask) {
        out[1] |= 0x80;
        memcpy(out + n, mask, 4);
        n += 4;
    }
    return n;
}

void ws_mask(uint8_t *data, size_t len, const uint8_t mask[4], uint64_t offset)
{
    for (size_t i = 0; i < len; i++)
        data[i] ^= mask[(offset + i) & 3];
}

int ws_frame_parse(const uint8_t *buf, size_t len, ws_frame_t *f)
{
    size_t n = 2;

    if (len < 2)
        return 0;
    if (buf[0] & 0x70)
        return -1;                      /* RSV bits: no extensions */
    f->fin = (buf[0] & 0x80) != 0;
    f->opcode = buf[0] & 0x0f;
    f->masked = (buf[1] & 0x80) != 0;
    f->len = buf[1] & 0x7f;
    if (f->len == 126) {
        if (len < 4)
            return 0;
        f->len = ((uint64_t)buf[2] << 8) | buf[3];
        n = 4;
    } else if (f->len == 127) {
        if (len < 10)
            return 0;
        f->len = 0;
        for (int i = 0; i < 8; i++)
            f->len = (f->len << 8) | buf[2 + i];
        n = 10;
    }
    if (f->masked) {
        if (len < n + 4)
            return 0;
        memcpy(f->mask, buf + n, 4);
        n += 4;
    }
    if (f->opcode >= 0x8 && (!f->fin || f->len > 125))
        return -1;                      /* control frames: short, whole */
    if (f->len > WS_MAX_MESSAGE)
        return -1;
    f->header = n;
    return 1;
}

/* ---- sending ----------------------------------------------------------------- */

static pj_status_t send_all(pj_sock_t s, const uint8_t *p, size_t len)
{
    while (len > 0) {
        pj_ssize_t n = (pj_ssize_t)len;
        pj_status_t st = pj_sock_send(s, p, &n, 0);
        if (st != PJ_SUCCESS)
            return st;
        if (n <= 0)
            return PJ_ECANCELLED;
        p += n;
        len -= (size_t)n;
    }
    return PJ_SUCCESS;
}

/* Send one frame; the caller holds the lock. */
static pj_status_t send_frame(ws_client_t *ws, int opcode, const void *data,
                              size_t len)
{
    uint8_t mask[4];
    uint8_t *buf;
    size_t h;
    pj_status_t st;
    pj_uint32_t r = (pj_uint32_t)pj_rand() ^ ((pj_uint32_t)pj_rand() << 16);

    memcpy(mask, &r, 4);
    buf = malloc(len + 14);
    if (buf == NULL)
        return PJ_ENOMEM;
    h = ws_frame_header(buf, opcode, len, mask);
    if (len)
        memcpy(buf + h, data, len);
    ws_mask(buf + h, len, mask, 0);
    st = send_all(ws->sock, buf, h + len);
    free(buf);
    if (st != PJ_SUCCESS)               /* part of a frame may be out: */
        pj_sock_shutdown(ws->sock, PJ_SHUT_RDWR);   /* start afresh */
    return st;
}

pj_status_t ws_send_text(ws_client_t *ws, const char *text, size_t len)
{
    pj_status_t st = PJ_EINVALIDOP;

    pj_mutex_lock(ws->lock);
    if (ws->open)
        st = send_frame(ws, WS_OP_TEXT, text, len);
    pj_mutex_unlock(ws->lock);
    return st;
}

pj_bool_t ws_is_open(ws_client_t *ws)
{
    return ws->open;
}

void ws_set_ping(ws_client_t *ws, unsigned ping_s)
{
    ws->ping_s = ping_s;
}

/* ---- connection ------------------------------------------------------------- */

static int wait_readable(pj_sock_t s, unsigned ms)
{
    pj_fd_set_t rset;
    pj_time_val tv = { (long)(ms / 1000), (long)(ms % 1000) };

    PJ_FD_ZERO(&rset);
    PJ_FD_SET(s, &rset);
    return pj_sock_select((int)s + 1, &rset, NULL, NULL, &tv);
}

static const char *find_header(const char *resp, const char *name)
{
    size_t nl = strlen(name);
    const char *p = strstr(resp, "\r\n");

    while (p && p[2] != '\r') {
        p += 2;
        if (pj_ansi_strnicmp(p, name, nl) == 0 && p[nl] == ':') {
            p += nl + 1;
            while (*p == ' ' || *p == '\t')
                p++;
            return p;
        }
        p = strstr(p, "\r\n");
    }
    return NULL;
}

static int header_is(const char *v, const char *want)
{
    size_t n = strlen(want);
    return v && pj_ansi_strnicmp(v, want, n) == 0 && (v[n] == '\r' || v[n] == ' ');
}

static void close_sock(ws_client_t *ws)
{
    pj_mutex_lock(ws->lock);
    ws->open = PJ_FALSE;
    if (ws->sock != PJ_INVALID_SOCKET) {
        pj_sock_close(ws->sock);
        ws->sock = PJ_INVALID_SOCKET;
    }
    pj_mutex_unlock(ws->lock);
}

/* Connect and upgrade. Leftover bytes after the response go to rbuf. */
static pj_status_t do_connect(ws_client_t *ws)
{
    pj_sockaddr_in addr;
    pj_str_t host = pj_str(ws->host);
    pj_sock_t s;
    pj_status_t st;
    pj_uint8_t nonce[16];
    char key[32], accept[29], req[1024], *resp;
    int klen = sizeof(key);
    size_t rl = 0;
    const char *end;

    st = pj_sockaddr_in_init(&addr, &host, (pj_uint16_t)ws->port);
    if (st != PJ_SUCCESS)
        return st;
    st = pj_sock_socket(pj_AF_INET(), pj_SOCK_STREAM(), 0, &s);
    if (st != PJ_SUCCESS)
        return st;
    {
        /* a network that swallows packets must not hold the thread (Linux
         * applies this to connect() too, else it takes about two minutes) */
        struct timeval tv = { SEND_TIMEOUT, 0 };
        setsockopt((int)s, SOL_SOCKET, SO_SNDTIMEO, &tv, sizeof(tv));
    }
    st = pj_sock_connect(s, &addr, sizeof(addr));
    if (st != PJ_SUCCESS) {
        pj_sock_close(s);
        return st;
    }

    for (unsigned i = 0; i < sizeof(nonce); i++)
        nonce[i] = (pj_uint8_t)pj_rand();
    pj_base64_encode(nonce, sizeof(nonce), key, &klen);
    key[klen] = '\0';
    ws_accept_key(key, accept);

    snprintf(req, sizeof(req),
             "GET %s HTTP/1.1\r\n"
             "Host: %s:%d\r\n"
             "Upgrade: websocket\r\n"
             "Connection: Upgrade\r\n"
             "Sec-WebSocket-Key: %s\r\n"
             "Sec-WebSocket-Version: 13\r\n"
             "%s%s%s"
             "\r\n",
             ws->path, ws->host, ws->port, key,
             ws->subprotocol ? "Sec-WebSocket-Protocol: " : "",
             ws->subprotocol ? ws->subprotocol : "",
             ws->subprotocol ? "\r\n" : "");
    st = send_all(s, (const uint8_t *)req, strlen(req));
    if (st != PJ_SUCCESS) {
        pj_sock_close(s);
        return st;
    }

    resp = (char *)ws->rbuf;
    {
        pj_time_val start, now;
        pj_gettickcount(&start);
        for (;;) {
            pj_ssize_t n;
            pj_gettickcount(&now);
            PJ_TIME_VAL_SUB(now, start);
            if (PJ_TIME_VAL_MSEC(now) > HS_TIMEOUT || rl >= HS_MAX - 1) {
                pj_sock_close(s);
                return PJ_ETIMEDOUT;
            }
            if (wait_readable(s, POLL_MS) <= 0)
                continue;
            n = (pj_ssize_t)(HS_MAX - 1 - rl);
            st = pj_sock_recv(s, resp + rl, &n, 0);
            if (st != PJ_SUCCESS || n <= 0) {
                pj_sock_close(s);
                return st != PJ_SUCCESS ? st : PJ_EEOF;
            }
            rl += (size_t)n;
            resp[rl] = '\0';
            if ((end = strstr(resp, "\r\n\r\n")) != NULL)
                break;
        }
    }

    if (strncmp(resp, "HTTP/1.1 101", 12) != 0 ||
        !header_is(find_header(resp, "Sec-WebSocket-Accept"), accept) ||
        (ws->subprotocol &&
         !header_is(find_header(resp, "Sec-WebSocket-Protocol"), ws->subprotocol))) {
        PJ_LOG(2, (THIS_FILE, "%s: handshake refused: %.*s", ws->url,
                   (int)strcspn(resp, "\r\n"), resp));
        pj_sock_close(s);
        return PJ_EINVALIDOP;
    }

    end += 4;
    ws->rlen = rl - (size_t)(end - resp);
    memmove(ws->rbuf, end, ws->rlen);
    ws->mlen = 0;
    ws->close_code = 1006;

    pj_mutex_lock(ws->lock);
    ws->sock = s;
    ws->open = PJ_TRUE;
    pj_mutex_unlock(ws->lock);
    return PJ_SUCCESS;
}

/* Handle complete frames in rbuf. Returns -1 when the connection must end. */
static int process_frames(ws_client_t *ws)
{
    size_t off = 0;
    int rc = 0;

    for (;;) {
        ws_frame_t f;
        int r = ws_frame_parse(ws->rbuf + off, ws->rlen - off, &f);
        uint8_t *payload;

        if (r < 0) {
            ws->close_code = 1002;
            rc = -1;
            break;
        }
        if (r == 0 || ws->rlen - off < f.header + f.len)
            break;
        payload = ws->rbuf + off + f.header;
        if (f.masked)
            ws_mask(payload, (size_t)f.len, f.mask, 0);
        off += f.header + (size_t)f.len;

        switch (f.opcode) {
        case WS_OP_TEXT:
        case WS_OP_BINARY:
        case WS_OP_CONT:
            if ((f.opcode == WS_OP_CONT) == (ws->mlen == 0 && ws->msg == NULL)) {
                rc = -1;                /* continuation without a start */
                ws->close_code = 1002;
                break;
            }
            if (f.opcode == WS_OP_BINARY) {
                rc = -1;
                ws->close_code = 1003;  /* text only */
                break;
            }
            if (ws->mlen + f.len > WS_MAX_MESSAGE) {
                rc = -1;
                ws->close_code = 1009;
                break;
            }
            {
                char *m = realloc(ws->msg, ws->mlen + (size_t)f.len + 1);
                if (m == NULL) {
                    rc = -1;
                    break;
                }
                ws->msg = m;
                memcpy(m + ws->mlen, payload, (size_t)f.len);
                ws->mlen += (size_t)f.len;
                m[ws->mlen] = '\0';
            }
            if (f.fin) {
                if (ws->cb.on_message)
                    ws->cb.on_message(ws, ws->msg, ws->mlen, ws->user);
                free(ws->msg);
                ws->msg = NULL;
                ws->mlen = 0;
            }
            break;
        case WS_OP_PING:
            pj_mutex_lock(ws->lock);
            if (ws->open)
                send_frame(ws, WS_OP_PONG, payload, (size_t)f.len);
            pj_mutex_unlock(ws->lock);
            break;
        case WS_OP_PONG:
            break;
        case WS_OP_CLOSE:
            ws->close_code = f.len >= 2 ? (payload[0] << 8 | payload[1]) : 1005;
            pj_mutex_lock(ws->lock);
            if (ws->open)
                send_frame(ws, WS_OP_CLOSE, payload, f.len >= 2 ? 2 : 0);
            pj_mutex_unlock(ws->lock);
            rc = -1;
            break;
        default:
            ws->close_code = 1002;
            rc = -1;
        }
        if (rc < 0)
            break;
    }
    memmove(ws->rbuf, ws->rbuf + off, ws->rlen - off);
    ws->rlen -= off;
    return rc;
}

static void run_connection(ws_client_t *ws)
{
    pj_time_val last_rx, last_ping, now;

    pj_gettickcount(&last_rx);
    last_ping = last_rx;

    while (!ws->stop) {
        unsigned ping = ws->ping_s;
        int r;

        pj_gettickcount(&now);
        if (ping) {
            pj_time_val d = now;
            PJ_TIME_VAL_SUB(d, last_rx);
            if (PJ_TIME_VAL_MSEC(d) > 3000L * ping) {
                PJ_LOG(3, (THIS_FILE, "%s: no traffic for %us, dropping",
                           ws->url, 3 * ping));
                break;
            }
            d = now;
            PJ_TIME_VAL_SUB(d, last_ping);
            if (PJ_TIME_VAL_MSEC(d) >= 1000L * ping) {
                pj_mutex_lock(ws->lock);
                send_frame(ws, WS_OP_PING, NULL, 0);
                pj_mutex_unlock(ws->lock);
                last_ping = now;
            }
        }

        r = wait_readable(ws->sock, POLL_MS);
        if (r < 0)
            break;
        if (r == 0)
            continue;

        if (ws->rcap - ws->rlen < 4096) {
            size_t cap = ws->rcap * 2;
            uint8_t *b;
            if (cap > WS_MAX_MESSAGE + 64 * 1024) {
                ws->close_code = 1009;
                break;
            }
            b = realloc(ws->rbuf, cap);
            if (b == NULL)
                break;
            ws->rbuf = b;
            ws->rcap = cap;
        }
        {
            pj_ssize_t n = (pj_ssize_t)(ws->rcap - ws->rlen);
            if (pj_sock_recv(ws->sock, ws->rbuf + ws->rlen, &n, 0) != PJ_SUCCESS
                || n <= 0)
                break;
            ws->rlen += (size_t)n;
        }
        pj_gettickcount(&last_rx);
        if (process_frames(ws) < 0)
            break;
    }

    if (ws->stop) {
        uint8_t code[2] = { 1000 >> 8, 1000 & 0xff };
        pj_mutex_lock(ws->lock);
        if (ws->open)
            send_frame(ws, WS_OP_CLOSE, code, 2);
        pj_mutex_unlock(ws->lock);
        ws->close_code = 1000;
    }
    close_sock(ws);
    free(ws->msg);
    ws->msg = NULL;
    ws->mlen = 0;
}

static void sleep_interruptible(ws_client_t *ws, unsigned ms)
{
    while (ms > 0 && !ws->stop) {
        unsigned step = ms < 100 ? ms : 100;
        pj_thread_sleep(step);
        ms -= step;
    }
}

static int thread_main(void *arg)
{
    ws_client_t *ws = (ws_client_t *)arg;
    unsigned backoff = BACKOFF_MIN;

    while (!ws->stop) {
        pj_status_t st = do_connect(ws);
        pj_bool_t again;

        if (st == PJ_SUCCESS) {
            PJ_LOG(3, (THIS_FILE, "%s: connected", ws->url));
            backoff = BACKOFF_MIN;
            if (ws->cb.on_open)
                ws->cb.on_open(ws, ws->user);
            run_connection(ws);
            PJ_LOG(3, (THIS_FILE, "%s: closed (%d)", ws->url, ws->close_code));
        } else {
            char err[80];
            pj_strerror(st, err, sizeof(err));
            PJ_LOG(4, (THIS_FILE, "%s: connect failed: %s", ws->url, err));
            ws->close_code = 1006;
        }
        again = ws->cb.on_close ? ws->cb.on_close(ws, ws->close_code, ws->user)
                                : PJ_TRUE;
        if (!again || ws->stop)
            break;
        {
            /* exponential backoff with +-20% jitter */
            unsigned j = backoff / 5;
            unsigned delay = backoff - j + (unsigned)(pj_rand() % (2 * j + 1));
            sleep_interruptible(ws, delay);
            backoff = backoff * 2 > BACKOFF_MAX ? BACKOFF_MAX : backoff * 2;
        }
    }
    return 0;
}

/* ---- lifecycle -------------------------------------------------------------- */

pj_status_t ws_start(pj_pool_factory *pf, const ws_config_t *cfg,
                     const ws_callbacks_t *cb, void *user, ws_client_t **out)
{
    ws_client_t *ws;
    pj_status_t st;

    ws = calloc(1, sizeof(*ws));
    if (ws == NULL)
        return PJ_ENOMEM;
    ws->url = strdup(cfg->url);
    ws->subprotocol = cfg->subprotocol ? strdup(cfg->subprotocol) : NULL;
    ws->ping_s = cfg->ping_s;
    ws->cb = *cb;
    ws->user = user;
    ws->sock = PJ_INVALID_SOCKET;
    ws->rcap = 64 * 1024;
    ws->rbuf = malloc(ws->rcap);

    if (ws->url == NULL || ws->rbuf == NULL ||
        ws_parse_url(cfg->url, ws->host, sizeof(ws->host), &ws->port,
                     ws->path, sizeof(ws->path)) != 0) {
        PJ_LOG(1, (THIS_FILE, "bad WebSocket URL: %s", cfg->url));
        st = PJ_EINVAL;
        goto fail;
    }

    st = PJ_ENOMEM;
    ws->pool = pj_pool_create(pf, "ws", 512, 512, NULL);
    if (ws->pool == NULL)
        goto fail;
    st = pj_mutex_create_simple(ws->pool, "ws", &ws->lock);
    if (st != PJ_SUCCESS)
        goto fail;
    st = pj_thread_create(ws->pool, "ws", &thread_main, ws, 0, 0, &ws->thread);
    if (st != PJ_SUCCESS)
        goto fail;
    *out = ws;
    return PJ_SUCCESS;

fail:
    if (ws->lock)
        pj_mutex_destroy(ws->lock);
    if (ws->pool)
        pj_pool_release(ws->pool);
    free(ws->url);
    free(ws->subprotocol);
    free(ws->rbuf);
    free(ws);
    return st;
}

void ws_stop(ws_client_t *ws)
{
    if (ws == NULL)
        return;
    ws->stop = PJ_TRUE;
    pj_thread_join(ws->thread);
    pj_thread_destroy(ws->thread);
    pj_mutex_destroy(ws->lock);
    pj_pool_release(ws->pool);
    free(ws->url);
    free(ws->subprotocol);
    free(ws->rbuf);
    free(ws);
}
