/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/* In-band DTMF detection. See dtmf.h. */
#include <math.h>
#include <string.h>

#include "dtmf.h"

#define THIS_FILE "dtmf.c"

static const float freq[8] = {
    697, 770, 852, 941,         /* rows */
    1209, 1336, 1477, 1633,     /* columns */
};

static const char keypad[4][4] = {
    { '1', '2', '3', 'A' },
    { '4', '5', '6', 'B' },
    { '7', '8', '9', 'C' },
    { '*', '0', '#', 'D' },
};

/* 102 samples at 8 kHz: short enough for 40 ms presses, long enough to
 * tell neighbouring rows apart with the peak test */
#define BLOCK_MS_X100 1275

void tad_dtmf_init(tad_dtmf_t *d, unsigned rate)
{
    pj_bzero(d, sizeof(*d));
    d->rate = rate;
    d->block = rate * BLOCK_MS_X100 / 100000;
    for (int i = 0; i < 8; i++)
        d->coef[i] = 2.0f * cosf(2.0f * (float)M_PI * freq[i] / (float)rate);
}

static float power(const tad_dtmf_t *d, int i)
{
    return d->s1[i] * d->s1[i] + d->s2[i] * d->s2[i] -
           d->coef[i] * d->s1[i] * d->s2[i];
}

/* Index of the strongest of four, and whether the other three are at
 * least ratio below it. */
static int strongest(const float p[4], float ratio, pj_bool_t *alone)
{
    int best = 0;

    for (int i = 1; i < 4; i++)
        if (p[i] > p[best])
            best = i;
    *alone = PJ_TRUE;
    for (int i = 0; i < 4; i++)
        if (i != best && p[i] * ratio > p[best])
            *alone = PJ_FALSE;
    return best;
}

/* The block is complete: which key, if any. */
static char decide(tad_dtmf_t *d)
{
    float row[4], col[4];
    pj_bool_t row_alone, col_alone;
    int r, c;
    float n = (float)d->block;
    /* a sine of amplitude a gives a Goertzel power of about (a n / 2)^2 */
    float min_power = (TAD_DTMF_MIN_LEVEL * n / 2) * (TAD_DTMF_MIN_LEVEL * n / 2);
    float twist = powf(10.0f, (float)TAD_DTMF_TWIST_DB / 10.0f);
    float peak = powf(10.0f, (float)TAD_DTMF_PEAK_DB / 10.0f);
    double tones;

    for (int i = 0; i < 4; i++) {
        row[i] = power(d, i);
        col[i] = power(d, i + 4);
    }
    r = strongest(row, peak, &row_alone);
    c = strongest(col, peak, &col_alone);

    if (row[r] < min_power || col[c] < min_power)
        return 0;
    if (row[r] > col[c] * twist || col[c] > row[r] * twist)
        return 0;
    if (!row_alone || !col_alone)
        return 0;
    /* the same sine carries n a^2 / 2 of energy: power * 2 / n */
    tones = ((double)row[r] + (double)col[c]) * 2.0 / n;
    if (tones < TAD_DTMF_PURITY * d->energy)
        return 0;
    return keypad[r][c];
}

static void block_reset(tad_dtmf_t *d)
{
    memset(d->s1, 0, sizeof(d->s1));
    memset(d->s2, 0, sizeof(d->s2));
    d->energy = 0;
    d->filled = 0;
}

/* Debounce: report a key seen in two blocks in a row, once per press. */
static char settle(tad_dtmf_t *d, char key)
{
    char report = 0;

    if (key && key == d->seen && key != d->held) {
        d->held = key;
        report = key;
    }
    if (d->held) {
        d->misses = key == d->held ? 0 : d->misses + 1;
        if (d->misses >= 2)
            d->held = 0;
    }
    d->seen = key;
    return report;
}

/* Run the filters over samples; a full block is decided and returned via
 * *key (0 for none). Returns how many samples were used. */
