# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""Rooms set up beforehand (node.configure rooms, protocol.md 3.1) and the
room block that asks for their PIN (scenario.md, room).
"""
import math
import time

import pytest

from lib import g711
from lib.controlplane import account

USER = "7301"
BLOCKS = {
    "pin": {"type": "room", "by_pin": True, "prompt": {"files": ["menu.wav"], "loop": True},
            "attempts": 2, "exhausted": "end", "full": "end"},
    "end": {"type": "hangup"},
}
ROOMS = [{"room": "family", "name": "Family", "pin": "482915", "listen_pin": "9047", "max_participants": 2},
         {"room": "club", "pin": "73016488"}]


def conf(rooms=ROOMS, **block):
    blocks = dict(BLOCKS, pin=dict(BLOCKS["pin"], **block))
    return {"accounts": [account("r", USER, scenario={"format": 1, "start": "pin", "blocks": blocks})],
            "rooms": rooms}


@pytest.fixture
def pins(plane):
    return plane(conf())


def caller(cp, ua):
    c = ua.call(USER)
    assert c.invite() == 200
    cid = cp.wait_event("call.incoming", timeout=3)["call"]
    assert cp.wait_event("call.answered", lambda m: m["call"] == cid, timeout=3)
    time.sleep(1)                       # the pause before the prompt
    return c, cid


def dial(c, keys):
    c.rtp.send_rfc4733(keys)


def joined(cp, cid, timeout=2):
    ev = cp.wait_event("call.joined", lambda m: m["call"] == cid, timeout=timeout)
    return ev and (ev["data"]["room"], ev["data"]["role"])


def ended(cp, cid, timeout=8):
    return cp.wait_event("call.ended", lambda m: m["call"] == cid, timeout=timeout) is not None


def test_pins_lead_to_their_rooms(pins):
    """As soon as a PIN is complete; the other one of a room only listens;
    a third is one too many."""
    cp, _, ua = pins
    a, ida = caller(cp, ua)
    dial(a, "482915")
    assert joined(cp, ida, timeout=1.5) == ("family", "speaker")
    b, idb = caller(cp, ua)
    dial(b, "9047")
    assert joined(cp, idb, timeout=1.5) == ("family", "listener")
    c, idc = caller(cp, ua)
    dial(c, "482915")
    assert ended(cp, idc)
    d, idd = caller(cp, ua)
    dial(d, "73016488")
    assert joined(cp, idd) == ("club", "speaker")


def test_wrong_pins_open_nothing(pins):
    """Not a PIN of any room, a part of one, ended by # or by a pause."""
    cp, _, ua = pins
    a, ida = caller(cp, ua)
    dial(a, "482914#")
    dial(a, "4829#")
    assert ended(cp, ida)
    b, idb = caller(cp, ua)
    dial(b, "7301")
    time.sleep(3.5)                     # wrong after the pause, asked again
    dial(b, "482915")
    assert joined(cp, idb) == ("family", "speaker")


def test_a_number_can_take_the_pins_of_some_rooms_only(plane):
    c = conf()
    c["accounts"][0]["scenario"]["blocks"]["pin"]["rooms"] = ["club"]
    cp, _, ua = plane(c)
    a, ida = caller(cp, ua)
    dial(a, "9047#")
    assert not joined(cp, ida, timeout=2), "the PIN of another room"
    dial(a, "73016488")
    assert joined(cp, ida) == ("club", "speaker")


def test_rooms_change_while_in_use(pins):
    """The new PIN and limit are for those who come later; who is in a room
    stays; without rooms no PIN is right."""
    cp, _, ua = pins
    a, ida = caller(cp, ua)
    dial(a, "482915")
    assert joined(cp, ida) == ("family", "speaker")
    assert cp.command("node.configure", conf([{"room": "family", "pin": "555123", "max_participants": 3}]))["kind"] == "ack"
    for _ in range(2):
        b, idb = caller(cp, ua)
        dial(b, "555123")
        assert joined(cp, idb) == ("family", "speaker")
    assert cp.command("node.configure", conf([]))["kind"] == "ack"
    c, idc = caller(cp, ua)
    dial(c, "555123#555123#")
    assert ended(cp, idc)
    assert not cp.wait_event("call.left", timeout=0.5)


