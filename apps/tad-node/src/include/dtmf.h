/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
#ifndef TAD_DTMF_H
#define TAD_DTMF_H

/*
 * In-band DTMF detection.
 *
 * The signal is cut into blocks of about 12.75 ms. In each block the power
 * at the eight DTMF frequencies is measured (Goertzel) and the block is
 * classified as one key or none:
 *
 *   - the strongest row and column tones must both be loud enough;
 *   - their levels may differ by at most TAD_DTMF_TWIST_DB (twist);
 *   - the other row tones, and the other column tones, must be clearly
 *     weaker than the strongest (TAD_DTMF_PEAK_DB);
 *   - the two tones must carry most of the block's energy
 *     (TAD_DTMF_PURITY), which rejects speech and music.
 *
 * A key is reported when two blocks in a row show it (about 25 ms), once
 * per press: it may be reported again after two blocks without it.
 */

#include <stdint.h>
#include <pjmedia.h>

#define TAD_DTMF_TWIST_DB   8.0
#define TAD_DTMF_PEAK_DB    8.0
#define TAD_DTMF_PURITY     0.6     /* share of the block energy in the 2 tones */
#define TAD_DTMF_MIN_LEVEL  300     /* per tone, peak amplitude of 32767 */

typedef void (*tad_dtmf_cb)(void *user, int digit);

typedef struct {
    unsigned    rate;
    unsigned    block;          /* samples per block */
    float       coef[8];        /* 2 cos(2 pi f / rate): 4 rows, 4 columns */
    float       s1[8], s2[8];
    double      energy;         /* sum of squares in the block so far */
    unsigned    filled;         /* samples in the block so far */

    char        seen;           /* key of the previous block, 0 = none */
    char        held;           /* key reported and still pressed */
    unsigned    misses;         /* blocks in a row without the held key */
} tad_dtmf_t;

void tad_dtmf_init(tad_dtmf_t *d, unsigned rate);

/* Feed samples; cb gets each key detected ('0'-'9', '*', '#', 'A'-'D').
 * Returns the number of keys. */
unsigned tad_dtmf_feed(tad_dtmf_t *d, const int16_t *pcm, unsigned count,
                      tad_dtmf_cb cb, void *user);

/* The key in one block of samples, or 0; for tests. */
char tad_dtmf_classify(tad_dtmf_t *d, const int16_t *pcm, unsigned count);

/* A pjmedia port that listens (put_frame) and reports keys to cb from the
 * media thread. It keeps its own pool and frees it when the last reference
 * goes (pjmedia_port_destroy, or the conference bridge letting go). */
pj_status_t tad_dtmf_port_create(pj_pool_factory *pf, unsigned rate,
                                unsigned samples_per_frame, tad_dtmf_cb cb,
                                void *user, pjmedia_port **port);

#endif /* TAD_DTMF_H */
