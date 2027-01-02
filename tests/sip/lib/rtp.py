# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""RTP endpoint for tests: sends PCMA (silence, a tone, in-band DTMF) and
RFC 4733 telephone-events; records what it receives."""

import math
import random
import socket
import struct
import threading
import time
from collections import deque

from . import g711

RATE = 8000
FRAME = 160                    # 20 ms
PT_PCMA = 8
PT_EVENT = 101

DTMF_FREQ = {
    "1": (697, 1209), "2": (697, 1336), "3": (697, 1477), "A": (697, 1633),
    "4": (770, 1209), "5": (770, 1336), "6": (770, 1477), "B": (770, 1633),
    "7": (852, 1209), "8": (852, 1336), "9": (852, 1477), "C": (852, 1633),
    "*": (941, 1209), "0": (941, 1336), "#": (941, 1477), "D": (941, 1633),
}
EVENT_CODE = {**{str(d): d for d in range(10)}, "*": 10, "#": 11,
              "A": 12, "B": 13, "C": 14, "D": 15}


def tone_frames(freqs, ms, amp=6000):
    n = RATE * ms // 1000
    pcm = [sum(amp * math.sin(2 * math.pi * f * i / RATE) for f in freqs)
           for i in range(n)]
    data = g711.encode(pcm)
    return [data[i:i + FRAME] for i in range(0, len(data) - FRAME + 1, FRAME)]


class RtpStream:
    def __init__(self, local_ip):
        self.sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        self.sock.bind((local_ip, 0))
        self.sock.settimeout(0.2)
        self.port = self.sock.getsockname()[1]
        self.remote = None
        self.ssrc = random.getrandbits(32)
        self.seq = random.getrandbits(16)
        self.ts = random.getrandbits(32)
        self.queue = deque()       # frames queued ahead of the default frame
        self.tone = None           # continuous tone (Hz) instead of silence
        self.sending = True        # False = send nothing at all
        self.received = []         # (time, pt, payload)
        self._ev_ts = 0
        self._stop = threading.Event()
        self._threads = []

    # -- lifecycle ---------------------------------------------------------
    def start(self, remote):
        self.remote = remote
        for fn in (self._send_loop, self._recv_loop):
            t = threading.Thread(target=fn, daemon=True)
            t.start()
            self._threads.append(t)

    def stop(self):
        self._stop.set()
        for t in self._threads:
            t.join(1)
        self.sock.close()

    # -- what to send ------------------------------------------------------
    def send_rfc4733(self, digits, dur_ms=100, gap_ms=100):
        for d in digits:
            code = EVENT_CODE[d]
            n = dur_ms // 20
            for k in range(n):
                self.queue.append(("event", code, k == 0, False, FRAME * (k + 1)))
            for _ in range(3):  # end packets are sent three times
                self.queue.append(("event", code, False, True, FRAME * n))
            for _ in range(gap_ms // 20):
                self.queue.append(("audio", g711.SILENCE.to_bytes(1, "big") * FRAME))

    def send_inband(self, digits, dur_ms=100, gap_ms=100):
        for d in digits:
            for f in tone_frames(DTMF_FREQ[d], dur_ms):
                self.queue.append(("audio", f))
            for _ in range(gap_ms // 20):
                self.queue.append(("audio", g711.SILENCE.to_bytes(1, "big") * FRAME))

    def idle(self):
        """True when all queued frames/events went out."""
        return not self.queue

    # -- what was received -------------------------------------------------
    def level(self, since, until=None):
        """RMS of received PCMA audio in [since, until] (time.monotonic())."""
        until = until or time.monotonic()
        samples = []
        for t, pt, payload in list(self.received):
            if pt == PT_PCMA and since <= t <= until:
                samples.extend(g711.decode(payload))
        if not samples:
            return 0.0
        return math.sqrt(sum(s * s for s in samples) / len(samples))

    def packets(self, since=0.0):
        return sum(1 for t, _, _ in list(self.received) if t >= since)

    # -- threads -----------------------------------------------------------
    def _packet(self, pt, payload, marker=False, ts=None):
        hdr = struct.pack("!BBHII", 0x80, (0x80 if marker else 0) | pt,
                          self.seq & 0xFFFF, (self.ts if ts is None else ts) & 0xFFFFFFFF,
                          self.ssrc)
        self.seq += 1
        return hdr + payload

    def _send_loop(self):
        tone_frames_cache = {}
        tone_pos = 0
        next_t = time.monotonic()
        while not self._stop.is_set():
            next_t += 0.02
            item = self.queue.popleft() if self.queue else None
            pkt = None
            if item and item[0] == "event":
                _, code, first, end, duration = item
                if first:
                    self._ev_ts = self.ts
                payload = struct.pack("!BBH", code, (0x80 if end else 0) | 10, duration)
                pkt = self._packet(PT_EVENT, payload, marker=first, ts=self._ev_ts)
                if end and (not self.queue or self.queue[0][0] != "event"
                            or self.queue[0][2]):
                    self.ts = self._ev_ts + duration
            else:
                if item:
                    payload = item[1]
                elif self.tone:
                    frames = tone_frames_cache.setdefault(
                        self.tone, tone_frames([self.tone], 1000))
                    payload = frames[tone_pos % len(frames)]
                    tone_pos += 1
                else:
                    payload = g711.SILENCE.to_bytes(1, "big") * FRAME
                pkt = self._packet(PT_PCMA, payload)
                self.ts += FRAME
            if self.sending and self.remote:
                try:
                    self.sock.sendto(pkt, self.remote)
                except OSError:
                    pass
            delay = next_t - time.monotonic()
            if delay > 0:
                time.sleep(delay)

    def _recv_loop(self):
        while not self._stop.is_set():
            try:
                data, _ = self.sock.recvfrom(2048)
            except (socket.timeout, OSError):
                continue
            if len(data) < 12:
                continue
            pt = data[1] & 0x7F
            cc = data[0] & 0x0F
            self.received.append((time.monotonic(), pt, data[12 + 4 * cc:]))


def share(c, freq):
    """How much of what c hears is a tone of freq: 0 to 1, 0 for silence."""
    time.sleep(0.4)
    t0 = time.monotonic()
    time.sleep(0.6)
    pcm = [s for t, _, p in list(c.rtp.received) if t >= t0 for s in g711.decode(p)]
    power = sum(s * s for s in pcm) / max(len(pcm), 1)
    if power < 100 * 100:
        return 0.0
    w = 2 * math.pi * freq / 8000
    re = sum(s * math.cos(w * i) for i, s in enumerate(pcm)) / len(pcm)
    im = sum(s * math.sin(w * i) for i, s in enumerate(pcm)) / len(pcm)
    return 2 * (re * re + im * im) / power
