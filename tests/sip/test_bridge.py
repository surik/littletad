# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""Second leg: the scenario calls out (dial), the server bridges both legs."""
import os
import queue
import time

import pytest

from lib.sipua import UA

SERVER = os.environ.get("TAD_HOST", "tad-node")
B_PORT = 5099                    # bridge.json calls sip:...@tester:5099


@pytest.fixture
def b_side():
    agent = UA(SERVER, local_port=B_PORT)
    agent.answer["busy"] = 486
    yield agent
    agent.close()


def level(call, seconds=1.0):
    t0 = time.monotonic()
    time.sleep(seconds)
    return call.rtp.level(t0)


def test_bridge(make_call, b_side):
    a = make_call("bridge")
    assert a.invite() == 200
    b = b_side.incoming.get(timeout=5)
    invite = b_side.invites.get_nowait()
    assert "tester@" in invite.get("From"), "B leg should show the caller"

    assert level(b, 0.8) > 1000, "bmain: bplay not heard on the B leg"
    time.sleep(0.5)

    a.rtp.tone = 1000
    time.sleep(0.3)
    assert level(b) > 1000, "B does not hear A"
    a.rtp.tone = None
    b.rtp.tone = 600
    time.sleep(0.3)
    assert level(a) > 1000, "A does not hear B"

    # B hangs up: the call ends
    b.hangup()
    assert a.wait_request("BYE", timeout=3) is not None


def test_bridge_answer_with_several_codecs(make_call, b_side):
    """Home routers answer with every codec they have, and end a call that
    is changed right after the answer: it must stay as it is."""
    b_side.answer_codecs = "9 G722/8000, 0 PCMU/8000"  # after PCMA
    a = make_call("bridge")
    assert a.invite() == 200
    b = b_side.incoming.get(timeout=5)
    assert level(b, 1.5) > 1000, "bplay not heard on the B leg"
    got = [r.first for r in list(b.requests.queue)]
    assert not got, "the answer was not left alone"
    a.rtp.tone = 1000
    time.sleep(0.3)
    assert level(b) > 1000, "B does not hear A"


def test_bridge_caller_hangs_up(make_call, b_side):
    a = make_call("bridge")
    assert a.invite() == 200
    b = b_side.incoming.get(timeout=5)
    time.sleep(0.5)
    a.hangup()
    assert b.wait_request("BYE", timeout=3) is not None


def test_bridge_busy_runs_second_command(make_call, b_side):
    a = make_call("bridgebusy")
    assert a.invite() == 200
    b_side.invites.get(timeout=5)
    with pytest.raises(queue.Empty):
        b_side.incoming.get(timeout=1)
    time.sleep(0.5)
    assert level(a) > 1000, "busy: playloop not heard"
    assert not a.closed
