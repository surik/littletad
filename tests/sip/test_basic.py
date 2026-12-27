# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""Signalling basics: OPTIONS, account matching, answer and hangup by the node scenario."""
import time


def test_options(ua):
    r = ua.options()
    assert r.code == 200
    assert "tad-node" in (r.get("Server") or r.get("User-Agent") or "")


def test_answers_go_to_where_the_request_came_from(ua, make_call):
    # a router that sends no rport, behind a NAT: its Via names a port where
    # nobody listens
    ua.via = f"{ua.ip}:9"
    assert ua.options().code == 200
    c = make_call("hold")
    assert c.invite() == 200
    time.sleep(1)
    assert c.rtp.packets() > 20, "no RTP from the server"


def test_unknown_user_is_rejected(make_call):
    c = make_call("nobody", rtp=False)
    assert c.invite() == 404


def test_ringback_answer_and_scripted_hangup(make_call):
    c = make_call("basic")
    assert c.invite() == 200
    assert 180 in c.provisional
    assert "PCMA/8000" in c.final.body
    t0 = time.monotonic()
    bye = c.wait_request("BYE", timeout=6)
    assert bye is not None, "server did not hang up"
    assert 1.5 < time.monotonic() - t0 < 4


def test_prompt_is_played(make_call):
    c = make_call("hold")
    assert c.invite() == 200
    time.sleep(1.5)
    assert c.rtp.packets() > 30, "no RTP from the server"
    assert c.rtp.level(time.monotonic() - 1) > 1000, "prompt is not audible"


def test_cancel_before_answer(make_call):
    # "basic" rings for a second before it answers: cancel while it rings
    c = make_call("basic")
    c.send_invite()
    assert c.wait_provisional(180), "no 180 Ringing"
    assert c.cancel() == 200
    assert c.wait_final() == 487
    # the call is gone: the slot is free and the number still answers
    again = make_call("basic")
    assert again.invite() == 200
