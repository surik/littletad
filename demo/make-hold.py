#!/usr/bin/env python3
# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: MIT-0
"""Makes demo/hold.wav, the music for those who wait for the host of a room:
four slow chords, plucked, that join up end to start. Our own, so nobody has
to be asked or paid.

    python3 demo/make-hold.py [FILE]
"""
import array
import math
import os
import sys
import wave

RATE = 8000
BEAT = 0.5                                      # an eighth, s
CHORDS = [(130.81, 261.63, 329.63, 392.00, 493.88),     # C  E  G  B
          (110.00, 261.63, 329.63, 392.00, 440.00),     # A  C  E  G
          (174.61, 261.63, 349.23, 440.00, 523.25),     # F  A  C
          (196.00, 246.94, 293.66, 392.00, 493.88)]     # G  B  D
STEPS = [1, 2, 3, 4, 3, 2, 3, 2]                # which note on which eighth

total = int(len(CHORDS) * len(STEPS) * BEAT * RATE)
mix = [0.0] * total


def pluck(at, freq, loud, fade):
    for i in range(int(4 * fade * RATE)):
        t = i / RATE
        env = min(1, t / 0.012) * math.exp(-t / fade)
        s = sum(a * math.sin(2 * math.pi * freq * k * t)
                for k, a in ((1, 1.0), (2, 0.35), (3, 0.12)) if freq * k < 3400)
        mix[(at + i) % total] += loud * env * s     # the end rings into the start


for c, chord in enumerate(CHORDS):
    for n, step in enumerate(STEPS):
        at = int((c * len(STEPS) + n) * BEAT * RATE)
        if n % 4 == 0:
            pluck(at, chord[0], 0.7, 0.9)
        pluck(at, chord[step], 0.5 if n % 2 else 0.6, 0.45)

peak = max(map(abs, mix))
out = sys.argv[1] if len(sys.argv) > 1 else os.path.join(os.path.dirname(os.path.abspath(__file__)), "hold.wav")
with wave.open(out, "wb") as w:                 # -12 dB: under a voice
    w.setnchannels(1)
    w.setsampwidth(2)
    w.setframerate(RATE)
    w.writeframes(array.array("h", (int(s / peak * 8200) for s in mix)).tobytes())
