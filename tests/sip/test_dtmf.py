# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""DTMF delivered three ways drives the IVR "digit" command.

menu.json transfers (REFER) to a different URI per branch, so the branch the
server took is visible in Refer-To.
"""
import time

import pytest

from lib.controlplane import account

# stays in one block and plays nothing, whatever is pressed
LISTEN = {"format": 1, "start": "r", "blocks": {
    "r": {"type": "room", "room": "dtmf"}}}


def press(call, method, digits):
    if method == "rfc":
        call.rtp.send_rfc4733(digits)
    elif method == "inband":
        call.rtp.send_inband(digits)
    elif method == "info":
        call.send_info_dtmf(digits)
    else:
        raise ValueError(method)


def branch_taken(call, timeout=6):
    refer = call.wait_request("REFER", timeout)
    if refer is None:
        return None
    refer_to = refer.get("Refer-To", "")
    return refer_to.split("sip:", 1)[1].split("@", 1)[0]


def answered(make_call, user="menu"):
    c = make_call(user)
    assert c.invite() == 200
    time.sleep(0.5)          # let media start
    return c


@pytest.mark.parametrize("method", ["rfc", "info", "inband"])
@pytest.mark.parametrize("digits,branch", [("1", "one"), ("234", "two")])
def test_digit_methods(make_call, method, digits, branch):
    c = answered(make_call)
    press(c, method, digits)
    assert branch_taken(c) == branch


@pytest.mark.parametrize("digits,branch", [
    ("9", "nine"),        # 9% : % matches nothing...
    ("9123", "nine"),     # ...or the rest
    ("5", "bad"),         # no mask matches -> incorrect
    ("23", "bad"),        # 2?? needs exactly two more digits
    ("2345", "bad"),
])
def test_digit_masks(make_call, digits, branch):
    c = answered(make_call)
    press(c, "rfc", digits)
    assert branch_taken(c) == branch


def test_dtmf_mode_filters_methods(make_call):
    # account rfconly: dtmf_methods=[rfc4733], SIP INFO and in-band are ignored
    c = answered(make_call, "rfconly")
    press(c, "info", "1")
    press(c, "inband", "1")
    assert branch_taken(c, timeout=4) is None
    press(c, "rfc", "1")
    assert branch_taken(c) == "one"


def test_keypress_stops_prompt(make_call):
    c = answered(make_call)
    time.sleep(0.6)                     # the pause after the answer
    assert c.rtp.level(time.monotonic() - 0.4) > 1000, "prompt not playing"
    # "2" may still become "2??": the server waits for more digits, silently
    press(c, "rfc", "2")
    while not c.rtp.idle():
        time.sleep(0.05)
    time.sleep(0.4)
    t0 = time.monotonic()
    time.sleep(1.0)
    assert c.rtp.level(t0) < 200, "prompt still playing after a key press"


@pytest.mark.parametrize("press_as,method", [
    ("rfc", "rfc4733"), ("info", "info"), ("inband", "inband")])
def test_the_control_plane_is_told_the_method(plane, press_as, method):
    cp, node, ua = plane({
        "accounts": [dict(account("m", "6001"), scenario=LISTEN)],
        "dtmf_methods": ["rfc4733", "info", "inband"]})
    c = ua.call("6001")
    assert c.invite() == 200
    time.sleep(0.5)
    press(c, press_as, "7")
    ev = cp.wait_event("call.dtmf", timeout=3)
    assert ev is not None, "no call.dtmf"
    assert (ev["data"]["digit"], ev["data"]["method"]) == ("7", method)
    # once per key, not once per method that could have heard it
    assert cp.wait_event("call.dtmf", timeout=0.7) is None
