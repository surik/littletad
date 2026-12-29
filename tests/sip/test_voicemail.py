# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""The answering machine: the record block of a scenario (docs/scenario.md
3; SPEC V1-V5). The caller hears the greeting and a beep and speaks; the
message is a WAV file with a note next to it, and recording.done for the
control plane.

Each test starts a node without a configuration file and a fake control
plane.
"""
import array
import io
import json
import math
import time
import wave

import pytest

from lib import g711
from lib.controlplane import account

BYE = {"type": "hangup"}


def scenario(**record):
    return {"format": 1, "start": "msg", "blocks": {
        "msg": {"type": "record", "prompt": {"files": ["menu.wav"]},
                "mailbox": "home", "silence_s": 2, "next": "saved",
                "empty": "nothing", "full": "full", **record},
        "saved": BYE, "nothing": BYE, "full": BYE}}


@pytest.fixture
def machine(plane):
    def _make(env=None, **record):
        return plane({"accounts": [dict(account("m", "6001"),
                                        scenario=scenario(**record))]},
                     env={"TAD_RECORDINGS_DIR": "/tmp/rec", **(env or {})})
    return _make


def call(cp, ua):
    c = ua.call("6001")
    assert c.invite() == 200
    return c, cp.wait_event("call.incoming", timeout=3)["call"]


def went_to(cp, cid, timeout=6):
    """The block after the record block. It is entered at once; the file is
    finished, and recording.done sent, a moment later."""
    ev = cp.wait_event("call.block", lambda m: m["call"] == cid and
                       m["data"]["block"] != "msg", timeout=timeout)
    return ev and ev["data"]["block"]


def no_message(cp, cid):
    """Why there is no message, as call.ended has it; None: nothing said."""
    ev = cp.wait_event("call.ended", lambda m: m["call"] == cid, timeout=5)
    return ev["data"]["cdr"].get("no_message")


def beep(c, timeout=3):
    """Wait until the beep after the greeting is over."""
    deadline = time.monotonic() + timeout
    heard = False
    while time.monotonic() < deadline:
        on = c.rtp.level(time.monotonic() - 0.1) > 500
        if heard and not on:
            time.sleep(0.2)
            return True
        heard = heard or on
        time.sleep(0.02)
    return False


def stored(node):
    """The messages in the node's files: (note, samples, rate)."""
    try:
        files = node.files("/tmp/rec")
    except RuntimeError:                # no directory: never recorded
        return []
    assert not [f for f in files if ".part" in f], files.keys()
    out = []
    for name in sorted(f for f in files if f.endswith(".json")):
        assert name.startswith("rec/voicemail/home/"), name
        with wave.open(io.BytesIO(files[name[:-5] + ".wav"])) as w:
            pcm = array.array("h", w.readframes(w.getnframes()))
            out.append((json.loads(files[name]), pcm, w.getframerate()))
    assert len(files) == 2 * len(out), files.keys()
    return out


def share(pcm, rate, freq):
    """How much of the energy of pcm is at freq (0..1)."""
    n = len(pcm)
    re = sum(v * math.cos(2 * math.pi * freq * i / rate) for i, v in enumerate(pcm))
    im = sum(v * math.sin(2 * math.pi * freq * i / rate) for i, v in enumerate(pcm))
    energy = sum(v * v for v in pcm)
    return 2 * (re * re + im * im) / (n * energy) if energy else 0.0


def test_greeting_beep_message(machine):
    cp, node, ua = machine()
    c, cid = call(cp, ua)
    t0 = time.monotonic()
    time.sleep(0.6)
    assert c.rtp.level(t0 + 0.2) > 1000, "no greeting"
    time.sleep(0.6)                     # the greeting is 1 s long
    assert beep(c), "no beep"
    c.rtp.tone = 600
    time.sleep(2)
    c.rtp.tone = None                   # 2 s of silence end the message
    t1 = time.monotonic()
    assert went_to(cp, cid) == "saved"
    assert 1.5 < time.monotonic() - t1 < 3.5
    ev = cp.wait_event("recording.done", timeout=3)
    assert ev is not None, "no recording.done"
    [(note, pcm, rate)] = stored(node)

    d = ev["data"]
    assert ev["recording"] == note["id"]
    assert d["file"] == f"voicemail/home/{note['id']}.wav"
    for f in ("mailbox", "call", "caller", "from", "at", "duration_ms", "bytes"):
        assert d[f] == note[f], f
    assert (note["mailbox"], note["call"], note["account"]) == ("home", cid, "m")
    assert note["caller"] == "tester"
    assert note["from"].startswith("<sip:tester@"), note    # and where that is
    assert abs(note["at"] / 1000 - time.time()) < 60
    assert abs(note["duration_ms"] - len(pcm) * 1000 / rate) < 50
    assert 3500 < note["duration_ms"] < 5500, note

    voice = pcm[int(0.8 * rate):int(1.6 * rate)]
    assert share(voice, rate, 600) > 0.8, "the caller is not in the message"
    # neither the greeting (440 Hz) nor the beep (1000 Hz)
    start = pcm[:int(0.5 * rate)]
    assert share(start, rate, 440) < 0.1 and share(start, rate, 1000) < 0.1


