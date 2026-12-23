/* SPDX-FileCopyrightText: 2026 Yury Gargay */
/* SPDX-License-Identifier: GPL-3.0-or-later */
/* In-band DTMF detection (src/dtmf.c): keys, timing, level, twist, and
 * signals that must not give keys (SPEC D4). */
#include <math.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

#include <pjlib.h>
#include <pjmedia.h>

#include "dtmf.h"
#include "test.h"

static const char  keys[] = "123A456B789C*0#D";
static const float rows[] = { 697, 770, 852, 941 };
static const float cols[] = { 1209, 1336, 1477, 1633 };

typedef struct {
    unsigned rate;
    int16_t *pcm;
    unsigned len, cap;
} signal_t;

static void sig_init(signal_t *s, unsigned rate)
{
    s->rate = rate;
    s->len = 0;
    s->cap = rate * 4;
    s->pcm = calloc(s->cap, sizeof(int16_t));
}

static int16_t *sig_room(signal_t *s, unsigned n)
{
    if (s->len + n > s->cap) {
        s->cap = (s->len + n) * 2;
        s->pcm = realloc(s->pcm, s->cap * sizeof(int16_t));
    }
    s->len += n;
    return s->pcm + s->len - n;
}

/* key ('\0' for silence) at row/column amplitudes for ms */
static void tone(signal_t *s, char key, float a_row, float a_col, unsigned ms)
{
    unsigned n = s->rate * ms / 1000;
    int16_t *out = sig_room(s, n);
    float fr = 0, fc = 0;

    if (key) {
        int k = (int)(strchr(keys, key) - keys);
        fr = rows[k / 4];
        fc = cols[k % 4];
    }
    for (unsigned i = 0; i < n; i++) {
        float t = (float)(s->len - n + i) / (float)s->rate;
        float v = key ? a_row * sinf(2 * (float)M_PI * fr * t) +
                        a_col * sinf(2 * (float)M_PI * fc * t) : 0;
        out[i] = (int16_t)v;
    }
}

static void keys_seq(signal_t *s, const char *digits, unsigned on, unsigned off)
{
    for (const char *d = digits; *d; d++) {
        tone(s, *d, 6000, 6000, on);
        tone(s, 0, 0, 0, off);
    }
}

static char got[1024];
static unsigned got_n;

static void collect(void *user, int digit)
{
    PJ_UNUSED_ARG(user);
    if (got_n < sizeof(got) - 1)
        got[got_n++] = (char)digit;
    got[got_n] = '\0';
}

/* Run the detector over s in frames of 20 ms; the keys found. */
static const char *detect(const signal_t *s)
{
    tad_dtmf_t d;
    unsigned frame = s->rate / 50;

    tad_dtmf_init(&d, s->rate);
    got_n = 0;
    got[0] = '\0';
    for (unsigned off = 0; off < s->len; off += frame)
        tad_dtmf_feed(&d, s->pcm + off, PJ_MIN(frame, s->len - off),
                     &collect, NULL);
    return got;
}

static void test_all_keys(void)
{
    signal_t s;

    sig_init(&s, 8000);
    keys_seq(&s, keys, 80, 80);
    CHECK_STR(detect(&s), keys);

    /* repeated keys, fast dialling (50 ms on, 50 ms off) */
    s.len = 0;
    keys_seq(&s, "1155#*00", 50, 50);
    CHECK_STR(detect(&s), "1155#*00");

    /* 16 kHz, as calls with wideband codecs are bridged */
    free(s.pcm);
    sig_init(&s, 16000);
    keys_seq(&s, keys, 80, 80);
    CHECK_STR(detect(&s), keys);
    free(s.pcm);
}

static void test_duration(void)
{
    signal_t s;

    sig_init(&s, 8000);
    tone(&s, '5', 6000, 6000, 40);      /* the shortest a key must last */
    tone(&s, 0, 0, 0, 100);
    CHECK_STR(detect(&s), "5");

    s.len = 0;
    tone(&s, '5', 6000, 6000, 20);      /* too short: a click, not a key */
    tone(&s, 0, 0, 0, 100);
    CHECK_STR(detect(&s), "");

    /* one long press is one key, a dropout of 10 ms does not split it */
    s.len = 0;
    tone(&s, '7', 6000, 6000, 300);
    tone(&s, 0, 0, 0, 10);
    tone(&s, '7', 6000, 6000, 300);
    tone(&s, 0, 0, 0, 100);
    CHECK_STR(detect(&s), "7");
    free(s.pcm);
}

static void test_level_and_twist(void)
{
    signal_t s;

    sig_init(&s, 8000);
    tone(&s, '9', 800, 800, 80);        /* quiet but fine (about -32 dBFS) */
    tone(&s, 0, 0, 0, 80);
    CHECK_STR(detect(&s), "9");

    s.len = 0;
    tone(&s, '9', 150, 150, 80);        /* below the minimum level */
    tone(&s, 0, 0, 0, 80);
    CHECK_STR(detect(&s), "");

    s.len = 0;
    tone(&s, '2', 3000, 6000, 80);      /* 6 dB twist: accepted */
    tone(&s, 0, 0, 0, 80);
    CHECK_STR(detect(&s), "2");

    s.len = 0;
    tone(&s, '2', 1500, 6000, 80);      /* 12 dB twist: refused */
    tone(&s, 0, 0, 0, 80);
    tone(&s, '2', 6000, 1500, 80);
    tone(&s, 0, 0, 0, 80);
    CHECK_STR(detect(&s), "");
    free(s.pcm);
}

