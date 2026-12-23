# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""Calling somebody into a room (room.invite, protocol.md 5.1; SPEC C10,
C11): the node makes the call, and whoever answers joins the room.

Each test starts a node without a configuration file and a fake control
plane; the test's user agent is both the member in the room and the phones
that are called.
"""
import queue
import time

import pytest

from lib.controlplane import account

ROOM = {"format": 1, "start": "r", "blocks": {
    "r": {"type": "room", "room": "team"}}}


@pytest.fixture
def room(plane):
    """A room "team" with one member who came in through the scenario."""
    def _make(**conf):
        cp, node, ua = plane({"accounts": [dict(account("k", "7201"), scenario=ROOM)],
                              "dial_allow": ["^sip:[a-z]+@"], **conf})
        a = ua.call("7201")
        assert a.invite() == 200
        assert cp.wait_event("call.joined", timeout=4)
        return cp, node, ua, a
    return _make


def invite(cp, ua, user, room="team", **data):
    data = {"account": "k", "uri": f"sip:{user}@{ua.ip}:{ua.port}", **data}
    return cp.command("room.invite", data, room=room)


def outgoing(cp):
    ev = cp.wait_event("call.outgoing", timeout=3)
    assert ev is not None, "no call.outgoing"
    return ev["call"], ev["data"]


def ended(cp, call, timeout=5):
    ev = cp.wait_event("call.ended", lambda m: m["call"] == call, timeout=timeout)
    assert ev is not None, "the call did not end"
    return ev["data"]


def level(call, seconds=1.0):
    t0 = time.monotonic()
    time.sleep(seconds)
    return call.rtp.level(t0)


def test_who_answers_joins_the_room(room):
    cp, node, ua, a = room()
    assert invite(cp, ua, "bob")["kind"] == "ack"
    call, d = outgoing(cp)
    assert (d["account"], d["room"], d["driver"]) == ("k", "team", "node")
    assert d["uri"].startswith("sip:bob@")
    b = ua.incoming.get(timeout=5)
    assert "7201@example.com" in b.invite_request.get("From")
    assert cp.wait_event("call.answered", lambda m: m["call"] == call, timeout=5)
    j = cp.wait_event("call.joined", lambda m: m["call"] == call, timeout=5)
    assert (j["data"]["room"], j["data"]["participants"]) == ("team", 2)
    time.sleep(0.5)
    a.rtp.tone = 1000
    time.sleep(0.4)
    assert level(b) > 1000, "the invited one does not hear the room"
    a.rtp.tone = None
    b.rtp.tone = 600
    time.sleep(0.4)
    assert level(a) > 1000, "the room does not hear the invited one"
    # mute and hang-up work as for any member
    assert cp.command("call.mute", {"muted": True}, call=call)["kind"] == "ack"
    time.sleep(0.5)
    assert level(a) < 200, "muted, but heard"
    assert cp.command("call.hangup", call=call)["kind"] == "ack"
    assert b.wait_request("BYE", 5) is not None
    e = ended(cp, call)
    assert e["reason"] == "local_hangup" and e["cdr"]["a"]["uri"] == d["uri"]
    assert not a.closed, "the others stay"


def test_busy_no_answer_and_taken_back(room):
    cp, node, ua, a = room()
    ua.answer.update(busy=486, slow=180)
    assert invite(cp, ua, "busy")["kind"] == "ack"
    call, _ = outgoing(cp)
    e = ended(cp, call)
    assert (e["reason"], e["code"]) == ("failed", 486)

    assert invite(cp, ua, "slow", timeout_s=5)["kind"] == "ack"
    call, _ = outgoing(cp)
    t0 = time.monotonic()
    assert ended(cp, call, 9)["reason"] == "no_answer"
    assert 4 < time.monotonic() - t0 < 7
    assert ua.cancelled.get(timeout=1)

    assert invite(cp, ua, "slow")["kind"] == "ack"
    call, _ = outgoing(cp)
    time.sleep(0.5)
    assert cp.command("call.hangup", call=call)["kind"] == "ack"
    e = ended(cp, call)
    assert (e["reason"], e["code"]) == ("canceled", 487)
    assert not a.closed


def test_ringing_stops_when_the_room_closes(room):
    cp, node, ua, a = room()
    ua.answer["slow"] = 180
    assert invite(cp, ua, "slow")["kind"] == "ack"
    call, _ = outgoing(cp)
    time.sleep(0.5)
    a.hangup()
    assert ended(cp, call)["reason"] == "canceled"
    assert ua.cancelled.get(timeout=2)
    # the node is empty again and takes calls
    c = ua.call("7201")
    assert c.invite() == 200


def test_taken_out_of_a_closed_room_is_hung_up(room):
    cp, node, ua, a = room()
    assert invite(cp, ua, "bob")["kind"] == "ack"
    call, _ = outgoing(cp)
    b = ua.incoming.get(timeout=5)
    assert cp.wait_event("call.joined", lambda m: m["call"] == call, timeout=5)
    assert cp.command("room.close", {"hangup": False}, room="team")["kind"] == "ack"
    assert b.wait_request("BYE", 5) is not None
    ended(cp, call)


def test_refusals(room):
    cp, node, ua, a = room(max_calls=2)
    code = lambda r: r["data"].get("code") if r["kind"] == "error" else "ack"
    assert code(invite(cp, ua, "bob", room="nobody")) == "no_such_room"
    assert code(invite(cp, ua, "bob", account="zz")) == "bad_request"
    assert code(invite(cp, ua, "bob", uri="+4930123")) == "bad_request"
    assert code(invite(cp, ua, "bob", timeout_s=1)) == "bad_request"
    assert code(invite(cp, ua, "x9")) == "forbidden"
    with pytest.raises(queue.Empty):
        ua.invites.get(timeout=0.5)
    ua.answer["slow"] = 180
    assert code(invite(cp, ua, "slow")) == "ack"
    assert code(invite(cp, ua, "bob")) == "busy"       # max_calls
    assert cp.command("node.drain")["kind"] == "ack"
    assert code(invite(cp, ua, "bob")) == "invalid_state"
