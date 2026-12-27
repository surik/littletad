# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""Scenario blocks beyond what the other suites use (docs/scenario.md):
input up to a key, invalid input with limited attempts, silence, a full
room refusing a call before it is answered, variables from the call,
opening hours.

Each test starts a node of its own with scenarios written here; the
outcome is visible in Refer-To (transfer blocks), BYE or the final status.
"""
import datetime
import json
import os
import shutil
import time
import uuid

import pytest

from lib import nodes
from lib.sipua import TcpUA, UA

CONFIG = "--config=/etc/littletad/node.json"


def doc(start, blocks):
    return {"format": 1, "start": start, "blocks": blocks}


def to(uri):
    return {"type": "transfer", "uri": uri}


PROMPT = {"files": ["menu.wav"], "loop": True}

ALL_WEEK = {d: ["00:00-24:00"] for d in ("mon", "tue", "wed", "thu", "fri", "sat", "sun")}
# yesterday, today and tomorrow in UTC cover today in Berlin
_today = datetime.datetime.now(datetime.timezone.utc).date()
AROUND_TODAY = [str(_today + datetime.timedelta(days=k)) for k in (-1, 0, 1)]


def hours(week, open_, closed, **extra):
    return {"type": "hours", "timezone": "Europe/Berlin", "week": week,
            "open": open_, "closed": closed, **extra}

SCENARIOS = {
    # input up to #, then the digits come back in Refer-To
    "until": doc("main", {
        "main": {"type": "input", "prompt": PROMPT, "until": "#",
                 "save_as": "code", "next": "out"},
        "out": to("sip:got-${code}@example.com")}),
    # two digits, two attempts, then the call ends
    "attempts": doc("main", {
        "main": {"type": "input", "prompt": PROMPT, "digits": 2,
                 "next": "out", "attempts": 2, "exhausted": "end"},
        "out": to("sip:got-${digits}@example.com"),
        "end": {"type": "hangup"}}),
    # nothing pressed for 1 s
    "silence": doc("main", {
        "main": {"type": "menu", "prompt": PROMPT,
                 "options": [{"keys": "1", "next": "one"}],
                 "silence": {"s": 1, "next": "quiet"}},
        "one": to("sip:one@example.com"),
        "quiet": to("sip:quiet@example.com")}),
    # a key ends the call, at once
    "bye": doc("main", {
        "main": {"type": "input", "prompt": PROMPT, "until": "#", "next": "end"},
        "end": {"type": "hangup"}}),
    # the pause between the answer and the first sound: the default one, one
    # of its own, none
    "pause": doc("main", {"main": {"type": "message", **PROMPT}}),
    "pause_long": doc("answer", {
        "answer": {"type": "answer", "pause_ms": 2000, "next": "main"},
        "main": {"type": "input", "prompt": PROMPT, "digits": 1, "next": "out"},
        "out": to("sip:got-${digits}@example.com")}),
    "pause_none": doc("answer", {
        "answer": {"type": "answer", "pause_ms": 0, "next": "main"},
        "main": {"type": "message", **PROMPT}}),
    # a room for one
    "single": doc("main", {
        "main": {"type": "room", "room": "solo", "max_participants": 1}}),
    # what the scenario knows about the call
    "vars": doc("main", {
        "main": {"type": "wait", "s": 1, "next": "out"},
        "out": to("sip:${from}.${to}.${header.X-Tag}@example.com")}),
    # opening hours: always open; never open (refused before the answer);
    # open, but today is a holiday
    "open": doc("when", {
        "when": hours(ALL_WEEK, "out", "shut"),
        "out": to("sip:open@example.com"),
        "shut": {"type": "hangup", "code": 480}}),
    "closed": doc("when", {
        "when": hours({}, "out", "shut"),
        "out": to("sip:open@example.com"),
        "shut": {"type": "hangup", "code": 480}}),
    "holiday": doc("when", {
        "when": hours(ALL_WEEK, "out", "shut", holidays=AROUND_TODAY, holiday="hol"),
        "out": to("sip:open@example.com"),
        "hol": to("sip:holiday@example.com"),
        "shut": {"type": "hangup", "code": 480}}),
}


@pytest.fixture
def node_ua(start_node):
    """A node running SCENARIOS, and a user agent for it."""
    name = "case-" + uuid.uuid4().hex[:8]
    path = f"{nodes.WORK}/{name}"
    os.makedirs(path)
    shutil.copy(f"{nodes.WORK}/menu.wav", path)
    accs = []
    for user, sc in SCENARIOS.items():
        with open(f"{path}/{user}.json", "w") as fh:
            json.dump(sc, fh)
        accs.append({"account": user, "user": user, "domain": "127.0.0.1",
                     "scenario": f"{user}.json"})
    with open(f"{path}/node.json", "w") as fh:
        json.dump({"node": {"log_level": 4, "max_calls": 8, "transport": "udp+tcp"},
                   "codecs": ["PCMA/8000", "PCMU/8000"],
                   "accounts": accs}, fh)
    node = start_node([CONFIG], work=f"{os.environ['TAD_WORK_HOST']}/{name}")
    assert node.wait_log(" ready: ", 15), node.logs()[-3000:]
    ua = UA(node.name)
    yield ua
    ua.close()


def refer_user(call, timeout=6):
    refer = call.wait_request("REFER", timeout)
    if refer is None:
        return None
    return refer.get("Refer-To", "").split("sip:", 1)[1].split("@", 1)[0]


def answered(ua, user, **kw):
    c = ua.call(user, **kw)
    assert c.invite() == 200
    time.sleep(0.5)
    return c


def test_input_until_key(node_ua):
    c = answered(node_ua, "until")
    c.rtp.send_rfc4733("4711#")
    assert refer_user(c) == "got-4711"
    c.hangup()


def test_invalid_input_and_attempts(node_ua):
    c = answered(node_ua, "attempts")
    c.rtp.send_rfc4733("1")          # too short: invalid after the pause
    time.sleep(3.5)
    assert c.wait_request("BYE", timeout=0.1) is None, "ended after one try"
    c.rtp.send_rfc4733("12")
    assert refer_user(c) == "got-12"
    c.hangup()

    c = answered(node_ua, "attempts")
    c.rtp.send_rfc4733("1")
    time.sleep(3.5)
    c.rtp.send_rfc4733("123")        # too long: invalid at once
    assert c.wait_request("BYE", timeout=5) is not None, "attempts not limited"


def test_many_calls_ended_by_a_key(node_ua):
    """The key arrives on the media thread, the session is freed on another:
    a node that mixes them up reads freed memory sooner or later (the
    sanitizer image stops at once)."""
    for _ in range(15):
        calls = [node_ua.call("bye") for _ in range(4)]
        for c in calls:
            assert c.invite() == 200
        time.sleep(0.1)
        for c in calls:
            c.rtp.send_rfc4733("1#", dur_ms=40, gap_ms=40)
        for c in calls:
            assert c.wait_request("BYE", timeout=5) is not None


def first_sound(ua, user):
    """Seconds from the answer to the first sound."""
    c = ua.call(user)
    assert c.invite() == 200
    t0 = time.monotonic()
    while c.rtp.level(t0) < 100:
        assert time.monotonic() - t0 < 4, "no sound"
        time.sleep(0.01)
    c.hangup()
    return time.monotonic() - t0


def test_pause_before_the_first_sound(node_ua):
    assert first_sound(node_ua, "pause_none") < 0.35
    assert 0.4 < first_sound(node_ua, "pause") < 0.9
    assert 1.9 < first_sound(node_ua, "pause_long") < 2.4


def test_key_in_the_pause_is_not_lost(node_ua):
    c = node_ua.call("pause_long")
    assert c.invite() == 200
    c.rtp.send_rfc4733("7")
    t0 = time.monotonic()
    assert refer_user(c) == "got-7"
    assert time.monotonic() - t0 < 1.5, "the key waited for the end of the pause"
    c.hangup()


def test_silence(node_ua):
    c = node_ua.call("silence")
    t0 = time.monotonic()               # the block starts with the answer
    assert c.invite() == 200
    assert refer_user(c, timeout=4) == "quiet"
    assert 0.8 < time.monotonic() - t0 < 2.5
    c.hangup()


def test_full_room_rejects_before_answer(node_ua):
    first = answered(node_ua, "single")
    second = node_ua.call("single")
    assert second.invite() == 486
    first.hangup()
    time.sleep(0.5)
    third = node_ua.call("single")   # the room went with its last member
    assert third.invite() == 200
    third.hangup()


def test_variables_from_the_call(node_ua):
    c = answered(node_ua, "vars", headers={"X-Tag": "t42"})
    assert refer_user(c) == "tester.vars.t42"
    c.hangup()


@pytest.mark.parametrize("contact", ["nat", "listener", "reconnect"])
def test_calls_over_tcp(node_ua, contact):
    """What the node sends into a call that came over TCP arrives: on the
    caller's own connection, or, when that is gone, where the caller's Contact
    listens."""
    ua = TcpUA(node_ua.server[0], listen=contact != "nat")
    try:
        c = answered(ua, "until")
        c.rtp.send_rfc4733("4711")
        time.sleep(1)
        if contact == "reconnect":
            ua.drop()
        c.rtp.send_rfc4733("#")
        assert refer_user(c) == "got-4711"
        c.close()

        if contact != "reconnect":
            c = answered(ua, "bye")
            c.rtp.send_rfc4733("1#")
            assert c.wait_request("BYE", timeout=5) is not None, "not told of the end"
        assert ua.accepted == (1 if contact == "reconnect" else 0)
    finally:
        ua.close()


def test_opening_hours(node_ua):
    c = answered(node_ua, "open")
    assert refer_user(c) == "open"
    c.hangup()

    # closed: the hours block does not answer, so the call is refused
    c = node_ua.call("closed")
    assert c.invite() == 480

    c = answered(node_ua, "holiday")
    assert refer_user(c) == "holiday"
    c.hangup()