def test_hanging_up_keeps_the_message(machine):
    cp, node, ua = machine()
    c, cid = call(cp, ua)
    time.sleep(0.4)
    c.rtp.send_rfc4733("1")             # any key skips the greeting
    assert beep(c)
    c.rtp.tone = 600
    time.sleep(1.5)
    c.hangup()
    assert no_message(cp, cid) is None
    ev = cp.wait_event("recording.done", timeout=3)
    assert ev is not None and ev["data"]["call"] == cid
    [(note, _, _)] = stored(node)
    assert note["id"] == ev["recording"]


def test_nobody_spoke(machine):
    cp, node, ua = machine()
    c, cid = call(cp, ua)
    assert went_to(cp, cid) == "nothing"
    assert no_message(cp, cid) == "silence"
    c2, cid2 = call(cp, ua)
    assert beep(c2)
    c2.hangup()                         # the caller hangs up after the beep
    assert no_message(cp, cid2) == "silence"
    c3, cid3 = call(cp, ua)
    time.sleep(0.4)
    c3.hangup()                         # and in the greeting: not recorded
    assert no_message(cp, cid3) is None
    assert cp.wait_event("recording.done", timeout=1.5) is None
    assert stored(node) == []


def test_one_short_word_is_a_message_and_a_click_is_not(machine):
    cp, node, ua = machine()
    for ms, block in ((160, "saved"), (20, "nothing")):
        c, cid = call(cp, ua)
        time.sleep(0.3)
        c.rtp.send_rfc4733("1")
        assert beep(c)
        time.sleep(0.5)
        c.rtp.send_inband("5", dur_ms=ms)
        time.sleep(1)
        c.rtp.send_rfc4733("#")
        assert went_to(cp, cid) == block, f"{ms} ms of sound"
    assert len(stored(node)) == 1


def test_key_and_time_limit_end_the_message(machine):
    cp, node, ua = machine(max_s=3, silence_s=0, prompt={"files": ["menu.wav"]})
    c, cid = call(cp, ua)
    assert beep(c, 4)
    c.rtp.tone = 600
    time.sleep(1.5)
    c.rtp.send_rfc4733("5")             # not the key that ends it
    time.sleep(0.4)
    c.rtp.send_rfc4733("#")
    t0 = time.monotonic()
    assert went_to(cp, cid) == "saved" and time.monotonic() - t0 < 1
    c2, cid2 = call(cp, ua)
    assert beep(c2, 4)
    c2.rtp.tone = 600
    t0 = time.monotonic()
    assert went_to(cp, cid2) == "saved"
    assert 2 < time.monotonic() - t0 < 4
    assert cp.wait_event("recording.done", timeout=3)
    assert len(stored(node)) == 2


def test_full_mailbox(machine):
    cp, node, ua = machine(max_messages=1, beep=False, prompt={"files": ["none.wav"]})
    c, cid = call(cp, ua)               # a missing greeting is skipped
    time.sleep(0.3)
    c.rtp.tone = 600
    time.sleep(1.5)
    c.rtp.send_rfc4733("#")
    assert went_to(cp, cid) == "saved"
    assert cp.wait_event("recording.done", timeout=3)
    c2, cid2 = call(cp, ua)
    assert went_to(cp, cid2) == "full"
    assert len(stored(node)) == 1


def test_a_stopping_node_keeps_the_message(machine):
    cp, node, ua = machine()
    c, cid = call(cp, ua)
    assert beep(c)
    c.rtp.tone = 600
    time.sleep(1.5)
    node.signal("SIGTERM")
    assert node.wait(20) == 0
    assert len(stored(node)) == 1


def test_own_sound_file_replaces_the_stock_one(machine):
    """menu.wav is in the working directory (440 Hz) and in the sounds
    directory (700 Hz): the latter is played."""
    cp, node, ua = machine(env={"TAD_SOUNDS_DIR": "/etc/littletad/own"})
    c, _ = call(cp, ua)
    t0 = time.monotonic()
    time.sleep(1.3)                     # the pause after the answer too
    pcm = [v for t, pt, p in list(c.rtp.received) if pt == 8 and t > t0 + 0.8
           for v in g711.decode(p)]
    assert share(pcm, 8000, 700) > 0.8 and share(pcm, 8000, 440) < 0.1
    c.hangup()
