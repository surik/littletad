# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""Generate the WAV prompts used by the test scenarios."""
import math
import os
import struct
import sys
import wave

out = sys.argv[1]


def tone(name, freq, seconds=1):
    with wave.open(f"{out}/{name}", "wb") as w:
        w.setnchannels(1)
        w.setsampwidth(2)
        w.setframerate(8000)
        w.writeframes(b"".join(
            struct.pack("<h", int(8000 * math.sin(2 * math.pi * freq * i / 8000)))
            for i in range(8000 * seconds)))


tone("menu.wav", 440)
os.makedirs(f"{out}/own", exist_ok=True)
tone("own/menu.wav", 700)                       # a sounds directory of one's own
tone("hold.wav", 1500)                          # who waits for the host hears it
tone("wait_host.wav", 600)
tone("room_recorded.wav", 2100, 2)              # before a room that is recorded
