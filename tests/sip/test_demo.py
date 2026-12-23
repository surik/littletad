# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""The demo menu, the meeting and the office line (demo/*.json), as they are
but for the operator's address and the hours. In the menu, key 1 connects to the operator, or to the answering machine when they do not
answer; every other way out of the menu ends somewhere sensible.
"""
import json
import time

import pytest

from lib.controlplane import account
from lib.sipua import UA

OPERATOR = "sip:{}@tester:5099"


@pytest.fixture
def operator():
    ua = UA("tad-node", local_port=5099)
    ua.answer["busy"] = 486
    yield ua
    ua.close()


@pytest.fixture
def demo(plane):
    """Start a node with a demo scenario and call it; change(blocks) edits
    the scenario first."""
    def start(name, who="operator", change=None):
        with open(f"/demo/{name}.json") as f:
            doc = json.load(f)
        if "operator" in doc["blocks"]:
            assert doc["blocks"]["operator"]["uri"].startswith("sip:operator@")
            doc["blocks"]["operator"]["uri"] = OPERATOR.format(who)
        if change:
            change(doc["blocks"])
        cp, node, ua = plane({"accounts": [dict(account("demo", "demo"), scenario=doc)],
                              "dial_allow": [r"^sip:[a-z]+@tester:5099$"]})
        c = ua.call("demo")
        assert c.invite() == 200
        return cp, cp.wait_event("call.incoming", timeout=3)["call"], c
    return start


@pytest.fixture
def menu(demo):
    def start(*args, **kw):
        cp, call, c = demo("menu", *args, **kw)
        enters(cp, call, "main")
        time.sleep(0.3)
        return cp, call, c
    return start


def enters(cp, call, block, timeout=6):
    """The call reaches the block; the ones on the way are not checked."""
    m = cp.wait_event_any(lambda m: m.get("call") == call and m["event"] == "call.block"
                          and m["data"]["block"] == block, timeout=timeout)
    assert m, f"never came to {block}"


def level(call, seconds=0.8):
    t0 = time.monotonic()
    time.sleep(seconds)
    return call.rtp.level(t0)


def test_operator_answers(menu, operator):
    cp, call, c = menu()
    c.rtp.send_rfc4733("1")
    b = operator.incoming.get(timeout=5)
    operator.server = c.ua.server       # hangs up at the node that called
    time.sleep(0.5)
    c.rtp.tone = 1000
    time.sleep(0.3)
    assert level(b) > 1000, "the operator does not hear the caller"
    c.rtp.tone = None
    b.rtp.tone = 600
    time.sleep(0.3)
    assert level(c) > 1000, "the caller does not hear the operator"
    b.hangup()
    assert c.wait_request("BYE", timeout=3) is not None


def test_operator_is_busy(menu, operator):
    cp, call, c = menu("busy")
    c.rtp.send_rfc4733("1")
    operator.invites.get(timeout=5)
    enters(cp, call, "message")
    assert not c.closed
    c.hangup()


def test_operator_does_not_answer(menu):
    """Nobody is at the address at all."""
    cp, call, c = menu(change=lambda b: b["operator"].update(timeout_s=2))
    c.rtp.send_rfc4733("1")
    enters(cp, call, "message")
    assert not c.closed
    c.hangup()


@pytest.mark.parametrize("hours,block", [("00:00-24:00", "open"), (None, "closed")])
def test_opening_hours_lead_back_to_the_menu(menu, hours, block):
    def change(b):
        b["hours"]["holidays"] = []
        b["hours"]["week"] = {d: [hours] if hours else [] for d in
                              ("mon", "tue", "wed", "thu", "fri", "sat", "sun")}
    cp, call, c = menu(change=change)
    c.rtp.send_rfc4733("3")
    enters(cp, call, block)
    enters(cp, call, "main")
    c.hangup()


def test_conference_by_pin(menu):
    cp, call, c = menu()
    c.rtp.send_rfc4733("2")
    enters(cp, call, "pin")
    c.rtp.send_rfc4733("1234")
    enters(cp, call, "room")
    c.hangup()


def test_silence_and_wrong_keys_say_goodbye(menu):
    def change(b):
        b["main"]["silence"]["s"] = 2
        b["main"]["attempts"] = 2
    cp, call, c = menu(change=change)
    enters(cp, call, "bye")
    assert c.wait_request("BYE", timeout=5) is not None

    ua_call = c.ua.call("demo")
    assert ua_call.invite() == 200
    call = cp.wait_event("call.incoming", timeout=3)["call"]
    enters(cp, call, "main")
    for _ in range(2):
        time.sleep(0.5)
        ua_call.rtp.send_rfc4733("9")
        time.sleep(0.8)
    enters(cp, call, "bye")
    assert ua_call.wait_request("BYE", timeout=5) is not None


def test_the_closed_line_can_be_heard_from_the_menu(menu):
    cp, call, c = menu()
    c.rtp.send_rfc4733("5")
    enters(cp, call, "after_hours")
    c.hangup()


def test_meeting_of_three(demo):
    """Three with the PIN hear each other; the fourth is told it is full."""
    cp, call, first = demo("meeting")
    members = []
    for n in (1, 2, 3):
        c = first
        if n > 1:
            c = first.ua.call("demo")
            assert c.invite() == 200
            call = cp.wait_event("call.incoming", timeout=3)["call"]
        members.append((c, call))
        enters(cp, call, "pin")
        c.rtp.send_rfc4733("1234")
        joined = cp.wait_event("call.joined", lambda m: m["call"] == call, timeout=6)
        assert joined, "not in the room"
        assert joined["data"]["room"] == "meeting" and joined["data"]["participants"] == n
    time.sleep(0.5)
    for speaker, _ in members:
        speaker.rtp.tone = 1000
        time.sleep(0.4)
        t0 = time.monotonic()
        time.sleep(0.8)
        for c, _ in members:
            heard = c.rtp.level(t0)
            assert heard < 200 if c is speaker else heard > 1000, heard
        speaker.rtp.tone = None
        time.sleep(0.4)

    late = first.ua.call("demo")
    assert late.invite() == 200
    call = cp.wait_event("call.incoming", timeout=3)["call"]
    enters(cp, call, "pin")
    late.rtp.send_rfc4733("1234")
    enters(cp, call, "full")
    assert late.wait_request("BYE", timeout=8) is not None
    for c, _ in members:
        assert not c.closed
        c.hangup()


def test_meeting_wrong_pin(demo):
    cp, call, c = demo("meeting")
    enters(cp, call, "pin")
    # typed slowly, and wrong from the first digit: one attempt, not four
    for key in "9234":
        c.rtp.send_rfc4733(key)
        time.sleep(1)
    time.sleep(1)
    c.rtp.send_rfc4733("1235")
    time.sleep(2)
    c.rtp.send_rfc4733("1234")
    enters(cp, call, "room")
    c.hangup()

    c = c.ua.call("demo")
    assert c.invite() == 200
    call = cp.wait_event("call.incoming", timeout=3)["call"]
    enters(cp, call, "pin")
    for pin in ("0000", "1111", "2222"):
        c.rtp.send_rfc4733(pin)
        time.sleep(2)
    enters(cp, call, "bye")
    assert c.wait_request("BYE", timeout=6) is not None


DAYS = ("mon", "tue", "wed", "thu", "fri", "sat", "sun")
ALWAYS = {d: ["00:00-24:00"] for d in DAYS}


def hours(week, holidays=()):
    return lambda b: b["hours"].update(week=week, holidays=list(holidays))


def test_office_is_open(demo, operator):
    cp, call, c = demo("office", change=hours(ALWAYS))
    enters(cp, call, "welcome")
    assert operator.incoming.get(timeout=5)
    c.hangup()


def test_office_is_open_and_nobody_answers(demo, operator):
    cp, call, c = demo("office", "busy", change=hours(ALWAYS))
    enters(cp, call, "nobody")
    c.hangup()


def test_office_is_closed(demo):
    cp, call, c = demo("office", change=hours({}))
    enters(cp, call, "after_hours")
    c.hangup()


def test_office_has_a_holiday(demo):
    # today and tomorrow, should midnight in Berlin come in between
    t = time.time()
    days = {time.strftime("%m-%d", time.gmtime(t + h * 3600)) for h in (0, 2, 24)}
    cp, call, c = demo("office", change=hours(ALWAYS, sorted(days)))
    enters(cp, call, "holiday")
    c.hangup()
