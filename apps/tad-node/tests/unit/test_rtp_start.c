/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/* A media transport that is started while packets already come in goes on
 * receiving (patches/pjmedia-udp-start.patch). */
#include <pjlib.h>
#include <pjmedia.h>

#include "test.h"

#define ROUNDS 300

static pj_atomic_t *received;

static void on_rtp(void *data, void *pkt, pj_ssize_t size)
{
    PJ_UNUSED_ARG(data);
    PJ_UNUSED_ARG(pkt);
    if (size > 0)
        pj_atomic_inc(received);
}

static void on_rtcp(void *data, void *pkt, pj_ssize_t size)
{
    PJ_UNUSED_ARG(data);
    PJ_UNUSED_ARG(pkt);
    PJ_UNUSED_ARG(size);
}

static void send_one(pj_sock_t from, const pj_sockaddr *to)
{
    char pkt[172] = { (char)0x80, 8 };
    pj_ssize_t len = sizeof(pkt);

    pj_sock_sendto(from, pkt, &len, 0, to, pj_sockaddr_get_len(to));
}

/* 1: receives, 0: does not, -1: could not be set up */
static int start_under_traffic(pjmedia_endpt *endpt, pj_pool_t *pool,
                               pj_sock_t phone, const pj_sockaddr *phone_addr)
{
    static int port = 40000;
    const pj_str_t local = pj_str("127.0.0.1");
    pjmedia_transport *tp = NULL;
    pjmedia_transport_info info;
    int ok = 0;

    for (int tries = 0; tp == NULL && tries < 100; tries++) {
        port = port < 60000 ? port + 2 : 40000;
        if (pjmedia_transport_udp_create2(endpt, "rtp", &local, port, 0,
                                          &tp) != PJ_SUCCESS)
            tp = NULL;
    }
    if (tp == NULL)
        return -1;
    pjmedia_transport_info_init(&info);
    pjmedia_transport_get_info(tp, &info);

    /* waiting in the socket when the first read is queued */
    send_one(phone, &info.sock_info.rtp_addr_name);
    if (pjmedia_transport_media_start(tp, pool, NULL, NULL, 0) != PJ_SUCCESS ||
        pjmedia_transport_attach(tp, tp, phone_addr, NULL,
                                 pj_sockaddr_get_len(phone_addr),
                                 &on_rtp, &on_rtcp) != PJ_SUCCESS) {
        pjmedia_transport_close(tp);
        return -1;
    }
    pj_atomic_set(received, 0);
    for (int i = 0; i < 100 && !ok; i++) {
        send_one(phone, &info.sock_info.rtp_addr_name);
        pj_thread_sleep(i < 10 ? 1 : 10);
        ok = pj_atomic_get(received) > 0;
    }
    pjmedia_transport_detach(tp, tp);
    pjmedia_transport_close(tp);
    return ok;
}

int main(void)
{
    const pj_str_t local = pj_str("127.0.0.1");
    pj_caching_pool cp;
    pjmedia_endpt *endpt;
    pj_pool_t *pool;
    pj_sock_t phone;
    pj_sockaddr addr;
    int len = sizeof(addr), deaf = 0, broken = 0;

    pj_log_set_level(1);
    if (pj_init() != PJ_SUCCESS)
        return 2;
    pj_caching_pool_init(&cp, NULL, 0);
    pool = pj_pool_create(&cp.factory, "test", 1024, 1024, NULL);
    /* one worker thread, as pjsua has for the media */
    if (pjmedia_endpt_create(&cp.factory, NULL, 1, &endpt) != PJ_SUCCESS ||
        pj_atomic_create(pool, 0, &received) != PJ_SUCCESS ||
        pj_sockaddr_init(pj_AF_INET(), &addr, &local, 0) != PJ_SUCCESS ||
        pj_sock_socket(pj_AF_INET(), pj_SOCK_DGRAM(), 0, &phone) != PJ_SUCCESS ||
        pj_sock_bind(phone, &addr, pj_sockaddr_get_len(&addr)) != PJ_SUCCESS ||
        pj_sock_getsockname(phone, &addr, &len) != PJ_SUCCESS)
        return 2;

    for (int i = 0; i < ROUNDS; i++) {
        int r = start_under_traffic(endpt, pool, phone, &addr);
        deaf += r == 0;
        broken += r < 0;
    }
    if (deaf || broken)
        fprintf(stderr, "of %d: %d received nothing, %d not started\n",
                ROUNDS, deaf, broken);
    CHECK(deaf == 0);
    CHECK(broken == 0);

    pj_sock_close(phone);
    pjmedia_endpt_destroy(endpt);
    pj_atomic_destroy(received);
    pj_pool_release(pool);
    pj_caching_pool_destroy(&cp);
    pj_shutdown();
    return TEST_RESULT();
}
