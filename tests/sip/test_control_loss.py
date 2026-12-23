# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""The control plane goes away and comes back while the node works
(protocol.md 2.1, 2.8). The node connects through a relay that the test
breaks (lib/link.py).
"""
import threading
import time

from lib.controlplane import account

MENU = {"format": 1, "start": "main", "blocks": {
    "main": {"type": "menu", "prompt": {"files": ["menu.wav"], "loop": True},
             "options": [{"keys": "1", "next": "out"}]},
    "out": {"type": "transfer", "uri": "sip:one@example.com"}}}
ROOM = {"format": 1, "start": "room", "blocks": {
    "room": {"type": "room", "room": "talk"}}}
DIAL = [r"^sip:[^@]+@example\.com$"]


def transferred(c, key="1"):
    """The call is in MENU: a key makes the scenario transfer it."""
    c.rtp.send_rfc4733(key)
    refer = c.wait_request("REFER", 6)
    return refer is not None and "sip:one@" in refer.get("Refer-To", "")


def in_background(c):
    out = {}

    def run():
        t0 = time.monotonic()
        out["code"] = c.invite()
        out["took"] = time.monotonic() - t0
    t = threading.Thread(target=run)
    t.start()
    return t, out


def test_calls_of_the_node_go_on_and_are_reported_later(plane):
    cp, node, ua = plane({"accounts": [dict(account("m", "6001"), scenario=MENU)],
                          "dial_allow": DIAL})
    before, stays = ua.call("6001"), ua.call("6001")
    assert before.invite() == 200 and stays.invite() == 200
    ids = [cp.wait_event("call.incoming", timeout=3)["call"] for _ in range(2)]

    cp.link.cut()
    assert node.wait_log("control plane disconnected", 5)
    assert transferred(before)          # the scenario goes on
    before.hangup()
    during = ua.call("6001")            # and new calls are taken as before
    assert during.invite() == 200
    assert transferred(during)
    during.hangup()
    time.sleep(0.5)

    cp.link.restore()
    hello = cp.wait_reconnected()
    assert [c["call"] for c in hello["calls"]] == [ids[1]], hello
    live = hello["calls"][0]
    assert live["driver"] == "node" and live["block"] == "main", live
    assert live["from"] and live["created_at"] <= live["answered_at"], live
    ended = [cp.wait_event("call.ended", timeout=5) for _ in range(2)]
    assert ended[0]["call"] == ids[0] and ended[1]["call"] not in ids
    for e in ended:                     # enough to tell what call it was
        cdr = e["data"]["cdr"]
        assert cdr["account"] == "m" and cdr["from"] and \
            cdr["created_at"] <= cdr["a"]["answered_at"] < cdr["a"]["ended_at"], e

    # the call that lived through it all can be ended from here again
    assert cp.command("call.hangup", call=ids[1])["kind"] == "ack"
    assert stays.wait_request("BYE", 5) is not None


def test_a_call_waiting_for_a_decision_falls_back_at_once(plane):
    acc = dict(account("y", "5002"), scenario=MENU, driver="control_plane")
    cp, node, ua = plane({"accounts": [acc, account("x", "5001")],
                          "incoming_timeout_ms": 8000, "dial_allow": DIAL})
    cp.auto_answer = False
    c, bare = ua.call("5002"), ua.call("5001", rtp=False)
    t, out = in_background(c)
    t2, out2 = in_background(bare)
    assert cp.wait_event("call.incoming", timeout=3) and cp.wait_event("call.incoming", timeout=3)
    cp.link.cut()
    t.join(10), t2.join(10)
    assert out["code"] == 200 and out["took"] < 4, out      # its scenario
    assert out2["code"] == 503 and out2["took"] < 4, out2   # it has none
    assert transferred(c)
    c.hangup()

    t0 = time.monotonic()               # new calls do not wait at all
    c = ua.call("5002")
    assert c.invite() == 200 and time.monotonic() - t0 < 1.5
    c.hangup()

    cp.link.restore()
    cp.wait_reconnected()
    ended = [cp.wait_event("call.ended", timeout=5) for _ in range(3)]
    assert all(ended), ended
    assert sorted(e["data"]["reason"] for e in ended) == \
        ["rejected", "remote_hangup", "remote_hangup"]
    time.sleep(0.5)
    cp.auto_answer = True               # it drives again
    c = ua.call("5001")
    assert c.invite() == 200
    c.hangup()


def test_a_call_the_control_plane_drives_waits_for_it(plane):
    cp, node, ua = plane({"accounts": [account("x", "5001")]})
    c = ua.call("5001")
    assert c.invite() == 200
    call = cp.wait_event("call.incoming", timeout=3)["call"]
    assert cp.command("call.play", {"files": ["menu.wav"], "loop": True}, call=call)["kind"] == "ack"
    cp.link.cut()
    assert node.wait_log("control plane disconnected", 5)
    time.sleep(2)
    assert c.rtp.level(time.monotonic() - 1) > 500, "the prompt stopped"
    cp.link.restore()
    hello = cp.wait_reconnected()
    assert [(x["call"], x["driver"], x["state"]) for x in hello["calls"]] == \
        [(call, "control_plane", "active")]
    assert cp.command("call.hangup", call=call)["kind"] == "ack"
    assert c.wait_request("BYE", 5) is not None


def test_a_conference_goes_on(plane):
    cp, node, ua = plane({"accounts": [dict(account("r", "7001"), scenario=ROOM)]})
    a, b = ua.call("7001"), ua.call("7001")
    assert a.invite() == 200 and b.invite() == 200
    cp.link.cut()
    assert node.wait_log("control plane disconnected", 5)
    time.sleep(1)
    a.rtp.tone = 1000
    time.sleep(2)
    assert b.rtp.level(time.monotonic() - 1.0) > 500, "b does not hear a"
    cp.link.restore()
    hello = cp.wait_reconnected()
    assert [c.get("room") for c in hello["calls"]] == ["talk", "talk"]
    a.hangup(), b.hangup()


def test_a_dead_network_is_noticed(plane):
    """Nothing passes and nobody closes the connection."""
    acc = dict(account("y", "5002"), scenario=MENU, driver="control_plane")
    cp, node, ua = plane({"accounts": [acc], "incoming_timeout_ms": 1000}, heartbeat_s=2)
    cp.auto_answer = False
    cp.link.freeze()
    t0 = time.monotonic()
    c = ua.call("5002")                 # not noticed yet: no decision in time
    assert c.invite() == 200
    assert 0.9 < time.monotonic() - t0 < 3
    c.hangup()
    assert node.wait_log("no traffic for 6s, dropping", 10)
    t0 = time.monotonic()
    c = ua.call("5002")                 # noticed: straight to the scenario
    assert c.invite() == 200 and time.monotonic() - t0 < 0.9
    c.hangup()
    cp.link.restore()
    cp.wait_reconnected(timeout=25)
    # what ended after the loss was noticed is reported
    assert cp.wait_event("call.ended", timeout=5), node.logs()[-3000:]


def test_a_call_without_a_decision_is_reported_to_its_end(plane):
    """The control plane was told of the call but was too slow: the node
    runs it, and the control plane hears of it like of any such call."""
    acc = dict(account("y", "5002"), scenario=MENU, driver="control_plane")
    cp, node, ua = plane({"accounts": [acc, account("x", "5001")],
                          "incoming_timeout_ms": 500, "dial_allow": DIAL})
    cp.auto_answer = False
    c = ua.call("5002")
    assert c.invite() == 200
    call = cp.wait_event("call.incoming", timeout=3)["call"]
    assert cp.wait_event("call.block", timeout=3)["call"] == call
    r = cp.command("call.play", {"files": ["menu.wav"]}, call=call)
    assert r["kind"] == "error" and r["data"]["code"] == "invalid_state", r
    c.hangup()
    ended = cp.wait_event("call.ended", timeout=5)
    assert ended["call"] == call and ended["data"]["reason"] == "remote_hangup"

    assert ua.call("5001", rtp=False).invite() == 503   # it has no scenario
    call = cp.wait_event("call.incoming", timeout=3)["call"]
    ended = cp.wait_event("call.ended", timeout=5)
    assert ended["call"] == call and ended["data"]["reason"] == "rejected"


def test_an_address_that_never_answers(start_node):
    """Packets to the control plane vanish: the node still stops at once."""
    node = start_node([], env={"TAD_CONTROL_URL": "ws://192.0.2.1:8080/v1/node",
                               "TAD_LOG_LEVEL": "4"})
    assert node.wait_log("connect failed", 15), node.logs()[-2000:]
    time.sleep(1.5)                     # in the next attempt by now
    t0 = time.monotonic()
    node.signal("SIGTERM")
    assert node.wait() == 0
    assert time.monotonic() - t0 < 8
