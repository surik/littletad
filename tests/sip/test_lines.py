# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""Lines of an account: which number a call is for (SPEC R1-R8). Each test
starts a node with its own file; every line transfers the caller to a URI of
its own, so the test sees which line answered."""
import json

import pytest

from lib.sipua import UA
from test_process import CONFIG, run, started, workdir


def sc(name):
    return {"format": 1, "start": "go", "blocks": {
        "go": {"type": "transfer", "uri": f"sip:{name}@example.com"}}}


def node_json(accounts):
    return json.dumps({
        "node": {"log_level": 4, "port": 5060, "transport": "udp",
                 "rtp_ports": "30000-30099", "rtcp_timeout_s": 30},
        "codecs": ["PCMU/8000", "PCMA/8000"],
        "accounts": accounts})


TRUNK = {"account": "trunk", "user": "K1", "domain": "127.0.0.1",
         "country_code": "49",
         "lines": [
             {"line": "main", "numbers": ["+49 30 1111111"], "scenario": sc("main")},
             {"line": "sales", "prefixes": ["030 22"], "scenario": sc("sales")},
             {"line": "rest", "any": True, "scenario": sc("rest")}]}
PLAIN = {"account": "plain", "user": "menu", "domain": "127.0.0.1",
         "scenario": sc("plain")}


def taken(ua, user):
    """The name of the scenario a call to user ends up in, or the status."""
    c = ua.call(user, rtp=False)
    code = c.invite()
    if code != 200:
        return code
    refer = c.wait_request("REFER", 5)
    c.hangup()
    assert refer is not None, "no REFER"
    return refer.get("Refer-To", "").split("sip:", 1)[1].split("@", 1)[0]


def test_numbers_prefixes_and_catch_all(start_node):
    node = start_node([CONFIG], work=workdir({"node.json": node_json([TRUNK, PLAIN])}))
    started(node)
    ua = UA(node.name)
    try:
        # R2: one number, written the ways a provider writes it
        for form in ("+49301111111", "49301111111", "0301111111", "0049301111111"):
            assert taken(ua, form) == "main", form
        # R3: a prefix, and what follows it
        assert taken(ua, "03022345") == "sales"
        assert taken(ua, "+493022999") == "sales"
        # R4: a number, a prefix, then the catch-all
        assert taken(ua, "0301111112") == "rest"
        assert taken(ua, "+4989123456") == "rest"
        # the login the provider sends in Username mode: not a number
        assert taken(ua, "K1") == "rest"
        # R5: an account without lines is one line for its user; it is
        # stronger than a catch-all
        assert taken(ua, "menu") == "plain"
        assert taken(ua, "MENU") == "plain"
    finally:
        ua.close()
    log = node.logs()
    assert "line main, number +49301111111" in log
    assert "line sales, number +493022345" in log


def test_without_a_country_code_numbers_are_compared_as_written(start_node):
    acc = dict(TRUNK)
    acc.pop("country_code")
    acc["lines"] = [{"line": "main", "numbers": ["+49301111111"], "scenario": sc("main")},
                    {"line": "local", "numbers": ["0301111111"], "scenario": sc("local")}]
    node = start_node([CONFIG], work=workdir({"node.json": node_json([acc])}))
    started(node)
    ua = UA(node.name)
    try:
        assert taken(ua, "+49301111111") == "main"
        assert taken(ua, "0301111111") == "local"
        assert taken(ua, "49301111111") == 404      # no cc: not guessed
    finally:
        ua.close()


def test_the_other_account_answers_its_own_number(start_node):
    other = {"account": "other", "user": "K2", "domain": "127.0.0.1",
             "country_code": "49",
             "lines": [{"line": "x", "numbers": ["0304444444"], "scenario": sc("other")}]}
    node = start_node([CONFIG], work=workdir({"node.json": node_json([TRUNK, other])}))
    started(node)
    ua = UA(node.name)
    try:
        assert taken(ua, "+49304444444") == "other"
        assert taken(ua, "+49301111111") == "main"
    finally:
        ua.close()


@pytest.mark.parametrize("accounts, message", [
    # a number claimed by two accounts, however it is written
    ([TRUNK, {"account": "b", "user": "K9", "domain": "d", "country_code": "49",
              "lines": [{"numbers": ["0049 30 1111111"], "scenario": sc("b")}]}],
     "\" is claimed by account trunk and by account b"),
    ([TRUNK, {"account": "b", "user": "K9", "domain": "d",
              "lines": [{"any": True, "scenario": sc("b")}]}],
     "catch-all is claimed by account trunk and by account b"),
    ([dict(TRUNK, scenario=sc("x"))], "accounts[0].scenario: not with lines"),
    ([dict(TRUNK, lines=[{"numbers": []}])], "accounts[0].lines[0]: numbers, prefixes or any"),
    ([dict(TRUNK, lines=[{"numbers": ["1"], "line": "a"}, {"numbers": ["2"], "line": "a"}])],
     "accounts[0].lines[1].line"),
    ([dict(TRUNK, country_code="x")], "accounts[0].country_code"),
    ([dict(TRUNK, lines=[{"numbers": ["1"], "scenario": 5}])], "accounts[0].lines[0].scenario"),
])
def test_bad_lines_stop_the_start(start_node, accounts, message):
    work = workdir({"node.json": node_json(accounts)})
    code, out = run(start_node, [CONFIG], work=work)
    assert code != 0
    assert message in out, out
