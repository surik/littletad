# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""Conferences: calls with the same X-Room header hear each other."""
import time
import uuid


def join(make_call, conf_id):
    c = make_call("conf", headers={"X-Room": conf_id})
    assert c.invite() == 200
    return c


def test_members_hear_each_other_and_nobody_else(make_call):
    room = uuid.uuid4().hex[:8]
    a = join(make_call, room)
    b = join(make_call, room)
    other = join(make_call, uuid.uuid4().hex[:8])
    time.sleep(1.5)

    t0 = time.monotonic()
    time.sleep(1.0)
    assert b.rtp.level(t0) < 200, "noise in a silent conference"

    a.rtp.tone = 1000
    time.sleep(0.5)
    t0 = time.monotonic()
    time.sleep(1.0)
    assert b.rtp.level(t0) > 1000, "B does not hear A"
    assert a.rtp.level(t0) < 200, "A hears itself"
    assert other.rtp.level(t0) < 200, "another conference hears A"

    a.rtp.tone = None
    b.rtp.tone = 600
    time.sleep(0.5)
    t0 = time.monotonic()
    time.sleep(1.0)
    assert a.rtp.level(t0) > 1000, "A does not hear B"


def join_by_pin(make_call, pin):
    c = make_call("pinconf")
    assert c.invite() == 200
    time.sleep(0.8)
    t0 = time.monotonic()
    time.sleep(0.5)
    assert c.rtp.level(t0) > 1000, "no PIN prompt"
    c.rtp.send_rfc4733(pin)
    time.sleep(1.5)          # 4 digits + inter-digit timeout
    return c


def test_conference_by_pin(make_call):
    a = join_by_pin(make_call, "1234")
    b = join_by_pin(make_call, "1234")
    other = join_by_pin(make_call, "5678")
    time.sleep(0.5)

    t0 = time.monotonic()
    time.sleep(1.0)
    assert a.rtp.level(t0) < 200, "prompt still playing after the PIN"

    a.rtp.tone = 1000
    time.sleep(0.5)
    t0 = time.monotonic()
    time.sleep(1.0)
    assert b.rtp.level(t0) > 1000, "B (same PIN) does not hear A"
    assert other.rtp.level(t0) < 200, "another PIN hears A"
