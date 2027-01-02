# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""From where the node elsewhere is (run.sh): what it gets to see of the
server, and what anybody else does."""
import base64
import http.client
import io
import json
import os
import socket
import ssl
import time
import zipfile

import pytest

from lib.filesrv import tone_wav
from lib.rtp import share
from lib.sipua import UA

SERVER = "pbx.internal"
TOKEN = os.environ["HOME_TOKEN"]
TLS = ssl.create_default_context(cafile="/ca.pem")
PAGE = {"Authorization": "Basic " + base64.b64encode(
    ("admin:" + os.environ["WEB_PASSWORD"]).encode()).decode()}
UPGRADE = {"Connection": "Upgrade", "Upgrade": "websocket",
           "Sec-WebSocket-Version": "13", "Sec-WebSocket-Protocol": "tad-control.1",
           "Sec-WebSocket-Key": "dGhlIHNhbXBsZSBub25jZQ=="}


def get(path, headers):
    c = http.client.HTTPSConnection(SERVER, context=TLS, timeout=5)
    c.putrequest("GET", path, skip_accept_encoding=True)
    for k, v in headers.items():
        c.putheader(k, v)
    c.endheaders()
    r = c.getresponse()
    body = b"" if r.status == 101 else r.read()
    c.close()
    return r.status, body


def status():
    code, body = get("/api/status", PAGE)
    assert code == 200
    return {n["ID"]: n for n in json.loads(body)["Nodes"]}


def wait(cond, timeout=15):
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        if cond():
            return True
        time.sleep(0.3)
    return False


def test_both_nodes_are_connected():
    def both():
        nodes = status()
        return set(nodes) == {"speedport", "home"} and all(n["Accounts"] for n in nodes.values())
    assert wait(both), status()


def test_a_call_at_the_node_is_on_the_page():
    assert wait(lambda: status()["home"]["Accounts"]), status()
    ua = UA("home")
    try:
        c = ua.call("menu")
        assert c.invite() == 200
        assert wait(lambda: len(status()["home"]["Calls"] or []) == 1, 5), status()
        c.hangup()
        assert wait(lambda: not status()["home"]["Calls"], 5)
    finally:
        ua.close()


def test_the_control_plane_itself_is_out_of_reach():
    with pytest.raises(OSError):
        socket.create_connection(("control", 8080), 2)


def test_the_owners_sounds_get_there():
    """A file put into the server's directory by hand is what callers at the
    node hear, and after it is gone they hear the one of the image again."""
    def hears():
        ua = UA("home")
        try:
            c = ua.call("menu")
            assert c.invite() == 200
            time.sleep(0.3)     # the pause after the answer
            heard = share(c, 1700)
            c.hangup()
            return heard > 0.8
        finally:
            ua.close()

    assert wait(lambda: status()["home"]["Accounts"]), status()
    assert not hears()
    with open("/sounds/menu.wav", "wb") as f:
        f.write(tone_wav(1700, 5))
    try:
        assert wait(hears, 30)
    finally:
        os.remove("/sounds/menu.wav")
    assert wait(lambda: not hears(), 30)


def test_a_message_gets_to_the_page():
    def export():
        return zipfile.ZipFile(io.BytesIO(get("/api/messages/export", PAGE)[1]))

    def messages():
        return json.loads(export().read("messages.json"))

    assert wait(lambda: status()["home"]["Accounts"]), status()
    ua = UA("home")
    try:
        c = ua.call("machine")
        assert c.invite() == 200
        time.sleep(2)
        c.rtp.tone = 700
        time.sleep(3)
        c.hangup()
    finally:
        ua.close()
    assert wait(lambda: len(messages()) == 1), messages()
    m = messages()[0]
    assert m["node"] == "home" and m["mailbox"] == "home", m
    wav = export().read(m["file"])
    assert len(wav) == m["bytes"] and wav[:4] == b"RIFF"


def test_the_token_is_for_the_folder_of_its_node():
    name = "voicemail/home/0193b6e2-0000-7000-8000-000000000001.wav"
    for node, auth, want in (("speedport", TOKEN, 401), ("home", "x", 401), ("../home", TOKEN, 401)):
        c = http.client.HTTPSConnection(SERVER, context=TLS, timeout=5)
        c.request("PUT", "/v1/node/recordings/" + name, body=tone_wav(700),
                  headers={"Tad-Node": node, "Authorization": "Bearer " + auth})
        assert c.getresponse().status == want, node
        c.close()


@pytest.mark.parametrize("headers,want", [
    ({}, 401),
    ({"Authorization": "Bearer "}, 401),
    ({"Authorization": "Bearer nope"}, 401),
    (PAGE, 401),                        # the page's password is no token
    # whoever asks does not get to look like the stack's network
    ({"X-Forwarded-For": ""}, 401),
    ({"Connection": "Upgrade, X-Forwarded-For"}, 401),
    ({"Authorization": "Bearer " + TOKEN}, 101),
])
def test_who_gets_a_connection(headers, want):
    assert get("/v1/node", {**UPGRADE, **headers})[0] == want


@pytest.mark.parametrize("path", [
    "/v1/node", "/v1/node/", "/V1/NODE", "//v1/node", "/v1/node/../../api/status",
    "/v1/node/%2e%2e/%2e%2e/", "/v1/node/?part=content", "/v1/node/x", "/", "/api/status",
    "/v1//node/..;/api/status", "/v1/node/sounds/", "/v1/node/sounds/../../../api/status",
    "/v1/node/sounds/%2e%2e/%2e%2e/accounts.json",
])
def test_a_token_opens_nothing_of_the_page(path):
    assert b"accounts" in get("/api/status", PAGE)[1].lower()   # what to look for
    mine = {"Authorization": "Bearer " + TOKEN, "Tad-Node": "home"}
    # the last asks the proxy to drop its mark
    for h in ({}, mine, {**mine, "Connection": "X-Tad-Nodes-Only"}, {"X-Tad-Nodes-Only": ""}):
        code, body = get(path, h)
        assert code in (301, 307, 400, 401, 404), (path, code)
        assert not any(w in body.lower() for w in (b"accounts", b"<html")), (path, body[:200])