def test_bad_rooms_are_refused(pins):
    cp, _, _ = pins
    for rooms, where in [
        ([{"room": "a b", "pin": "1357"}], "rooms[0].room"),
        ([{"room": "a", "pin": "135"}], "rooms[0].pin: 4 to 8 digits"),
        ([{"room": "a", "pin": 1357}], "rooms[0].pin"),
        ([{"room": "a"}], "rooms[0].pin"),
        ([{"room": "a", "pin": "1357", "listen_pin": "13579"}], "rooms[0].listen_pin"),
        ([{"room": "a", "pin": "1357", "max_participants": 0}], "rooms[0].max_participants"),
        ([{"room": "a", "pin": "1357"}, {"room": "a", "pin": "2468"}], "rooms[1].room: duplicate"),
        ([{"room": "a", "pin": "1357"}, {"room": "b", "pin": "2468", "listen_pin": "13571"}], "rooms[1]: a PIN"),
        ([{"room": "a", "pin": "1357", "host_pin": "13570"}], "rooms[0].host_pin"),
        ([{"room": "a", "pin": "1357"}, {"room": "b", "pin": "2468", "host_pin": "13571"}], "rooms[1]: a PIN"),
        ([{"room": "a", "pin": "1357", "wait_for_host": True}], "rooms[0].host_pin: missing"),
        ([{"room": "a", "pin": "1357", "end_after_host_s": 5}], "rooms[0].host_pin: missing"),
        ([{"room": "a", "pin": "1357", "host_pin": "2468", "end_after_host_s": 3601}], "rooms[0].end_after_host_s"),
        ([{"room": "a", "pin": "1357", "host_pin": "2468", "wait_for_host": 1}], "rooms[0].wait_for_host"),
        ([{"room": "a", "pin": "1357", "record": "always"}], "rooms[0].record: true or false"),
        ([{"room": "..", "pin": "1357", "record": True}], "rooms[0].room"),
        ({"a": 1}, "rooms: a list"),
    ]:
        r = cp.command("node.configure", conf(rooms))
        assert r["kind"] == "error" and r["data"]["code"] == "bad_request", (rooms, r)
        assert where in r["data"]["message"], r
        assert "1357" not in r["data"]["message"]


# --- a room with a host -----------------------------------------------------

HOSTED = [{"room": "club", "pin": "4711", "listen_pin": "5822", "host_pin": "6933",
           "wait_for_host": True, "max_participants": 2}]


def enter(cp, ua, pin):
    """A caller in the room of pin: (call, id, data of call.joined)."""
    c, cid = caller(cp, ua)
    dial(c, pin)
    ev = cp.wait_event("call.joined", lambda m: m["call"] == cid, timeout=4)
    assert ev, "not in the room"
    return c, cid, ev["data"]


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


HOLD = 1500                             # hold.wav of gen_sounds.py


def test_music_until_the_host_is_there(plane):
    cp, _, ua = plane(conf(HOSTED, announce=["menu.wav"]))
    a, ida, d = enter(cp, ua, "4711")
    assert d["role"] == "speaker" and d["waiting"] is True, d
    b, idb, d = enter(cp, ua, "5822")
    assert d["role"] == "listener" and d["waiting"] is True, d
    a.rtp.tone = 700
    assert share(b, HOLD) > 0.8, "no music"
    assert share(b, 700) < 0.05, "they hear each other already"
    # the room is full, and the host gets in
    h, idh, d = enter(cp, ua, "6933")
    assert d["role"] == "host" and "waiting" not in d and d["participants"] == 3, d
    a.rtp.tone, h.rtp.tone = None, 1000
    assert share(b, HOLD) < 0.05, "still music"
    assert share(a, 1000) > 0.8, "the host is not heard"
    a.rtp.tone, h.rtp.tone = 700, None
    assert share(h, 700) > 0.8 and share(b, 700) > 0.8
    # it stays open without the host
    h.hangup()
    assert ended(cp, idh)
    assert share(b, 700) > 0.8


