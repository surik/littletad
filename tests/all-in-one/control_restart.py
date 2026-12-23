# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""run.sh restarts the control plane while this runs: the calls stay up,
the page has them again afterwards, and one that ended meanwhile is listed.
"""
import time
from datetime import datetime

from aio.test_all_in_one import calls, get, status, wait_for
from lib.sipua import UA


def test_calls_outlive_a_restart_of_the_control_plane():
    ua = UA("speedport", 5060)
    try:
        stays, leaves = ua.call("menu"), ua.call("menu")
        assert stays.invite() == 200 and leaves.invite() == 200
        before = {c["ID"]: c for c in wait_for(lambda: len(calls()) == 2 and calls())}
        print("calls are up", flush=True)       # run.sh waits for this
        assert wait_for(lambda: get("/api/status")[0] != 200, 30), "no restart"
        leaves.hangup()
        assert wait_for(lambda: get("/api/status")[0] == 200, 30)
        now = wait_for(calls, 20)
        assert now and len(now) == 1, now
        old = before[now[0]["ID"]]
        for k in ("Started", "Answered"):   # by the node's clock now
            assert abs(_secs(now[0].pop(k)) - _secs(old.pop(k))) < 2, k
        assert now[0] == old
        ended = wait_for(lambda: [c for c in status()["Recent"] or []
                                  if c["ID"] in before], 5)
        assert ended and ended[0]["ID"] != now[0]["ID"] and ended[0]["From"], ended
        assert stays.rtp.level(time.monotonic() - 1.0) > 300, "the prompt stopped"
        stays.hangup()
        assert wait_for(lambda: not calls())
    finally:
        ua.close()


def _secs(t):
    """Seconds of an RFC 3339 time."""
    return datetime.fromisoformat(t).timestamp()