static unsigned run(tad_dtmf_t *d, const int16_t *pcm, unsigned count,
                    pj_bool_t *full, char *key)
{
    unsigned take = PJ_MIN(count, d->block - d->filled);

    for (unsigned k = 0; k < take; k++) {
        float x = (float)pcm[k];

        d->energy += (double)x * x;
        for (int i = 0; i < 8; i++) {
            float s = x + d->coef[i] * d->s1[i] - d->s2[i];
            d->s2[i] = d->s1[i];
            d->s1[i] = s;
        }
    }
    d->filled += take;
    *full = d->filled == d->block;
    if (*full) {
        *key = decide(d);
        block_reset(d);
    }
    return take;
}

unsigned tad_dtmf_feed(tad_dtmf_t *d, const int16_t *pcm, unsigned count,
                      tad_dtmf_cb cb, void *user)
{
    unsigned keys = 0;

    while (count > 0) {
        pj_bool_t full;
        char key = 0, report;
        unsigned used = run(d, pcm, count, &full, &key);

        pcm += used;
        count -= used;
        if (!full)
            break;
        report = settle(d, key);
        if (report) {
            keys++;
            if (cb)
                cb(user, report);
        }
    }
    return keys;
}

char tad_dtmf_classify(tad_dtmf_t *d, const int16_t *pcm, unsigned count)
{
    pj_bool_t full = PJ_FALSE;
    char key = 0;

    block_reset(d);
    if (count >= d->block)
        run(d, pcm, d->block, &full, &key);
    return full ? key : 0;
}

/* ---- pjmedia port ------------------------------------------------------ */

#define TAD_DTMF_PORT_SIG PJMEDIA_SIG_CLASS_PORT_AUD('M', 'D')

typedef struct {
    pjmedia_port    base;
    pj_pool_t      *pool;
    tad_dtmf_t       det;
    tad_dtmf_cb      cb;
    void           *user;
} dtmf_port_t;

static pj_status_t port_put(pjmedia_port *p, pjmedia_frame *f)
{
    dtmf_port_t *dp = (dtmf_port_t *)p;

    if (f->type == PJMEDIA_FRAME_TYPE_AUDIO && f->size >= 2)
        tad_dtmf_feed(&dp->det, f->buf, (unsigned)(f->size / 2), dp->cb,
                     dp->user);
    return PJ_SUCCESS;
}

static pj_status_t port_get(pjmedia_port *p, pjmedia_frame *f)
{
    PJ_UNUSED_ARG(p);
    f->type = PJMEDIA_FRAME_TYPE_NONE;
    f->size = 0;
    return PJ_SUCCESS;
}

static pj_status_t port_destroy(pjmedia_port *p)
{
    dtmf_port_t *dp = (dtmf_port_t *)p;
    pj_pool_t *pool = dp->pool;

    dp->pool = NULL;
    if (pool)
        pj_pool_release(pool);
    return PJ_SUCCESS;
}

pj_status_t tad_dtmf_port_create(pj_pool_factory *pf, unsigned rate,
                                unsigned samples_per_frame, tad_dtmf_cb cb,
                                void *user, pjmedia_port **port)
{
    pj_pool_t *pool;
    dtmf_port_t *dp;
    pj_str_t name = pj_str("inband-dtmf");

    PJ_ASSERT_RETURN(pf && rate && samples_per_frame && port, PJ_EINVAL);
    /* the bridge drops ports asynchronously: the port owns its memory */
    pool = pj_pool_create(pf, "dtmf", 1024, 1024, NULL);
    if (pool == NULL)
        return PJ_ENOMEM;
    dp = PJ_POOL_ZALLOC_T(pool, dtmf_port_t);
    dp->pool = pool;
    dp->cb = cb;
    dp->user = user;
    tad_dtmf_init(&dp->det, rate);
    pjmedia_port_info_init(&dp->base.info, &name, TAD_DTMF_PORT_SIG, rate, 1, 16,
                           samples_per_frame);
    dp->base.put_frame = &port_put;
    dp->base.get_frame = &port_get;
    dp->base.on_destroy = &port_destroy;
    *port = &dp->base;
    return PJ_SUCCESS;
}
