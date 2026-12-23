#!/usr/bin/env python3
# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""A conference participant for demos: calls the server, enters a PIN and
talks (loops demo/sounds/bot.wav) until Ctrl-C.

    python3 demo/bot.py --host 192.168.1.10 --pin 1234
"""
import argparse
import os
import sys
import time
import wave

here = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(here, "..", "tests", "sip"))

from lib import g711                      # noqa: E402
from lib.rtp import FRAME                 # noqa: E402
from lib.sipua import UA                  # noqa: E402


def load_frames(path):
    with wave.open(path) as w:
        if (w.getnchannels(), w.getsampwidth(), w.getframerate()) != (1, 2, 8000):
            sys.exit(f"{path}: need 8 kHz 16-bit mono")
        raw = w.readframes(w.getnframes())
    pcm = [int.from_bytes(raw[i:i + 2], "little", signed=True)
           for i in range(0, len(raw) - 1, 2)]
    data = g711.encode(pcm)
    return [data[i:i + FRAME] for i in range(0, len(data) - FRAME + 1, FRAME)]


def main():
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--host", default="127.0.0.1")
    ap.add_argument("--port", type=int, default=5060)
    ap.add_argument("--user", default="conf", help="account to call")
    ap.add_argument("--pin", default="1234")
    ap.add_argument("--sound", default=os.path.join(here, "sounds", "bot.wav"))
    args = ap.parse_args()

    frames = load_frames(args.sound)
    ua = UA(args.host, args.port)
    call = ua.call(args.user)
    code = call.invite()
    if code != 200:
        sys.exit(f"INVITE answered {code}")
    print(f"connected to {args.user}@{args.host}, entering PIN {args.pin}")
    time.sleep(1.5)
    call.rtp.send_rfc4733(args.pin)
    time.sleep(3)
    print("in the conference, talking; Ctrl-C to hang up")
    try:
        while not call.closed:
            if len(call.rtp.queue) < 50:
                call.rtp.queue.extend(("audio", f) for f in frames)
            time.sleep(0.5)
        print("the server hung up")
    except KeyboardInterrupt:
        pass
    finally:
        call.hangup()
        ua.close()


if __name__ == "__main__":
    main()
