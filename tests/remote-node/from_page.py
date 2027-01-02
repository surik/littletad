# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""A node added on the page (run.sh starts it between these tests, with the
files the page gave)."""
import http.client
import json
import re
import time

from lib.sipua import UA
from rn.test_remote_node import PAGE, SERVER, TLS, get, status, wait

NAME = "cottage"
MACHINE = {"accounts": [{
    "account": "machine", "user": "machine", "domain": "demo.invalid",
    "scenario": {"format": 1, "start": "msg", "blocks": {
        "msg": {"type": "record", "mailbox": "cottage", "next": "end"},
        "end": {"type": "hangup"}}}}]}


def post(path, body=None):
    c = http.client.HTTPSConnection(SERVER, context=TLS, timeout=10)
    c.request("POST", path, body=json.dumps(body) if body is not None else "", headers=PAGE)
    r = c.getresponse()
    text = r.read().decode()
    c.close()
    return r.status, text


def setup(path):
    code, text = post(path, {"node": NAME, "address": "192.0.2.20", "prompts": "en"})
    assert code == 200, text
    d = json.loads(text)
    with open("/cottage/compose.yaml", "w") as f:
        f.write(d["compose"])
    with open("/cottage/.env", "w") as f:
        f.write(d["env"])
    with open("/cottage/tokens", "a") as f:
        f.write(re.search(r"(?m)^NODE_TOKEN=(\w{64})$", d["env"])[1] + "\n")


def online():
    return not status()[NAME]["Offline"]


def call():
    ua = UA(NAME)
    try:
        c = ua.call("machine")
        code = c.invite()
        if code == 200:
            time.sleep(1)
            c.hangup()
        return code
    finally:
        ua.close()


def test_add():
    setup("/api/node/add")
    assert not online()
    code, page = get("/?part=1", PAGE)
    assert code == 200 and b'data-node-setup="cottage"' in page
    assert post("/api/node/add", {"node": NAME, "prompts": "en"})[0] == 400


def test_works():
    assert wait(online, 30), status()
    code, text = post(f"/api/node/config?node={NAME}", MACHINE)
    assert code == 200 and "sent to cottage" in text, text
    assert wait(lambda: call() == 200)
    assert post(f"/api/node/delete?node={NAME}")[0] == 400     # it has an account


def test_renew():
    """The old token does not work any more; calls go on without the page."""
    assert online()
    setup("/api/node/token")
    assert not online()
    assert call() == 200
    time.sleep(12)          # longer than a node waits before it tries again
    assert not online()


def test_again():
    assert wait(online, 30), status()
    assert wait(lambda: call() == 200)


def test_delete():
    assert post(f"/api/node/config?node={NAME}", {"accounts": []})[0] == 200
    assert post(f"/api/node/delete?node={NAME}")[0] == 200
    time.sleep(3)
    assert NAME not in status()
