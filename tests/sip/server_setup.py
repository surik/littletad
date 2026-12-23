# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""What the server under test is set up to do, independent of its formats.

The SIP tests call numbers (user parts) and check behaviour. This module
says which behaviour each number has; render() turns that into the files
the server reads (node.json and a scenario per number, docs/scenario.md).
When the configuration or scenario format changes, only the renderer
changes, not the tests.

In remote mode the accounts come from the control plane (apps/tad-control/,
docs/protocol.md), which reads accounts.json and sends each number with
its scenario; the node runs the calls and reports them (see render()).

    python gen_server.py OUT_DIR [local|remote|remote-down]
"""

import json
from dataclasses import dataclass, field

TESTER = "tester"        # network alias of the test container
TESTER_PORT = 5099       # where the test client takes calls for B legs
PROMPT = "menu.wav"      # 1 s of 440 Hz, made by gen_sounds.py

# Server-wide limits the tests depend on (test_limits, test_conference).
MAX_CALLS = 6
RTCP_TIMEOUT_S = 4
MAX_IN_ROOM = 4
RECORDINGS_DIR = "/tmp/recordings/"
CODECS = ["PCMA", "PCMU"]          # in order of preference

ALL_DTMF = ["rfc4733", "info", "inband"]


# --- behaviours ------------------------------------------------------------

@dataclass
class AnswerAfterRingback:
    """180 with a ringback, answer after ringback_s, hang up hangup_s later."""
    ringback_s: int = 1
    hangup_s: int = 2


@dataclass
class Hold:
    """Answer and play the prompt in a loop forever."""


@dataclass
class Menu:
    """Answer, loop the prompt; digits pick a branch, each branch REFERs to
    a URI so the test can tell which one was taken.

    branches: digit mask -> transfer URI. In a mask, ? is any one digit
    and % is any digits up to the end of input. invalid: where any other
    input goes."""
    branches: dict
    invalid: str


@dataclass
class ConferenceByHeader:
    """Answer and join the room named by the INVITE's X-Room header."""


@dataclass
class ConferenceByPin:
    """Answer, loop the prompt, collect pin_digits digits and join the room
    named after them; any other input starts over."""
    pin_digits: int = 4


@dataclass
class Bridge:
    """Call uri as a second leg and bridge it; play the prompt to the
    second leg once it answers. If the second leg fails, loop the prompt
    to the caller instead (when on_fail_loop_prompt)."""
    uri: str
    play_to_b: bool = True
    on_fail_loop_prompt: bool = False


@dataclass
class Number:
    user: str
    behaviour: object
    dtmf: list = field(default_factory=lambda: ["rfc4733"])


NUMBERS = [
    Number("basic", AnswerAfterRingback(ringback_s=1, hangup_s=2)),
    Number("menu", Menu(branches={"1": "sip:one@example.com",
                                  "2??": "sip:two@example.com",
                                  "9%": "sip:nine@example.com"},
                        invalid="sip:bad@example.com"),
           dtmf=ALL_DTMF),
    Number("rfconly", Menu(branches={"1": "sip:one@example.com",
                                     "2??": "sip:two@example.com",
                                     "9%": "sip:nine@example.com"},
                           invalid="sip:bad@example.com")),
    Number("hold", Hold()),
    Number("conf", ConferenceByHeader()),
    Number("pinconf", ConferenceByPin(pin_digits=4), dtmf=ALL_DTMF),
    Number("bridge", Bridge(uri=f"sip:b@{TESTER}:{TESTER_PORT}")),
    Number("bridgebusy", Bridge(uri=f"sip:busy@{TESTER}:{TESTER_PORT}",
                                play_to_b=False, on_fail_loop_prompt=True)),
]


# --- renderer: the node's scenarios (docs/scenario.md) ----------------------

_CODEC_NAME = {"PCMA": "PCMA/8000", "PCMU": "PCMU/8000", "G722": "G722/16000"}


def _doc(start, blocks):
    return {"format": 1, "start": start, "blocks": blocks}


