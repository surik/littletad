# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""Rooms set up beforehand (node.configure rooms, protocol.md 3.1) and the
room block that asks for their PIN (scenario.md, room).
"""
import time

import pytest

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
        ({"a": 1}, "rooms: a list"),
    ]:
        r = cp.command("node.configure", conf(rooms))
        assert r["kind"] == "error" and r["data"]["code"] == "bad_request", (rooms, r)
        assert where in r["data"]["message"], r
        assert "1357" not in r["data"]["message"]
