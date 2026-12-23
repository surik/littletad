# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""G.711 A-law codec (the stdlib audioop module is gone in Python 3.13)."""

_SEG_END = (0x1F, 0x3F, 0x7F, 0xFF, 0x1FF, 0x3FF, 0x7FF, 0xFFF)


def _lin2alaw(pcm: int) -> int:
    pcm >>= 3
    if pcm >= 0:
        mask = 0xD5
    else:
        mask = 0x55
        pcm = -pcm - 1
    seg = next((i for i, end in enumerate(_SEG_END) if pcm <= end), 8)
    if seg >= 8:
        return 0x7F ^ mask
    aval = seg << 4
    aval |= (pcm >> 1 if seg < 2 else pcm >> seg) & 0x0F
    return aval ^ mask


def _alaw2lin(a: int) -> int:
    a ^= 0x55
    t = (a & 0x0F) << 4
    seg = (a & 0x70) >> 4
    if seg == 0:
        t += 8
    elif seg == 1:
        t += 0x108
    else:
        t = (t + 0x108) << (seg - 1)
    return t if a & 0x80 else -t


ENCODE = bytes(_lin2alaw(s) for s in range(-32768, 32768))
DECODE = [_alaw2lin(a) for a in range(256)]
SILENCE = ENCODE[32768]  # encoded 0


def encode(samples) -> bytes:
    return bytes(ENCODE[max(-32768, min(32767, int(s))) + 32768] for s in samples)


def decode(data: bytes):
    return [DECODE[b] for b in data]
