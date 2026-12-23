# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""Resource limits and dead-call detection."""
import time

from server_setup import MAX_CALLS, RTCP_TIMEOUT_S as RTCP_TIMEOUT


def test_max_calls(make_call):
    calls = [make_call("hold") for _ in range(MAX_CALLS)]
    for c in calls:
        assert c.invite() == 200
    extra = make_call("hold", rtp=False)
    code = extra.invite()
    assert 400 <= code < 600, f"call over the limit got {code}"

    calls[0].hangup()
    time.sleep(0.5)
    again = make_call("hold")
    assert again.invite() == 200, "slot not released after hangup"


def test_call_without_media_is_dropped(make_call):
    c = make_call("hold")
    c.rtp.sending = False
    assert c.invite() == 200
    t0 = time.monotonic()
    bye = c.wait_request("BYE", timeout=RTCP_TIMEOUT * 2 + 4)
    assert bye is not None, "call without RTP/RTCP was not dropped"
    assert time.monotonic() - t0 >= RTCP_TIMEOUT - 1


def test_call_with_media_is_kept(make_call):
    c = make_call("hold")
    assert c.invite() == 200
    assert c.wait_request("BYE", timeout=RTCP_TIMEOUT * 2 + 2) is None
