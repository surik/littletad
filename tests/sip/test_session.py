# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""Call sessions as the control plane sees them: call ids, the CDR in
call.ended, the B leg dropped without the call, and dial_allow
(SPEC S16, S17, B6, B7; protocol.md 2.7, 3.1).

Each test starts a node without a configuration file and a fake control
plane (lib/controlplane.py) that answers incoming calls.
"""
import re
import time

import pytest

from lib.controlplane import account
from lib.sipua import UA

UUID7 = re.compile(r"^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-"
                   r"[0-9a-f]{12}$")


@pytest.fixture
def setup(plane):
    """(control plane, caller UA, B side UA, B side URI prefix)."""
    made = []

    def _make(**configure):
        cp, node, ua = plane({"accounts": [account("s", "7001")], **configure})
        b = UA(node.name)
        made.append(b)
        return cp, ua, b, f"sip:{{}}@{b.ip}:{b.port}"

    yield _make
    for x in made:
        x.close()


def answered_call(cp, ua):
    c = ua.call("7001")
    assert c.invite() == 200
    inc = cp.wait_event("call.incoming", timeout=3)
    assert inc is not None
    assert cp.wait_event("call.answered", lambda m: m["call"] == inc["call"],
                         timeout=3)
    return c, inc["call"]


def test_call_ids_and_cdr(setup):
    cp, ua, b_side, b_uri = setup(dial_allow=[".*"])
    t0 = time.time() * 1000

    a, call = answered_call(cp, ua)
    assert UUID7.match(call), call

    uri = b_uri.format("bob")
    assert cp.command("call.dial", {"uri": uri}, call=call)["kind"] == "ack"
    b = b_side.incoming.get(timeout=5)
    ans = cp.wait_event("call.dial_answered", timeout=5)
    assert ans and ans["call"] == call
    time.sleep(0.3)
    b.hangup()
    end_b = cp.wait_event("call.dial_ended", timeout=5)
    assert end_b and end_b["call"] == call
    assert end_b["data"]["reason"] == "ended"

    assert cp.command("call.hangup", call=call)["kind"] == "ack"
    assert a.wait_request("BYE", timeout=3) is not None
    ended = cp.wait_event("call.ended", timeout=5)
    assert ended and ended["call"] == call
    d = ended["data"]
    assert d["reason"] == "local_hangup"
    cdr = d["cdr"]
    t1 = time.time() * 1000
    assert cdr["account"] == "s"
    assert t0 - 1000 <= cdr["created_at"] <= cdr["a"]["answered_at"]
    assert cdr["a"]["answered_at"] <= cdr["a"]["ended_at"] <= t1 + 1000
    leg_b = cdr["b"]
    assert leg_b["uri"] == uri
    assert (cdr["a"]["answered_at"] <= leg_b["started_at"]
            <= leg_b["answered_at"] <= leg_b["ended_at"]
            <= cdr["a"]["ended_at"])

    # the next call has an id of its own
    a2, call2 = answered_call(cp, ua)
    assert UUID7.match(call2) and call2 != call
    a2.hangup()
    ended = cp.wait_event("call.ended", timeout=5)
    assert ended["call"] == call2 and ended["data"]["reason"] == "remote_hangup"
    assert "b" not in ended["data"]["cdr"]


def test_b_leg_dropped_without_the_call(setup):
    cp, ua, b_side, b_uri = setup(dial_allow=[".*"])
    a, call = answered_call(cp, ua)

    assert cp.command("call.dial", {"uri": b_uri.format("bob")},
                      call=call)["kind"] == "ack"
    b = b_side.incoming.get(timeout=5)
    assert cp.wait_event("call.dial_answered", timeout=5)

    assert cp.command("call.dial_cancel", call=call)["kind"] == "ack"
    assert b.wait_request("BYE", timeout=3) is not None
    assert cp.wait_event("call.dial_ended", timeout=1.5) is None, \
        "a dropped B leg is not reported"
    assert a.request("OPTIONS") != 481, "the A leg went with the B leg"

    # and a new B leg can follow
    assert cp.command("call.dial", {"uri": b_uri.format("carol")},
                      call=call)["kind"] == "ack"
    assert b_side.incoming.get(timeout=5) is not None
    a.hangup()
    ended = cp.wait_event("call.ended", timeout=5)
    assert ended["data"]["cdr"]["b"]["uri"].startswith("sip:carol@")


def test_dial_allow(setup):
    cp, ua, b_side, b_uri = setup(dial_allow=["^sip:ok@"])
    a, call = answered_call(cp, ua)

    r = cp.command("call.dial", {"uri": b_uri.format("bad")}, call=call)
    assert r["kind"] == "error" and r["data"]["code"] == "forbidden", r
    time.sleep(1)
    assert b_side.invites.empty(), "an INVITE went out to a refused URI"

    assert cp.command("call.dial", {"uri": b_uri.format("ok")},
                      call=call)["kind"] == "ack"
    assert b_side.incoming.get(timeout=5) is not None
    a.hangup()