def _node_scenario(b):
    """The scenario document for a behaviour. Block ids are kept short and
    stable: test_process checks --analyze on the menu."""
    prompt = {"files": [PROMPT], "loop": True}
    if isinstance(b, AnswerAfterRingback):
        return _doc("ring", {
            "ring": {"type": "answer", "ring_s": b.ringback_s, "next": "talk"},
            "talk": {"type": "wait", "s": b.hangup_s, "next": "end"},
            "end": {"type": "hangup"}})
    if isinstance(b, Hold):
        return _doc("main", {"main": {"type": "message", "files": [PROMPT],
                                      "loop": True}})
    if isinstance(b, Menu):
        # each branch REFERs to its URI so the test can tell which was taken
        blocks = {"main": {
            "type": "menu", "prompt": prompt,
            "options": [{"keys": m, "next": f"b{i}"}
                        for i, m in enumerate(b.branches)],
            "invalid": {"next": "bad"}}}
        for i, uri in enumerate(b.branches.values()):
            blocks[f"b{i}"] = {"type": "transfer", "uri": uri}
        blocks["bad"] = {"type": "transfer", "uri": b.invalid}
        return _doc("main", blocks)
    if isinstance(b, ConferenceByHeader):
        return _doc("main", {"main": {"type": "room",
                                      "room": "${header.X-Room}"}})
    if isinstance(b, ConferenceByPin):
        return _doc("main", {
            "main": {"type": "input", "prompt": prompt,
                     "digits": b.pin_digits, "save_as": "pin", "next": "room"},
            "room": {"type": "room", "room": "room-${pin}"}})
    if isinstance(b, Bridge):
        dial = {"type": "dial", "uri": b.uri}
        blocks = {"main": dial}
        if b.play_to_b:
            dial["play_to_callee"] = [PROMPT]
        if b.on_fail_loop_prompt:
            dial["failed"] = "failed"
            blocks["failed"] = {"type": "message", "files": [PROMPT],
                                "loop": True}
        return _doc("main", blocks)
    raise TypeError(f"no scenario for {type(b).__name__}")


# --- renderer: accounts.json for the control plane ---------------------------

DIAL_ALLOW = [rf"^sip:[^@]+@{TESTER}(:[0-9]+)?$", r"^sip:[^@]+@example\.com$"]


def render(mode="local"):
    """Return {file name: content}: node.json, the node's scenarios
    (<number>.json), and accounts.json for the control plane.

    mode "local": the numbers are accounts of node.json, run by the node.
    "remote": node.json has no accounts; the control plane sends them,
    each with its scenario, and follows the calls the node runs.
    "remote-down": the numbers are node.json accounts driven by a control
    plane ("driver": "control_plane") that is not there: their scenarios
    are the fallback."""
    files = {}
    accounts, remote_accounts = [], []
    for n in NUMBERS:
        scenario = f"{n.user}.json"
        doc = _node_scenario(n.behaviour)
        files[scenario] = json.dumps(doc, indent=2) + "\n"
        account = {"account": n.user, "user": n.user, "domain": "127.0.0.1",
                   "dtmf_methods": n.dtmf, "scenario": scenario}
        remote_accounts.append(dict(account))
        if mode == "remote-down":
            account["driver"] = "control_plane"
        accounts.append(account)
    files["accounts.json"] = json.dumps({
        "dial_allow": DIAL_ALLOW,
        "nodes": {"test-node": {"accounts": remote_accounts}},
    }, indent=2) + "\n"
    if mode == "remote":
        accounts = []
    files["node.json"] = json.dumps({
        "node": {"log_level": 5, "max_calls": MAX_CALLS, "threads": 1,
                 "bind": "0.0.0.0", "port": 5060, "transport": "udp",
                 "vad": False, "recordings_dir": RECORDINGS_DIR,
                 "max_room_members": MAX_IN_ROOM,
                 "rtcp_timeout_s": RTCP_TIMEOUT_S},
        "codecs": [_CODEC_NAME[c] for c in CODECS],
        "accounts": accounts,
    }, indent=2) + "\n"
    return files
