# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""The compose stack (deploy/all-in-one): the nodes start with only their
basic configuration, the control plane sends each its demo accounts, the
nodes answer the menu and the PIN conference, the status page shows the
calls, behind Caddy with a password. Run by tests/all-in-one/run.sh on the
stack's network: the web server's host name is in TAD_HOST, the page's
password in WEB_PASSWORD (user admin).
"""
import base64
import email
import io
import json
import os
import time
import urllib.error
import urllib.request
import zipfile

import pytest

from lib.sipua import UA

HOST = os.environ.get("TAD_HOST", "caddy")
NODES = {"speedport": 5060, "second": 5062}   # node id -> its SIP port
AUTH = "Basic " + base64.b64encode(
    ("admin:" + os.environ.get("WEB_PASSWORD", "")).encode()).decode()


def get(path, auth=AUTH, method="GET", headers=None):
    """(status, body) of a request to the web page."""
    req = urllib.request.Request(f"http://{HOST}:8080{path}", method=method,
                                 headers=dict(headers or {}))
    if auth:
        req.add_header("Authorization", auth)
    try:
        with urllib.request.urlopen(req, timeout=3) as r:
            return r.status, r.read()
    except urllib.error.HTTPError as e:
        return e.code, e.read()
    except OSError:    # URLError, timeout
        return 0, b""  # not listening yet, or the control plane is away


def status():
    code, body = get("/api/status")
    assert code == 200, code
    return json.loads(body)


def test_web_page_needs_the_password():
    wait_for(lambda: get("/healthz", auth=None)[0] == 200, 10)
    assert get("/", auth=None)[0] == 401
    assert get("/api/status", auth="Basic " + base64.b64encode(b"admin:wrong").decode())[0] == 401
    code, body = get("/")
    assert code == 200 and b"LittleTAD" in body
    # the node's channel is not reachable from outside, even with the password
    assert get("/v1/node")[0] == 404
    # a button pressed from another site is refused
    assert get("/api/drain?node=speedport", method="POST",
               headers={"Origin": "https://evil.example"})[0] == 403


def calls():
    return [c for n in status()["Nodes"] or [] for c in n["Calls"] or []]


def wait_for(pred, timeout=5):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        v = pred()
        if v:
            return v
        time.sleep(0.2)
    return None


def test_nodes_are_configured():
    def both():
        nodes = status()["Nodes"] or []
        return len(nodes) == len(NODES) and all(n["Accounts"] for n in nodes) and nodes
    nodes = wait_for(both, 15)
    assert nodes, status()["Nodes"]
    assert {n["ID"] for n in nodes} == set(NODES)
    for n in nodes:
        assert {a["ID"] for a in n["Accounts"]} == {"menu", "conf", "meeting", "support", "office", "voicemail"}


@pytest.mark.parametrize("node", NODES)
def test_menu_plays_and_follows_keys(node):
    ua = UA(node, NODES[node])
    try:
        c = ua.call("menu")
        assert c.invite() == 200
        time.sleep(1.5)
        assert c.rtp.level(time.monotonic() - 1.0) > 300, "menu prompt not heard"
        assert wait_for(lambda: any(x["Now"] == "main (menu)" for x in calls()))
        c.rtp.send_rfc4733("3")
        assert wait_for(lambda: any(x["Now"] in ("open (message)", "closed (message)")
                                    for x in calls())), calls()
        assert wait_for(lambda: any(x["Now"] == "main (menu)" for x in calls()), 15)
        c.rtp.send_rfc4733("1")         # no dial_allow: no operator, leave a message
        assert wait_for(lambda: any(x["Now"] == "message (record)" for x in calls())), calls()
        c.hangup()
        assert wait_for(lambda: not calls())
        c = ua.call("menu")
        assert c.invite() == 200
        time.sleep(1)
        c.rtp.send_rfc4733("4")
        assert wait_for(lambda: any(x["Now"] == "message (record)" for x in calls())), calls()
        c.hangup()
        assert wait_for(lambda: not calls())
    finally:
        ua.close()


def test_office_answers_by_the_hours():
    """Whatever the time is: open, closed or a holiday, the caller ends at a
    message (there is no operator)."""
    ua = UA("second", NODES["second"])
    try:
        c = ua.call("office")
        assert c.invite() == 200
        assert wait_for(lambda: any(x["Now"].endswith("(record)") for x in calls()), 12), calls()
        time.sleep(0.5)
        assert c.rtp.level(time.monotonic() - 0.4) > 300, "greeting not heard"
        c.hangup()
        assert wait_for(lambda: not calls())
    finally:
        ua.close()


@pytest.mark.parametrize("node", NODES)
def test_answering_machine(node):
    """A message left on a node is on the page: played, then deleted."""
    ua = UA(node, NODES[node])
    try:
        c = ua.call("voicemail")
        assert c.invite() == 200
        time.sleep(1)
        c.rtp.send_rfc4733("1")         # skips the greeting
        time.sleep(1)
        c.rtp.tone = 600
        time.sleep(2)
        c.hangup()
        m = wait_for(lambda: [m for m in status()["Messages"] or [] if m["node"] == node])
        assert m, status()["Messages"]
        assert status()["MessagesDays"] == 30
        m = m[0]
        assert m["mailbox"] == "main" and not m["heard"] and m["duration_ms"] > 1500, m
        q = f"node={node}&mailbox=main&id={m['id']}"
        assert get(f"/api/message/audio?{q}", auth=None)[0] == 401
        code, wav = get(f"/api/message/audio?{q}")
        assert code == 200 and wav[:4] == b"RIFF" and len(wav) == m["bytes"]
        assert get("/api/messages/export", auth=None)[0] == 401
        code, data = get("/api/messages/export")
        assert code == 200
        with zipfile.ZipFile(io.BytesIO(data)) as z:
            [e] = json.loads(z.read("messages.json"))
            assert e["id"] == m["id"] and not e["heard"] and z.read(e["file"]) == wav
        # mailed, with the recording
        def mails():
            with urllib.request.urlopen("http://mail:8025/", timeout=5) as r:
                return [x for x in json.load(r) if m["id"] in x["mail"]]
        [sent] = wait_for(mails, timeout=15)
        assert sent["to"] == ["me@example.org"]
        text, audio = email.message_from_string(sent["mail"]).get_payload()
        assert audio.get_payload(decode=True) == wav
        text = text.get_payload(decode=True).decode()
        assert "https://pbx.example.org" in text and (" CET" in text or " CEST" in text), text
        assert not status().get("MailProblem")
        assert get(f"/api/message/heard?{q}", method="POST")[0] == 200
        assert [x["heard"] for x in status()["Messages"]] == [True]
        assert get(f"/api/message/delete?{q}", method="POST")[0] == 200
        assert not status()["Messages"]
        assert get(f"/api/message/audio?{q}")[0] == 404
    finally:
        ua.close()


def test_pin_conference():
    ua = UA("speedport", NODES["speedport"])
    try:
        members = []
        for _ in range(2):
            c = ua.call("conf")
            assert c.invite() == 200
            time.sleep(0.5)
            c.rtp.send_rfc4733("1234")
            members.append(c)
        rooms = wait_for(lambda: [r for r in status()["Rooms"] or []
                                  if r["Name"] == "room-1234" and len(r["Members"]) == 2])
        assert rooms, status()["Rooms"]
        for c in members:
            c.hangup()
        assert wait_for(lambda: not calls())
    finally:
        ua.close()
