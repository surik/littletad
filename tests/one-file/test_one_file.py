# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""The installation with one Compose file; run by tests/one-file/run.sh."""
import base64
import json
import os
import time
import urllib.error
import urllib.request

from lib.registrar import Registrar
from lib.sipua import UA

AUTH = "Basic " + base64.b64encode(("admin:" + os.environ["WEB_PASSWORD"]).encode()).decode()


def web(path, data=None, auth=AUTH, timeout=5):
    req = urllib.request.Request("http://caddy:8080" + path, data=data and json.dumps(data).encode())
    if auth:
        req.add_header("Authorization", auth)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            return r.status, r.read()
    except urllib.error.HTTPError as e:
        return e.code, e.read()
    except OSError:
        return 0, b""


def status():
    code, body = web("/api/status")
    return json.loads(body) if code == 200 else {}


def wait_for(pred, timeout=5):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        v = pred()
        if v:
            return v
        time.sleep(0.2)
    return None


def account():
    return next((a for a in status().get("Accounts") or [] if a["ID"] == "phone"), {})


def test_from_nothing_to_a_message():
    assert wait_for(lambda: [n for n in status().get("Nodes") or [] if n["ID"] == "home" and not n["Offline"]], 30)
    assert web("/", auth=None)[0] == 401
    s = status()
    assert not s.get("Accounts") and not s.get("AccountsReadOnly") and not s.get("ScenariosReadOnly"), s
    assert [x["base"] for x in s["Scenarios"]] == ["voicemail.json"], s["Scenarios"]
    mail = json.loads(web("/api/mail")[1])
    assert not mail.get("read_only"), mail

    reg = Registrar(users={"tester": "secret"})
    ua = UA("node", 5060)
    try:
        code, body = web("/api/account?node=home", {
            "preset": "other", "account": "phone", "user": "tester", "password": "secret",
            "server": f"{ua.ip}:{reg.port}", "scenario": "voicemail.json"})
        assert code == 200, body
        assert wait_for(lambda: account().get("State") == "registered", 10), account()

        c = ua.call("tester")
        assert c.invite(timeout=15) == 200
        time.sleep(2)
        assert c.rtp.level(time.monotonic() - 1) > 300, "greeting not heard"
        c.rtp.send_rfc4733("1")         # skips the greeting
        time.sleep(1)
        c.rtp.tone = 600
        time.sleep(2)
        c.hangup()
        m = wait_for(lambda: status().get("Messages"))
        assert m and m[0]["node"] == "home" and m[0]["duration_ms"] > 1500, m
    finally:
        ua.close()
        reg.close()


def test_again_with_new_containers():
    assert wait_for(account, 30), status()
    s = status()
    assert len(s["Messages"]) == 1 and len(s["Recent"]) == 1, s
    assert not s["Speech"]


def test_speech_switched_on():
    assert wait_for(lambda: web("/api/speech")[0] == 200, 30), web("/api/speech")
    voices = [v["id"] for v in json.loads(web("/api/speech")[1])["voices"]]
    assert voices == ["de_DE-thorsten-medium"]
    code, wav = web("/api/speech", {"text": "Guten Tag.", "voice": voices[0], "pace": 1}, timeout=60)
    assert code == 200 and wav[:4] == b"RIFF" and len(wav) > 20000, wav[:200]