static void test_not_keys(void)
{
    signal_t s;
    unsigned seed = 1;
    int16_t *p;

    sig_init(&s, 8000);

    /* single tones: the 440 Hz prompt of the SIP tests, 1 kHz, and each
     * DTMF frequency alone */
    p = sig_room(&s, 8000);
    for (unsigned i = 0; i < 8000; i++)
        p[i] = (int16_t)(8000 * sinf(2 * (float)M_PI * 440 * i / 8000));
    p = sig_room(&s, 8000);
    for (unsigned i = 0; i < 8000; i++)
        p[i] = (int16_t)(8000 * sinf(2 * (float)M_PI * 1000 * i / 8000));
    for (int f = 0; f < 4; f++) {
        p = sig_room(&s, 2000);
        for (unsigned i = 0; i < 2000; i++)
            p[i] = (int16_t)(8000 * sinf(2 * (float)M_PI * rows[f] * i / 8000));
        p = sig_room(&s, 2000);
        for (unsigned i = 0; i < 2000; i++)
            p[i] = (int16_t)(8000 * sinf(2 * (float)M_PI * cols[f] * i / 8000));
    }
    CHECK_STR(detect(&s), "");

    /* white noise */
    s.len = 0;
    p = sig_room(&s, 16000);
    for (unsigned i = 0; i < 16000; i++) {
        seed = seed * 1103515245 + 12345;
        p[i] = (int16_t)((int)((seed >> 16) % 16000) - 8000);
    }
    CHECK_STR(detect(&s), "");

    /* voiced speech, roughly: a gliding 100-200 Hz pitch with all its
     * harmonics up to 3.4 kHz, shaped by two moving formants */
    s.len = 0;
    p = sig_room(&s, 24000);
    {
        double phase = 0;
        for (unsigned i = 0; i < 24000; i++) {
            double t = i / 8000.0;
            double f0 = 150 + 50 * sin(2 * M_PI * 0.7 * t);
            double f1 = 600 + 300 * sin(2 * M_PI * 1.3 * t);
            double f2 = 1500 + 500 * sin(2 * M_PI * 0.9 * t);
            double v = 0;
            phase += 2 * M_PI * f0 / 8000.0;
            for (int h = 1; h * f0 < 3400; h++) {
                double fh = h * f0;
                double g = exp(-pow((fh - f1) / 150, 2)) +
                           0.7 * exp(-pow((fh - f2) / 200, 2)) + 0.05;
                v += g * sin(h * phase);
            }
            p[i] = (int16_t)(2500 * v);
        }
    }
    CHECK_STR(detect(&s), "");

    /* music, roughly: chords of three or four notes */
    s.len = 0;
    {
        static const float chords[][4] = {
            { 261.6f, 329.6f, 392.0f, 0 },          /* C major */
            { 220.0f, 261.6f, 329.6f, 0 },          /* A minor */
            { 349.2f, 440.0f, 523.3f, 698.5f },     /* F major, 4 notes */
            { 392.0f, 493.9f, 587.3f, 784.0f },     /* G major */
            { 659.3f, 830.6f, 987.8f, 1318.5f },    /* E major, high */
        };
        for (unsigned c = 0; c < PJ_ARRAY_SIZE(chords); c++) {
            p = sig_room(&s, 4000);
            for (unsigned i = 0; i < 4000; i++) {
                float v = 0;
                for (int k = 0; k < 4; k++)
                    if (chords[c][k] > 0)
                        v += 3000 * sinf(2 * (float)M_PI * chords[c][k] * i / 8000);
                p[i] = (int16_t)v;
            }
        }
    }
    CHECK_STR(detect(&s), "");

    /* a key under loud noise: the tones are not most of the energy */
    s.len = 0;
    tone(&s, '4', 2000, 2000, 120);
    for (unsigned i = 0; i < s.len; i++) {
        seed = seed * 1103515245 + 12345;
        s.pcm[i] = (int16_t)(s.pcm[i] + (int)((seed >> 16) % 24000) - 12000);
    }
    CHECK_STR(detect(&s), "");
    free(s.pcm);
}

static void test_classify(void)
{
    signal_t s;
    tad_dtmf_t d;

    sig_init(&s, 8000);
    tad_dtmf_init(&d, 8000);
    CHECK(d.block == 102);
    for (const char *k = keys; *k; k++) {
        s.len = 0;
        tone(&s, *k, 5000, 5000, 20);
        CHECK(tad_dtmf_classify(&d, s.pcm, s.len) == *k);
    }
    free(s.pcm);
}

/* the port, as used for calls with in-band digits */
static void test_port(void)
{
    pj_caching_pool cp;
    pjmedia_port *port;
    signal_t s;
    char expect[300] = "";

    for (int k = 0; k < 10; k++)
        strcat(expect, keys);           /* a long call: 160 keys */
    sig_init(&s, 8000);
    keys_seq(&s, expect, 60, 60);

    pj_caching_pool_init(&cp, NULL, 0);
    CHECK(tad_dtmf_port_create(&cp.factory, 8000, 160, &collect, NULL, &port)
          == PJ_SUCCESS);
    got_n = 0;
    got[0] = '\0';
    for (unsigned off = 0; off + 160 <= s.len; off += 160) {
        pjmedia_frame f;
        memset(&f, 0, sizeof(f));
        f.type = PJMEDIA_FRAME_TYPE_AUDIO;
        f.buf = s.pcm + off;
        f.size = 160 * sizeof(int16_t);
        pjmedia_port_put_frame(port, &f);
    }
    CHECK_STR(got, expect);
    pjmedia_port_destroy(port);
    pj_caching_pool_destroy(&cp);
    free(s.pcm);
}

int main(void)
{
    pj_log_set_level(1);
    if (pj_init() != PJ_SUCCESS)
        return 2;

    test_all_keys();
    test_duration();
    test_level_and_twist();
    test_not_keys();
    test_classify();
    test_port();

    pj_shutdown();
    return TEST_RESULT();
}
