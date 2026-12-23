# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""Who drives a call on an account from the control plane (protocol.md
3.1, 4.2): the node, running the scenario sent with the account, while the
control plane follows its events; or the control plane, step by step with
call.* commands.

Each test starts a node without a configuration file and a fake control
plane (lib/controlplane.py).
"""
import threading
import time

from lib.controlplane import account

MENU = {"format": 1, "start": "main", "blocks": {
    "main": {"type": "menu", "prompt": {"files": ["menu.wav"], "loop": True},
             "options": [{"keys": "1", "next": "out"}]},
    "out": {"type": "transfer", "uri": "sip:one@example.com"}}}


def events_of(cp, call, until, timeout=8):
    """Event names of one call, in order, up to and including until."""
    names, deadline = [], time.monotonic() + timeout
    while time.monotonic() < deadline:
        m = cp.wait_event_any(lambda m: m.get("call") == call,
                              timeout=deadline - time.monotonic())
        if m is None:
            break
        names.append((m["event"], m["data"]))
        if m["event"] == until:
            break
    return names


def test_node_runs_the_scenario_and_reports_the_call(plane):
    cp, node, ua = plane({"accounts": [dict(account("m", "6001"), scenario=MENU)],
                          "dial_allow": [r"^sip:[^@]+@example\.com$"]})
    c = ua.call("6001")
    assert c.invite() == 200            # answered by the scenario, not by us
    inc = cp.wait_event("call.incoming", timeout=3)
    assert inc["data"]["driver"] == "node" and inc["data"]["account"] == "m"
    call = inc["call"]
    time.sleep(0.5)
    c.rtp.send_rfc4733("1")
    refer = c.wait_request("REFER", 6)
    assert refer is not None and "sip:one@" in refer.get("Refer-To", "")
    c.hangup()                          # the test client does not transfer

    seen = events_of(cp, call, "call.ended")
    names = [n for n, _ in seen]
    blocks = [d["block"] for n, d in seen if n == "call.block"]
    assert blocks == ["main", "out"], seen
    assert names.index("call.answered") < names.index("call.dtmf") < \
        len(names) - 1 - names[::-1].index("call.block"), names
    assert "call.play_done" not in names        # the scenario's own playbacks
    ended = seen[-1][1]
    assert ended["reason"] == "remote_hangup" and ended["cdr"]["account"] == "m"


def test_the_control_plane_may_only_hang_up_or_mute(plane):
    cp, node, ua = plane({"accounts": [dict(account("m", "6001"), scenario=MENU)]})
    c = ua.call("6001")
    assert c.invite() == 200
    call = cp.wait_event("call.incoming", timeout=3)["call"]
    r = cp.command("call.play", {"files": ["menu.wav"]}, call=call)
    assert r["kind"] == "error" and r["data"]["code"] == "invalid_state", r
    assert cp.command("call.hangup", call=call)["kind"] == "ack"
    assert c.wait_request("BYE", 5) is not None
    ended = cp.wait_event("call.ended", lambda m: m["call"] == call, timeout=5)
    assert ended["data"]["reason"] == "local_hangup"


def test_driver_is_checked(plane):
    cp, node, ua = plane({"accounts": []})
    r = cp.command("node.configure", {"accounts": [dict(account("x", "6002"),
                                                        driver="node")]})
    assert r["kind"] == "error" and \
        "accounts[0].scenario: required with driver node" in r["data"]["message"], r
    r = cp.command("node.configure", {"accounts": [dict(account("x", "6002"),
                                                        driver="robot")]})
    assert r["kind"] == "error" and "accounts[0].driver" in r["data"]["message"], r
    r = cp.command("node.configure", {"accounts": [dict(account("x", "6002"),
                                                        dtmf_methods=["morse"])]})
    assert r["kind"] == "error" and \
        "accounts[0].dtmf_methods[0]" in r["data"]["message"], r


def test_control_plane_drives_with_commands(plane):
    """Without a scenario the control plane drives: ring, answer, play
    (play_done with its tag), tone, transfer."""
    cp, node, ua = plane({"accounts": [account("c", "6003")],
                          "dial_allow": [r"^sip:[^@]+@example\.com$"]})
    cp.auto_answer = False
    c = ua.call("6003")
    out = {}
    t = threading.Thread(target=lambda: out.setdefault("code", c.invite()))
    t.start()                           # the client waits for the answer
    inc = cp.wait_event("call.incoming", timeout=3)
    assert inc["data"]["driver"] == "control_plane"
    call = inc["call"]
    assert cp.command("call.ring", call=call)["kind"] == "ack"
    assert cp.command("call.answer", call=call)["kind"] == "ack"
    t.join(5)
    assert out.get("code") == 200
    time.sleep(0.5)
    assert cp.command("call.play", {"files": ["menu.wav"], "tag": "hello"},
                      call=call)["kind"] == "ack"
    done = cp.wait_event("call.play_done", lambda m: m["call"] == call, timeout=4)
    assert done and done["data"]["tag"] == "hello"
    assert c.rtp.level(time.monotonic() - 1.5) > 1000, "prompt not heard"
    assert cp.command("call.tone", {"tone": "busy"}, call=call)["kind"] == "ack"
    time.sleep(1.2)
    assert c.rtp.level(time.monotonic() - 1.0) > 500, "tone not heard"
    assert cp.command("call.tone_stop", call=call)["kind"] == "ack"
    assert cp.command("call.transfer", {"uri": "sip:two@example.com"},
                      call=call)["kind"] == "ack"
    refer = c.wait_request("REFER", 5)
    assert refer is not None and "sip:two@" in refer.get("Refer-To", "")


def test_dial_allow_limits_scenarios(plane):
    dial = {"format": 1, "start": "main", "blocks": {
        "main": {"type": "dial", "uri": "sip:x@blocked.test", "failed": "out"},
        "out": {"type": "transfer", "uri": "sip:ok@example.com"}}}
    transfer = {"format": 1, "start": "main", "blocks": {
        "main": {"type": "transfer", "uri": "sip:x@blocked.test"}}}
    cp, node, ua = plane({
        "accounts": [dict(account("d", "6004"), scenario=dial),
                     dict(account("t", "6005"), scenario=transfer)],
        "dial_allow": [r"^sip:[^@]+@example\.com$"]})
    c = ua.call("6004")
    assert c.invite() == 200
    refer = c.wait_request("REFER", 5)        # dial refused: its failed target
    assert refer is not None and "sip:ok@" in refer.get("Refer-To", "")
    c.hangup()
    assert node.wait_log("sip:x@blocked.test is not in dial_allow", 3)

    c = ua.call("6005")
    assert c.invite() == 200                  # transfer answers first...
    assert c.wait_request("BYE", 5) is not None   # ...then, refused, hangs up


def test_scenario_file_names_stay_inside(plane):
    """Scenarios from the control plane play relative names only, and no
    name may climb up with "..", even one made of an INVITE header."""
    def msg(files):
        return {"format": 1, "start": "m", "blocks": {
            "m": {"type": "message", "files": files, "next": "w"},
            "w": {"type": "wait", "s": 5, "next": "end"},
            "end": {"type": "hangup"}}}
    cp, node, ua = plane({"accounts": [
        dict(account("a", "6006"), scenario=msg(["/etc/passwd"])),
        dict(account("h", "6007"), scenario=msg(["${header.X-Name}.wav"]))]})
    c = ua.call("6006")
    assert c.invite() == 200
    assert node.wait_log('file "/etc/passwd" refused', 3)
    c.hangup()
    c = ua.call("6007", headers={"X-Name": "../../etc/x"})
    assert c.invite() == 200
    assert node.wait_log('file "../../etc/x.wav" refused', 3)
    c.hangup()


# --- L5: lines through node.configure --------------------------------------

def test_lines_from_the_control_plane(plane):
    hold = {"format": 1, "start": "h", "blocks": {"h": {"type": "hangup"}}}
    trunk = account("t", "K1", country_code="49", lines=[
        {"line": "main", "numbers": ["030 1111111"], "scenario": hold},
        {"line": "sales", "prefixes": ["+49 30 22"], "driver": "control_plane"}])
    cp, node, ua = plane({"accounts": [trunk]})
    cp.auto_answer = False
    # a number of a line run by the node: reported with the line
    c = ua.call("49301111111", rtp=False)
    c.invite()
    inc = cp.wait_event("call.incoming", timeout=3)["data"]
    assert (inc["driver"], inc["account"], inc["line"]) == ("node", "t", "main")
    assert inc["called"] == "+49301111111" and "ext" not in inc
    # a prefix of a line the control plane drives: the rest of the number
    c = ua.call("0302299", rtp=False)
    c.send_invite()
    inc = cp.wait_event("call.incoming", timeout=3)["data"]
    assert (inc["driver"], inc["line"]) == ("control_plane", "sales")
    assert inc["called"] == "+49302299" and inc["ext"] == "99"
    assert inc["caller"]
    # nothing answers the others
    assert ua.call("0309999999", rtp=False).invite() == 404

    # the same number in two accounts is refused as a whole, naming both
    other = account("u", "K2", lines=[{"numbers": ["+49301111111"], "scenario": hold}])
    r = cp.command("node.configure", {"accounts": [trunk, other]})
    assert r["kind"] == "error" and r["data"]["code"] == "bad_request", r
    assert "claimed by account t and by account u" in r["data"]["message"]
