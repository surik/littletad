# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""Rooms that are recorded as set up (rooms[].record, protocol.md 3.1; SPEC
C14): everybody is told before they join, and nobody is recorded who was not."""
import io
import json
import math
import os
import struct
import time
import wave

import pytest

from test_room_pins import USER, caller, conf, dial, ended, enter, share

NOTICE, HOLD = 2100, 1500               # gen_sounds.py
REC = [{"room": "club", "pin": "4711", "host_pin": "6933", "record": True}]


@pytest.fixture
def rec(plane):
    def _make(rooms=REC, **more):
        return plane({**conf(rooms), **more}, env={"TAD_RECORDINGS_DIR": "/tmp/rec"})
    return _make


def recordings(node, cp):
    """The notes of the recordings, when the last one is complete."""
    assert cp.wait_event("recording.done", timeout=5), "no recording.done"
    files = node.files("/tmp/rec")
    notes = [(n, json.loads(b)) for n, b in files.items() if n.endswith(".json")]
    return files, notes


def tone_in(wav, freq):
    with wave.open(io.BytesIO(wav)) as w:
        rate, pcm = w.getframerate(), struct.unpack(f"<{w.getnframes()}h", w.readframes(w.getnframes()))
    k = 2 * math.pi * freq / rate
    re = sum(s * math.cos(k * i) for i, s in enumerate(pcm)) / len(pcm)
    im = sum(s * math.sin(k * i) for i, s in enumerate(pcm)) / len(pcm)
    return 2 * math.hypot(re, im)


def test_told_then_recorded(rec):
    cp, node, ua = rec()
    a, ida = caller(cp, ua)
    dial(a, "4711")
    time.sleep(0.8)                     # it is typed
    assert share(a, NOTICE) > 0.8, "not told"
    assert cp.wait_event("call.joined", lambda m: m["call"] == ida, timeout=4)
    time.sleep(1)                       # alone: nothing to record yet
    b, idb, _ = enter(cp, ua, "4711")
    t0 = time.time()
    a.rtp.tone = 1000
    time.sleep(2)
    a.hangup()
    b.hangup()
    files, notes = recordings(node, cp)
    assert len(notes) == 1, files.keys()
    name, n = notes[0]
    assert "rooms/club/" in name and name.endswith(n["id"] + ".json")
    assert n["room"] == "club" and n["participants"] == 2
    assert 1500 < n["duration_ms"] < 4500 and abs(n["at"] / 1000 - t0) < 3, n
    wav = files[name[:-5] + ".wav"]
    assert tone_in(wav, 1000) > 500, "the conversation is not in it"
    assert tone_in(wav, NOTICE) < 100


def test_the_host_cannot_skip_it(rec):
    """Typed into the announcement, the PIN of the host does not cut it off."""
    c = conf(REC)
    cp, _, ua = rec()
    c["accounts"][0]["scenario"] = {"format": 1, "start": "r", "blocks": {"r": {"type": "room", "room": "club"}}}
    assert cp.command("node.configure", c)["kind"] == "ack"
    a, ida = caller(cp, ua)
    dial(a, "6933")
    assert share(a, NOTICE) > 0.8, "not told"
    ev = cp.wait_event("call.joined", lambda m: m["call"] == ida, timeout=5)
    assert ev and ev["data"]["role"] == "host", ev


def test_waiting_is_not_recorded(rec):
    cp, node, ua = rec([dict(REC[0], wait_for_host=True)])
    a, _, d = enter(cp, ua, "4711")
    b, _, _ = enter(cp, ua, "4711")
    assert d["waiting"]
    time.sleep(1)
    h, idh, _ = enter(cp, ua, "6933")
    h.rtp.tone = 1000
    time.sleep(1.5)
    for c in (a, b, h):
        c.hangup()
    files, notes = recordings(node, cp)
    (name, n), = notes
    assert n["participants"] == 3 and n["duration_ms"] < 3500, n
    assert tone_in(files[name[:-5] + ".wav"], HOLD) < 100, "the music is in it"


def test_turned_on_or_off_while_they_talk(rec):
    """On: for the next time, these were not told. Off: at once."""
    off = [dict(REC[0], record=False)]
    cp, node, ua = rec(off)
    a, _, _ = enter(cp, ua, "4711")
    b, idb, _ = enter(cp, ua, "4711")
    assert cp.command("node.configure", conf(REC))["kind"] == "ack"
    c, idc, _ = enter(cp, ua, "4711")
    for x in (a, b, c):
        x.hangup()
    assert not cp.wait_event("recording.done", timeout=2), "recorded, and not told"
    a, ida, _ = enter(cp, ua, "4711")
    b, _, _ = enter(cp, ua, "4711")
    time.sleep(1)
    assert cp.command("node.configure", conf(off))["kind"] == "ack"
    assert cp.wait_event("recording.done", timeout=3)
    assert not cp.wait_event("call.left", lambda m: m["call"] == ida, timeout=1)


def test_who_is_called_in_is_told_too(rec):
    cp, node, ua = rec(dial_allow=["^sip:[a-z]+@"])
    a, _, _ = enter(cp, ua, "4711")
    r = cp.command("room.invite", {"account": "r", "uri": f"sip:bob@{ua.ip}:{ua.port}"}, room="club")
    assert r["kind"] == "ack", r
    call = cp.wait_event("call.outgoing", timeout=3)["call"]
    b = ua.incoming.get(timeout=5)
    assert cp.wait_event("call.answered", lambda m: m["call"] == call, timeout=5)
    time.sleep(0.5)
    assert share(b, NOTICE) > 0.8, "not told"
    assert cp.wait_event("call.joined", lambda m: m["call"] == call, timeout=5)
    a.rtp.tone = 1000
    assert share(b, 1000) > 0.8


def test_not_recorded_without_the_notice(rec):
    os.rename("/work/room_recorded.wav", "/work/room_recorded.off")   # run.sh: the nodes' sounds
    try:
        cp, node, ua = rec()
        a, _, _ = enter(cp, ua, "4711")
        b, _, _ = enter(cp, ua, "4711")
        a.hangup()
        b.hangup()
        assert not cp.wait_event("recording.done", timeout=2)
        assert "no room_recorded.wav" in node.logs()
    finally:
        os.rename("/work/room_recorded.off", "/work/room_recorded.wav")
