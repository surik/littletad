# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""Rooms driven by the control plane: joining and leaving, the member
limit, muted members and listeners, announcements, recording the mix,
closing a room (SPEC C4, C5, C7, C8, R1-R3; protocol.md 5, 6.1).

Each test starts a node without a configuration file and a fake control
plane (lib/controlplane.py) that answers incoming calls.
"""
import io
import time
import wave

import pytest

from lib.controlplane import account

USER = "7101"


@pytest.fixture
def room_plane(plane):
    def _make():
        return plane({"accounts": [account("r", USER)]},
                     env={"TAD_RECORDINGS_DIR": "/tmp/rec"})
    return _make


def member(cp, ua, room, **join):
    """An answered call joined to room: (call, call id, call.joined data)."""
    c = ua.call(USER)
    assert c.invite() == 200
    inc = cp.wait_event("call.incoming", timeout=3)
    assert inc is not None
    cid = inc["call"]
    assert cp.wait_event("call.answered", lambda m: m["call"] == cid, timeout=3)
    time.sleep(0.3)                     # media up
    r = cp.command("call.join", {"room": room, **join}, call=cid)
    assert r["kind"] == "ack", r
    ev = cp.wait_event("call.joined", lambda m: m["call"] == cid, timeout=3)
    assert ev is not None
    return c, cid, ev["data"]


def level(call, seconds=1.0):
    t0 = time.monotonic()
    time.sleep(seconds)
    return call.rtp.level(t0)


def speaking(call, tone=1000):
    call.rtp.tone = tone
    time.sleep(0.4)


def silent(*calls):
    for c in calls:
        c.rtp.tone = None
    time.sleep(0.4)


def test_join_leave_limit_and_close(room_plane):
    cp, node, ua = room_plane()
    a, ida, d = member(cp, ua, "r1", max_participants=2)
    assert d == {"room": "r1", "participants": 1, "role": "speaker", "muted": False}
    b, idb, d = member(cp, ua, "r1", max_participants=9)   # the first one counts
    assert d["participants"] == 2

    c = ua.call(USER)
    assert c.invite() == 200
    idc = cp.wait_event("call.incoming", timeout=3)["call"]
    r = cp.command("call.join", {"room": "r1"}, call=idc)
    assert r["kind"] == "error" and r["data"]["code"] == "busy", r
    c.hangup()

    assert cp.command("call.leave", call=ida)["kind"] == "ack"
    left = cp.wait_event("call.left", lambda m: m["call"] == ida, timeout=3)
    assert left["data"] == {"room": "r1", "reason": "left", "participants": 1}
    assert a.request("OPTIONS") != 481, "leaving the room ended the call"

    b.hangup()
    seen = []
    deadline = time.monotonic() + 5
    while len(seen) < 3 and time.monotonic() < deadline:
        try:
            m = cp.events.get(timeout=0.5)
        except Exception:
            continue
        if m["event"] in ("call.left", "call.ended", "room.closed") and \
                m.get("call", idb) == idb:
            seen.append(m)
    names = [m["event"] for m in seen]
    assert "call.ended" in names and \
        names.index("call.left") < names.index("call.ended"), names
    assert seen[0]["data"]["reason"] == "hangup"
    assert "room.closed" in names
    closed = next(m for m in seen if m["event"] == "room.closed")
    assert closed["room"] == "r1" and closed["data"]["max_participants"] == 2
    a.hangup()


def test_muted_members_and_listeners(room_plane):
    cp, node, ua = room_plane()
    a, ida, _ = member(cp, ua, "r2", max_participants=4)
    b, idb, d = member(cp, ua, "r2", role="listener")
    assert d["role"] == "listener" and d["muted"] is False
    c, idc, d = member(cp, ua, "r2", muted=True)
    assert d["role"] == "speaker" and d["muted"] is True   # the web page shows it
    time.sleep(0.5)

    speaking(a)
    assert level(b) > 1000, "a listener does not hear the room"
    assert level(c) > 1000, "a muted member does not hear the room"
    silent(a)

    speaking(b, 600)
    assert level(a) < 200, "a listener is heard"
    silent(b)

    speaking(c, 600)
    assert level(a) < 200, "a muted member is heard"
    assert cp.command("call.mute", {"muted": False}, call=idc)["kind"] == "ack"
    time.sleep(0.3)
    assert level(a) > 1000, "unmuted, still not heard"
    assert cp.command("call.mute", {"muted": True}, call=idc)["kind"] == "ack"
    time.sleep(0.3)
    assert level(a) < 200, "muted again, still heard"
    silent(c)

    r = cp.command("call.mute", {"muted": True}, call=ida)
    assert r["kind"] == "ack"
    r = cp.command("call.join", {"room": "r2", "role": "boss"}, call=ida)
    assert r["kind"] == "error" and r["data"]["code"] == "bad_request"
    for x in (a, b, c):
        x.hangup()


def test_announcement_and_recording_of_the_mix(room_plane):
    cp, node, ua = room_plane()
    a, ida, _ = member(cp, ua, "r3")
    b, idb, _ = member(cp, ua, "r3")

    r = cp.command("recording.start", {"room": "r3"}, recording="rec-r3")
    assert r["kind"] == "ack", r
    t0 = time.monotonic()
    r = cp.command("room.play", {"files": ["menu.wav"], "tag": "hi"}, room="r3")
    assert r["kind"] == "ack", r
    assert level(a, 0.6) > 1000 and level(b, 0.2) > 1000, "announcement not heard"
    done = cp.wait_event("room.play_done", timeout=3)
    assert done and done["room"] == "r3" and done["data"] == {"tag": "hi"}

    speaking(a)
    time.sleep(0.6)
    silent(a)
    assert cp.command("recording.stop", recording="rec-r3")["kind"] == "ack"
    elapsed = (time.monotonic() - t0) * 1000
    rec = cp.wait_event("recording.done", timeout=3)
    assert rec and rec["recording"] == "rec-r3"
    d = rec["data"]
    assert d["room"] == "r3" and d["file"] == "rec-r3.wav"
    assert elapsed - 800 < d["duration_ms"] < elapsed + 800, d
    assert d["bytes"] > 8000
    wav = node.files("/tmp/rec/rec-r3.wav")["rec-r3.wav"]
    assert len(wav) == d["bytes"], "reported before the file was complete"
    with wave.open(io.BytesIO(wav)) as w:
        assert w.getnframes() * 1000 // w.getframerate() == d["duration_ms"]

    # a call's own recording stops when the call ends
    r = cp.command("recording.start", {"call": ida}, recording="rec-a")
    assert r["kind"] == "ack", r
    r = cp.command("recording.start", {"call": idb}, recording="rec-a")
    assert r["kind"] == "error", "the same recording id twice"
    time.sleep(0.5)
    a.hangup()
    rec = cp.wait_event("recording.done", timeout=3)
    assert rec and rec["recording"] == "rec-a" and rec["data"]["call"] == ida
    b.hangup()


def test_close_with_and_without_hangup(room_plane):
    cp, node, ua = room_plane()
    a, ida, _ = member(cp, ua, "r4")
    b, idb, _ = member(cp, ua, "r4")
    assert cp.command("room.close", {"hangup": False}, room="r4")["kind"] == "ack"
    for cid in (ida, idb):
        left = cp.wait_event("call.left", lambda m: m["call"] == cid, timeout=3)
        assert left and left["data"]["reason"] == "closed"
    assert cp.wait_event("room.closed", lambda m: m["room"] == "r4", timeout=3)
    assert a.request("OPTIONS") != 481 and b.request("OPTIONS") != 481

    assert cp.command("room.play", {"files": ["menu.wav"]},
                      room="r4")["data"]["code"] == "no_such_room"

    for cid in (ida, idb):
        assert cp.command("call.join", {"room": "r5"}, call=cid)["kind"] == "ack"
    assert cp.command("room.close", room="r5")["kind"] == "ack"
    assert a.wait_request("BYE", timeout=3) is not None
    assert b.wait_request("BYE", timeout=3) is not None