def test_those_who_wait_are_reported_when_it_opens(plane):
    cp, _, ua = plane(conf(HOSTED))
    _, ida, _ = enter(cp, ua, "4711")
    c, _ = caller(cp, ua)
    dial(c, "6933")
    ev = cp.wait_event("call.joined", lambda m: m["call"] == ida, timeout=4)
    assert ev and "waiting" not in ev["data"], ev


def test_a_room_that_need_not_wait_any_more_opens(plane):
    cp, _, ua = plane(conf(HOSTED))
    a, _, _ = enter(cp, ua, "4711")
    b, _, _ = enter(cp, ua, "4711")
    a.rtp.tone = 700
    assert share(b, HOLD) > 0.8
    assert cp.command("node.configure", conf([{"room": "club", "pin": "4711"}]))["kind"] == "ack"
    assert share(b, 700) > 0.8


def test_the_room_ends_when_the_host_stays_away(plane):
    """Not at once: a host whose call dropped may come back."""
    cp, _, ua = plane(conf([{"room": "club", "pin": "4711", "host_pin": "6933", "end_after_host_s": 5}]))
    a, ida, d = enter(cp, ua, "4711")
    assert "waiting" not in d
    h, _, _ = enter(cp, ua, "6933")
    h.hangup()
    h, _, _ = enter(cp, ua, "6933")
    assert not cp.wait_event("call.left", lambda m: m["call"] == ida, timeout=6), "the host is back"
    h.hangup()
    t0 = time.monotonic()
    ev = cp.wait_event("call.left", lambda m: m["call"] == ida, timeout=8)
    assert ev and ev["data"]["reason"] == "closed", ev
    assert time.monotonic() - t0 > 4
    assert a.wait_request("BYE", timeout=3) is not None


def test_two_hosts_and_the_last_one_ends_the_room(plane):
    cp, _, ua = plane(conf([{"room": "club", "pin": "4711", "host_pin": "6933", "end_after_host_s": 1}]))
    _, ida, _ = enter(cp, ua, "4711")
    h1, _, d1 = enter(cp, ua, "6933")
    h2, _, d2 = enter(cp, ua, "6933")
    assert d1["role"] == d2["role"] == "host"
    h1.hangup()
    assert not cp.wait_event("call.left", lambda m: m["call"] == ida, timeout=3), "one host is still there"
    h2.hangup()
    assert cp.wait_event("call.left", lambda m: m["call"] == ida, timeout=4)


def test_nobody_is_hung_up_before_a_host_was_there(plane):
    cp, _, ua = plane(conf([{"room": "club", "pin": "4711", "host_pin": "6933", "end_after_host_s": 0}]))
    _, ida, _ = enter(cp, ua, "4711")
    b, idb, _ = enter(cp, ua, "4711")
    b.hangup()
    assert ended(cp, idb)
    assert not cp.wait_event("call.left", lambda m: m["call"] == ida, timeout=2)


@pytest.mark.parametrize("when", ["in the room", "during the announcement"])
def test_the_pin_of_the_host_in_a_room_nobody_asks_a_pin_for(plane, when):
    """The number leads straight to the room; so does the PIN typed there."""
    c = conf(HOSTED)
    c["accounts"] = [account("r", USER, scenario={"format": 1, "start": "r", "blocks": {
        "r": {"type": "room", "room": "club"}}})]
    cp, node, ua = plane(c)
    a, ida = caller(cp, ua)
    assert cp.wait_event("call.joined", lambda m: m["call"] == ida, timeout=5)
    h, idh = caller(cp, ua)
    if when == "in the room":
        assert cp.wait_event("call.joined", lambda m: m["call"] == idh, timeout=5)
        dial(h, "12")                   # a slip first
    dial(h, "6933")
    ev = cp.wait_event("call.joined", lambda m: m["call"] == idh and m["data"]["role"] == "host", timeout=5)
    assert ev and "waiting" not in ev["data"], ev
    h.rtp.tone = 1000
    assert share(a, 1000) > 0.8, "the host is not heard"
    assert "digit" not in node.logs(), "a PIN in the log"
