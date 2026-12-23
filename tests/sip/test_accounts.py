# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""Accounts from the control plane, registrations, drain, heartbeat
(SPEC S12-S14, P2 with registrations; protocol.md 3.1-3.4).

Each test starts a node without a configuration file, a fake control
plane (lib/controlplane.py) and, where needed, a registrar
(lib/registrar.py) in this container.
"""
import time

import pytest

from lib import nodes
from lib.controlplane import account
from lib.registrar import Registrar
from lib.sipua import UA

from conftest import RETRY


@pytest.fixture
def registrar():
    made = []

    def _make(**kw):
        r = Registrar(**kw)
        made.append(r)
        return r

    yield _make
    for r in made:
        r.close()


def reg_uri(reg):
    return f"sip:{nodes.TESTER}:{reg.port}"


def registration(cp, acc, state, timeout=10):
    m = cp.wait_event("account.registration",
                      lambda m: m["account"] == acc and m["data"]["state"] == state,
                      timeout=timeout)
    assert m is not None, f"no account.registration {state} for {acc}"
    return m["data"]


# --- S12: registration ------------------------------------------------------

def test_registration_digest_retry_and_refresh(plane, registrar):
    reg = registrar(users={"1001": "secret"}, fail=[403, 403], expires=8)
    cp, node, ua = plane({"accounts": [
        account("acc-1", "1001", registrar=reg_uri(reg), password="secret")]})

    failed = registration(cp, "acc-1", "failed")
    assert failed["code"] == 403
    ok = registration(cp, "acc-1", "registered", timeout=15)
    assert ok["code"] == 200 and ok["expires_s"] == 8

    r = reg.requests
    assert [x.code for x in r[:4]] == [403, 403, 401, 200], [x.code for x in r]
    assert r[3].authorized
    # retries: the first after RETRY[0] s, the next after RETRY[1] s
    assert RETRY[0] - 0.5 < r[1].at - r[0].at < RETRY[0] + 1.5
    assert RETRY[1] - 0.5 < r[2].at - r[1].at < RETRY[1] + 1.5

    # refreshed before it expires, without a new event
    while reg._new.qsize():
        reg._new.get()
    again = reg.wait(lambda x: x.authorized and x.expires > 0, timeout=10)
    assert again is not None, "registration was not refreshed"
    assert cp.wait_event("account.registration", timeout=1) is None


def test_failed_registration_is_reported_with_its_code(plane, registrar):
    reg = registrar(users={"1002": "right"})
    cp, node, ua = plane({"accounts": [
        account("acc-2", "1002", registrar=reg_uri(reg), password="wrong")]})
    failed = registration(cp, "acc-2", "failed")
    assert failed["code"] == 403        # digest did not match
    # and it keeps trying
    assert reg.wait(lambda x: x.at - reg.requests[0].at > RETRY[0] - 0.5,
                    timeout=RETRY[0] + 3) is not None


# --- S13: accounts at runtime ----------------------------------------------

def test_accounts_change_at_runtime(plane, registrar):
    reg = registrar(users={"2001": "a", "2002": "b"})
    acc_a = account("a", "2001", registrar=reg_uri(reg), password="a")
    acc_b = account("b", "2002")
    cp, node, ua = plane({"accounts": [acc_a, acc_b]})
    registration(cp, "a", "registered")

    c = ua.call("2001")
    assert c.invite() == 200
    inc = cp.wait_event("call.incoming")
    assert inc["data"]["account"] == "a"

    # an invalid configuration is refused as a whole
    r = cp.command("node.configure", {"accounts": [acc_b, account("c", "2002")]})
    assert r["kind"] == "error" and r["data"]["code"] == "bad_request"
    assert "accounts[1].user: duplicate" in r["data"]["message"]
    r = cp.command("node.configure", {"accounts": [account("Bad id!", "2003")]})
    assert r["kind"] == "error" and "accounts[0].account" in r["data"]["message"]

    # remove a; b gets a registrar
    b2 = account("b", "2002", registrar=reg_uri(reg), password="b")
    assert cp.command("node.configure", {"accounts": [b2]})["kind"] == "ack"
    assert reg.wait(lambda x: x.user == "2001" and x.expires == 0, timeout=5), \
        "removed account was not unregistered"
    registration(cp, "a", "unregistered")
    registration(cp, "b", "registered")

    # the call on the removed account goes on
    assert c.wait_request("BYE", timeout=2) is None
    assert c.request("OPTIONS") != 481     # the dialog is still there

    # new calls: the removed number is unknown, b answers
    assert ua.call("2001", rtp=False).invite() == 404
    c2 = ua.call("2002")
    assert c2.invite() == 200
    assert cp.wait_event("call.incoming")["data"]["account"] == "b"

    # the same configuration again changes nothing
    while reg._new.qsize():
        reg._new.get()
    assert cp.command("node.configure", {"accounts": [b2]})["kind"] == "ack"
    assert reg.wait(lambda x: x.user == "2002", timeout=1.5) is None

    c.hangup()
    c2.hangup()
    assert node.wait_log("account a deleted", timeout=5), "removed account kept"


FALLBACK = {"format": 1, "start": "out", "blocks": {
    "out": {"type": "transfer", "uri": "sip:fallback-${to}@example.com"}}}


def test_fallback_to_the_scenario_of_the_account(plane):
    # the control plane drives it; the scenario is only its fallback
    with_sc = dict(account("y", "5002"), scenario=FALLBACK, driver="control_plane")
    cp, node, ua = plane({"accounts": [account("x", "5001"), with_sc],
                          "incoming_timeout_ms": 500,
                          "dial_allow": [r"^sip:[^@]+@example\.com$"],
                          "fallback": {"action": "scenario"}})
    cp.auto_answer = False
    c = ua.call("5001", rtp=False)
    assert c.invite() == 503            # no decision, and no scenario

    c = ua.call("5002")
    assert c.invite() == 200            # no decision: the scenario runs
    refer = c.wait_request("REFER", timeout=5)
    assert refer is not None and "sip:fallback-5002@" in refer.get("Refer-To", "")
    c.hangup()

    # the same configuration again changes nothing; a bad scenario is
    # refused as a whole, naming the place
    assert cp.command("node.configure", {"accounts": [account("x", "5001"), with_sc],
                                         "fallback": {"action": "scenario"}})["kind"] == "ack"
    bad = dict(with_sc, scenario={"format": 1, "start": "nope", "blocks": FALLBACK["blocks"]})
    r = cp.command("node.configure", {"accounts": [bad]})
    assert r["kind"] == "error" and "accounts[0].scenario.start" in r["data"]["message"], r


# --- node.configure: codecs, max_calls, dtmf_methods ------------------------

def test_configure_codecs_limit_and_dtmf(plane):
    acc = [account("e", "4001")]
    cp, node, ua = plane({"accounts": acc, "codecs": ["PCMU/8000"]})
    # the test client offers PCMA only
    assert ua.call("4001", rtp=False).invite() == 488

    r = cp.command("node.configure", {"accounts": acc, "max_calls": 1,
                                      "codecs": ["PCMA/8000", "PCMU/8000"],
                                      "dtmf_methods": ["info"]})
    assert r["kind"] == "ack", r
    c = ua.call("4001")
    assert c.invite() == 200
    assert "PCMA/8000" in c.final.body
    assert ua.call("4001", rtp=False).invite() == 486     # max_calls 1

    assert cp.wait_event("call.incoming") is not None
    time.sleep(0.3)
    c.rtp.send_rfc4733("5")
    assert cp.wait_event("call.dtmf", timeout=1.5) is None, "rfc4733 not off"
    c.send_info_dtmf("7")
    ev = cp.wait_event("call.dtmf", timeout=3)
    assert ev and ev["data"] == {"digit": "7", "method": "info"}

    r = cp.command("node.configure", {"accounts": acc, "codecs": ["nope/1"]})
    assert r["kind"] == "error" and "codecs" in r["data"]["message"]
    c.hangup()


# --- S14: drain; heartbeat ---------------------------------------------------

def test_drain_and_heartbeat(plane):
    cp, node, ua = plane({"accounts": [account("d", "3001")]}, heartbeat_s=1)
    hb = cp.heartbeats.get(timeout=3)["data"]
    assert hb["calls"] == 0 and hb["draining"] is False
    assert {"rooms", "streams", "recordings"} <= hb.keys()

    c = ua.call("3001")
    assert c.invite() == 200
    deadline = time.monotonic() + 4
    while cp.heartbeats.get(timeout=3)["data"]["calls"] != 1:
        assert time.monotonic() < deadline, "heartbeat does not count the call"

    assert cp.command("node.drain")["kind"] == "ack"
    assert ua.call("3001", rtp=False).invite() == 503
    assert cp.wait_event("node.drained", timeout=1.5) is None, "drained too early"
    assert c.request("OPTIONS") != 481          # the dialog is still there
    c.hangup()
    assert cp.wait_event("node.drained", timeout=5) is not None
    deadline = time.monotonic() + 4
    while not cp.heartbeats.get(timeout=3)["data"]["draining"]:
        assert time.monotonic() < deadline


def test_drain_without_calls(plane):
    cp, node, ua = plane({"accounts": [account("d", "3002")]})
    assert cp.command("node.drain")["kind"] == "ack"
    assert cp.wait_event("node.drained", timeout=2) is not None


# --- P2 with registrations ---------------------------------------------------

def test_sigterm_unregisters(plane, registrar):
    reg = registrar(users={"6001": "pw"})
    cp, node, ua = plane({"accounts": [
        account("s", "6001", registrar=reg_uri(reg), password="pw")]})
    registration(cp, "s", "registered")
    c = ua.call("6001")
    assert c.invite() == 200
    ended = time.monotonic()
    node.signal("SIGTERM")
    assert c.wait_request("BYE", timeout=5) is not None
    assert reg.wait(lambda x: x.expires == 0, timeout=5), "not unregistered"
    assert cp.wait_event("call.ended", timeout=3) is not None
    assert node.wait(timeout=10) == 0
    assert time.monotonic() - ended < 5
