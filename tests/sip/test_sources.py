# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""Where an account takes calls from: allow_from (SPEC S23). The tests, and
the registrar, call from this container; a second node calls from another
address."""
import socket

import pytest

from lib import nodes
from lib.controlplane import account
from lib.sipua import UA
from test_accounts import reg_uri, registrar, registration  # noqa: F401 (fixture)
from test_lines import node_json, sc, taken
from test_process import CONFIG, run, started, workdir

ELSEWHERE = "203.0.113.0/24"


def conf(*accounts):
    # dial_allow: taken() sees the scenario by its transfer
    return {"accounts": list(accounts), "dial_allow": ["^sip:"]}


def configure(cp, *accounts):
    r = cp.command("node.configure", conf(*accounts))
    assert r["kind"] == "ack", r


def acc(**kw):
    return account("a", "3001", scenario=sc("in"), **kw)


def test_addresses_and_networks(plane):
    me = socket.gethostbyname(nodes.TESTER)
    cp, node, ua = plane(conf(acc()))
    assert taken(ua, "3001") == "in"                    # the default: anywhere
    for allow, want in ((["any"], "in"), ([ELSEWHERE], 403),
                        ([ELSEWHERE, me], "in"), ([f"{me}/16"], "in"),
                        (None, "in")):
        configure(cp, acc(allow_from=allow))
        assert taken(ua, "3001") == want, allow
    assert f"came from {me}, which its allow_from" in node.logs()


def test_only_the_registrar(plane, registrar, start_node):  # noqa: F811
    # refused twice at first: until it answers, its address is not known
    reg = registrar(users={"3001": "x"}, fail=[503, 503])
    mine = dict(registrar=reg_uri(reg), password="x")
    cp, node, ua = plane(conf(acc(allow_from=["registrar"], **mine)))
    registration(cp, "a", "failed")
    assert taken(ua, "3001") == 403
    registration(cp, "a", "registered", timeout=15)
    assert taken(ua, "3001") == "in"                    # from its address

    # another node calls from an address of its own
    scenario = {"format": 1, "start": "out", "blocks": {
        "out": {"type": "dial", "uri": f"sip:3001@{node.name}:5060",
                "timeout_s": 5, "failed": "no"},
        "no": {"type": "transfer", "uri": "sip:refused@example.com"}}}
    other = start_node([CONFIG], work=workdir({"node.json": node_json([
        {"account": "o", "user": "out", "domain": "127.0.0.1",
         "scenario": scenario}])}))
    started(other)
    theirs = socket.gethostbyname(other.name)
    ua2 = UA(other.name)
    try:
        assert taken(ua2, "out") == "refused"
        assert f"came from {theirs}, which its allow_from" in node.logs()

        # its address added: taken, without registering again
        seen = len(reg.requests)
        configure(cp, acc(allow_from=["registrar", theirs], **mine))
        c = ua2.call("out", rtp=False)
        assert c.invite() == 200
        assert node.wait_log("number 3001: ", 5)
        c.hangup()
        assert node.logs().count(f"came from {theirs}") == 1
        assert taken(ua, "3001") == "in"
        assert len(reg.requests) == seen
    finally:
        ua2.close()


@pytest.mark.parametrize("allow, message", [
    ("any", "allow_from: must be a list"),
    ([], "allow_from: at least one"),
    (["any", "192.0.2.1"], "allow_from[0]: any goes alone"),
    (["registrar"], "allow_from[0]: the account has no registrar"),
    (["192.0.2.1", "sip.example.com"], "allow_from[1]: any, registrar, an IPv4"),
    (["192.0.2.1"] * 17, "allow_from: at most 16"),
])
def test_bad_allow_from_stops_the_start(start_node, allow, message):
    work = workdir({"node.json": node_json([
        {"account": "a", "user": "1", "domain": "d", "scenario": sc("a"),
         "allow_from": allow}])})
    code, out = run(start_node, [CONFIG], work=work)
    assert code != 0
    assert "accounts[0]." + message in out, out
