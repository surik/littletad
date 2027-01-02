# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""The process: options, signals, settings from the environment, RTP
ports (SPEC P2-P5, P7, P8, M9). Each test starts its own node."""
import os
import re
import time
import uuid

import pytest

from lib import nodes
from lib.sipua import UA

CONFIG = "--config=/etc/littletad/node.json"


def started(node, timeout=15):
    assert node.wait_log(" ready: ", timeout), node.logs()[-3000:]


def run(start_node, args, env=None, work=None, timeout=30):
    """Run a node with no network to its end: (exit status, output)."""
    node = start_node(args, env=env, network=False, work=work)
    return node.wait(timeout), node.logs()


def workdir(files):
    """A directory of its own under the shared work dir, with files;
    returns its host path (to mount in a node)."""
    name = "case-" + uuid.uuid4().hex[:8]
    path = f"{nodes.WORK}/{name}"
    os.makedirs(path)
    for fname, text in files.items():
        with open(f"{path}/{fname}", "w") as fh:
            fh.write(text)
    return f"{os.environ['TAD_WORK_HOST']}/{name}"


# --- P3: options ------------------------------------------------------------

def test_version(start_node):
    code, out = run(start_node, ["--version"])
    assert code == 0
    assert re.search(r"tad-node \S+ \(pjproject \d+\.\d+", out), out


def test_help(start_node):
    code, out = run(start_node, ["--help"])
    assert code == 0
    assert "--config=FILE" in out and "--check" in out


@pytest.mark.parametrize("arg", ["--bogus", "--config"])
def test_bad_option(start_node, arg):
    code, out = run(start_node, [arg])
    assert code != 0
    assert "tad-node:" in out


def test_no_config_and_no_control_plane(start_node):
    # P5: nothing to answer for (an empty command would be the image's CMD)
    code, out = run(start_node, ["--foreground"])
    assert code != 0
    assert "TAD_CONTROL_URL" in out


# --- P4: --check, P7: --analyze -------------------------------------------

def test_check_valid(start_node):
    code, out = run(start_node, ["--check", CONFIG])
    assert code == 0, out
    assert "configuration OK" in out


ACC = '{"account": "x", "user": "x", "domain": "127.0.0.1", "scenario": "x.json"}'
GOOD = ('{"format": 1, "start": "main", "blocks": {"main": '
        '{"type": "message", "files": ["menu.wav"], "loop": true}}}')


def conf(node="{}", acc=ACC, extra=""):
    return f'{{"node": {node}, "accounts": [{acc}]{extra}}}'


@pytest.mark.parametrize("config,scenario,expect", [
    (conf('{"transport": "sctp"}'), GOOD, "node.transport"),
    (conf('{"vad": "maybe"}'), GOOD, "node.vad"),
    (conf('{"max_calls": "many"}'), GOOD, "node.max_calls"),
    (conf('{"colour": 1}'), GOOD, "node.colour: unknown field"),
    ('{"general": {}}', GOOD, "general: unknown field"),
    (conf(acc='{"account": "x", "domain": "h"}'), GOOD, "accounts[0].user: required"),
    (conf(acc=ACC.replace("}", ', "driver": "bot"}')), GOOD, "driver"),
    (conf(acc=ACC.replace('"x.json"', '3')), GOOD, "accounts[0].scenario"),
    (conf(extra=', "codecs": ["opus/48000"]'), GOOD, "codecs[0]"),
    ('{"accounts": [', GOOD, "not valid JSON"),
    ('<config><accounts/></config>', GOOD, "not valid JSON"),
    (conf(), GOOD.replace('"files": ["menu.wav"]', '"files": []'),
     "blocks.main.files"),
    (conf(), GOOD.replace('"start": "main"', '"start": "other"'),
     'start: no block "other"'),
    (conf(acc=ACC + ", " + ACC), GOOD, "already used"),
])
def test_check_invalid(start_node, config, scenario, expect):
    work = workdir({"node.json": config, "x.json": scenario})
    code, out = run(start_node, ["--check", CONFIG], work=work)
    assert code != 0, out
    assert expect in out, out


def test_invalid_config_stops_the_start(start_node):
    work = workdir({"node.json": '{"node": {"port": 0}}'})
    code, out = run(start_node, [CONFIG], work=work)
    assert code != 0
    assert "node.port" in out


def test_public_address_left_as_in_the_example(start_node):
    code, out = run(start_node, ["--check", CONFIG], env={"TAD_PUBLIC_ADDR": "YOUR_ADDRESS"})
    assert code != 0
    assert "TAD_PUBLIC_ADDR" in out and "192.168.2.20" in out, out


def test_analyze(start_node):
    code, out = run(start_node, ["--analyze=/etc/littletad/menu.json"])
    assert code == 0, out
    blocks = re.search(r"blocks: (.*)", out).group(1).split()
    assert "main" in blocks and "b0" in blocks and "bad" in blocks
    assert "start: main" in out


def test_analyze_bad_scenario(start_node):
    work = workdir({"x.json": GOOD.replace('"type": "message"', '"type": "song"')})
    code, out = run(start_node, ["--analyze=/etc/littletad/x.json"], work=work)
    assert code != 0
    assert "x.json: blocks.main.type" in out, out


# --- P2: signals -----------------------------------------------------------

@pytest.mark.parametrize("sig", ["SIGTERM", "SIGINT"])
def test_signal_ends_calls_and_exits(start_node, sig):
    node = start_node([CONFIG])
    started(node)
    ua = UA(node.name)
    try:
        c = ua.call("hold")
        assert c.invite() == 200
        time.sleep(0.5)
        t0 = time.monotonic()
        node.signal(sig)
        assert c.wait_request("BYE", timeout=5) is not None, "no BYE"
        assert node.wait(timeout=10) == 0
        assert time.monotonic() - t0 < 5
    finally:
        ua.close()


# --- P8: environment, M9: RTP ports and public address ---------------------

def test_environment_overrides_and_rtp_ports(start_node):
    node = start_node([CONFIG], env={
        "TAD_SIP_PORT": "5070",
        "TAD_RTP_PORTS": "30000-30011",
        "TAD_PUBLIC_ADDR": "203.0.113.7",
        "TAD_MAX_CALLS": "2",
        "TAD_LOG_LEVEL": "4",
    })
    started(node)
    ua = UA(node.name, server_port=5070)
    calls = []
    try:
        assert ua.options().code == 200
        for _ in range(2):
            c = ua.call("hold")
            calls.append(c)
            assert c.invite() == 200
            sdp = c.final.body
            assert re.search(r"^c=IN IP4 203\.0\.113\.7\s*$", sdp, re.M), sdp
            port = int(re.search(r"^m=audio (\d+)", sdp, re.M).group(1))
            assert 30000 <= port <= 30010 and port % 2 == 0, port
            rtcp = re.search(r"^a=rtcp:(\d+)", sdp, re.M)
            if rtcp:
                assert int(rtcp.group(1)) <= 30011
            assert "203.0.113.7:5070" in c.final.get("Contact")
        # TAD_MAX_CALLS=2 (the file says more)
        extra = ua.call("hold", rtp=False)
        calls.append(extra)
        assert extra.invite() == 486
    finally:
        for c in calls:
            c.hangup()
        ua.close()


@pytest.mark.parametrize("name,value", [
    ("TAD_SIP_PORT", "abc"),
    ("TAD_SIP_PORT", "70000"),
    ("TAD_SIP_TRANSPORT", "sctp"),
    ("TAD_RTP_PORTS", "4001-4100"),     # odd start
    ("TAD_RTP_PORTS", "4000-4003"),     # too few for the calls
    ("TAD_MAX_CALLS", "0"),
    ("TAD_LOG_LEVEL", "9"),
    ("TAD_CONTROL_URL", "http://control"),
    ("TAD_CONTROL_URL", "https://control/v1/node"),
    ("TAD_CONTROL_CA", "/nowhere/ca.pem"),
    ("TAD_NODE_TOKEN", "abc\r\nX-Evil: 1"),
])
def test_invalid_environment_stops_the_start(start_node, name, value):
    code, out = run(start_node, [CONFIG], env={name: value})
    assert code != 0
    assert name in out, out
