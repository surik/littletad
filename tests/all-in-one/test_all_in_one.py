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
import math
import os
import struct
import time
import urllib.error
import urllib.request
import wave
import zipfile

import pytest

from lib import g711
from lib.registrar import Registrar
from lib.sipua import UA

HOST = os.environ.get("TAD_HOST", "caddy")
NODES = {"speedport": 5060, "second": 5062}   # node id -> its SIP port
AUTH = "Basic " + base64.b64encode(
    ("admin:" + os.environ.get("WEB_PASSWORD", "")).encode()).decode()


def get(path, auth=AUTH, method="GET", headers=None, data=None, timeout=3):
    """(status, body) of a request to the web page."""
    req = urllib.request.Request(f"http://{HOST}:8080{path}", method=method, data=data,
                                 headers=dict(headers or {}))
    if auth:
        req.add_header("Authorization", auth)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            return r.status, r.read()
    except urllib.error.HTTPError as e:
        return e.code, e.read()
    except OSError:    # URLError, timeout
        return 0, b""  # not listening yet, or the control plane is away


def status():
    code, body = get("/api/status")
    assert code == 200, code
    return json.loads(body)


@pytest.fixture(scope="module", autouse=True)
def web_page_is_up():
    assert wait_for(lambda: get("/")[0] == 200, timeout=20)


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
        time.sleep(1.1)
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
        assert "https://pbx.example.org/#messages" in text and (" CET" in text or " CEST" in text), text
        assert not status().get("MailProblem")
        assert get(f"/api/message/heard?{q}", method="POST")[0] == 200
        assert [x["heard"] for x in status()["Messages"]] == [True]
        assert get(f"/api/message/delete?{q}", method="POST")[0] == 200
        assert not status()["Messages"]
        assert get(f"/api/message/audio?{q}")[0] == 404
    finally:
        ua.close()


def test_messages_in_telegram():
    """A bot is connected on the page and somebody joins with the code: a
    message is a voice message there. What they press counts on the page, and
    what is deleted on the page is gone there."""
    url, chat = "http://telegram:8081", {"id": 42, "type": "private"}
    anna = {"first_name": "Anna", "username": "anna_example"}

    def bot(path="", body=None):
        code, out = get("/api/bot/telegram" + path, method="GET" if body is None else "POST",
                        data=None if body is None else json.dumps(body).encode(), timeout=10)
        return code, json.loads(out) if code == 200 else out.decode()

    def do(**update):
        urllib.request.urlopen(urllib.request.Request(url + "/do", json.dumps(update).encode()), timeout=5).close()

    def press(message, what):
        do(callback_query={"id": "1", "from": anna, "data": what, "message": {"message_id": message, "chat": chat}})

    def chats():
        with urllib.request.urlopen(url + "/chats", timeout=5) as r:
            return json.load(r)

    def voices():
        return [m for m in chats() if m["voice"]]

    def shown(message):
        return next(m for m in voices() if m["id"] == message)

    def call():
        c = ua.call("voicemail")
        assert c.invite() == 200
        time.sleep(1)
        c.rtp.send_rfc4733("1")
        time.sleep(1)
        c.rtp.tone = 600
        time.sleep(2)
        c.hangup()

    def leave():
        """A message, as the page and the chat have it."""
        old = {m["id"] for m in voices()}
        call()
        new = wait_for(lambda: [m for m in voices() if m["id"] not in old], timeout=15)
        assert new, status()
        return status()["Messages"][0], new[0]

    assert get("/api/bot/telegram", auth=None)[0] == 401
    assert get("/api/bot/sync", method="POST")[0] == 404
    code, v = bot()
    assert code == 200 and not v["on"] and not v.get("problem"), v
    code, v = bot("", {"token": "123456789:AAwrongwrongwrongwrongwrongwrongwrong"})
    assert code == 400 and "does not know this token" in v, v
    code, v = bot("", {"token": "123456789:AAtesttesttesttesttesttesttesttest"})
    assert code == 200 and v["on"] and v["bot"] == "my_tad_bot" and "AAtest" not in json.dumps(v), v
    v = bot("/code", {})[1]
    assert v["link"] == "https://t.me/my_tad_bot?start=" + v["code"], v
    do(message={"message_id": 1, "chat": chat, "from": anna, "text": "/start " + v["code"]})
    v = wait_for(lambda: [x for x in [bot()[1]] if x["chats"]], timeout=10)[0]
    assert v["chats"][0]["name"] == "Anna" and "code" not in v and "main" in v["mailboxes"], v
    assert wait_for(lambda: status()["Chats"]["telegram"]["to"] == ["Anna"], timeout=10)
    time.sleep(3)           # until the control plane knows that somebody wants them

    ua = UA("speedport", 5060)
    try:
        m, there = leave()
        assert there["chat"] == "42" and bytes.fromhex(there["voice"])[:4] == b"OggS", there
        assert b"OpusHead" in bytes.fromhex(there["voice"]) and int(there["length"]) in (2, 3, 4), there
        assert [b["callback_data"] for b in there["buttons"]["inline_keyboard"][0]] == ["heard", "ask"]
        assert not m["heard"]
        press(there["id"], "heard")
        assert wait_for(lambda: status()["Messages"][0]["heard"], timeout=10)
        assert "heard" in shown(there["id"])["text"]
        press(there["id"], "delete")
        assert wait_for(lambda: not status()["Messages"], timeout=10)
        assert shown(there["id"])["deleted"]

        m, there = leave()
        assert get(f"/api/message/delete?node=speedport&mailbox=main&id={m['id']}", method="POST")[0] == 200
        assert wait_for(lambda: shown(there["id"])["deleted"], timeout=10)

        # only a notice: nothing of the caller gets there
        assert not bot()[1]["notice"]
        assert bot("/notice", {"notice": True})[1]["notice"]
        old = {m["id"] for m in chats()}
        call()
        new = wait_for(lambda: [m for m in chats() if m["id"] not in old], timeout=15)
        assert len(new) == 1 and not new[0]["voice"], new
        assert new[0]["text"].startswith("New message\n") and new[0]["text"].endswith("https://pbx.example.org/#messages"), new
        assert "tester" not in new[0]["text"]
        press(new[0]["id"], "delete")
        assert wait_for(lambda: not status()["Messages"], timeout=10)
        assert bot("/off", {})[1]["chats"] == []
        assert wait_for(lambda: not status()["Chats"]["telegram"]["on"], timeout=10)
    finally:
        ua.close()


def test_mail_set_by_the_deployment():
    """The page shows it, sends a test mail with it, and does not change it."""
    assert get("/api/mail", auth=None)[0] == 401
    code, body = get("/api/mail")
    m = json.loads(body)
    assert code == 200 and m["on"] and m["fixed"] and m["to"] == "me@example.org" and "deployment" in m["read_only"], m
    code, body = get("/api/mail", method="POST", data=b'{"server": "x.example:587", "from": "a@x.example", "to": "b@x.example"}')
    assert code == 409, body
    assert get("/api/mail/off", method="POST")[0] == 409
    assert get("/api/mail/test", method="POST")[0] == 200
    with urllib.request.urlopen("http://mail:8025/", timeout=5) as r:
        assert any("LittleTAD can send mail" in x["mail"] and x["to"] == ["me@example.org"] for x in json.load(r))


def hears(node, freq):
    """Is freq (Hz) most of what a caller of the answering machine hears?"""
    ua = UA(node, NODES[node])
    try:
        c = ua.call("voicemail")
        assert c.invite() == 200
        t0 = time.monotonic()
        time.sleep(1.7)                 # the pause after the answer too
        pcm = [v for t, pt, p in list(c.rtp.received) if pt == 8 and t > t0 + 0.9
               for v in g711.decode(p)]
        c.hangup()
        assert wait_for(lambda: not calls())
    finally:
        ua.close()
    assert any(pcm), "nothing heard"
    re = sum(v * math.cos(2 * math.pi * freq * i / 8000) for i, v in enumerate(pcm))
    im = sum(v * math.sin(2 * math.pi * freq * i / 8000) for i, v in enumerate(pcm))
    return 2 * (re * re + im * im) / (len(pcm) * sum(v * v for v in pcm)) > 0.8


def test_own_greeting_from_the_page():
    """A greeting saved on the page is played by both nodes at once; deleted,
    the demo's is back."""
    def greeting():
        [s] = [s for s in status()["Sounds"] if s["name"] == "greeting.wav"]
        return s

    s = greeting()
    assert not s["own"] and any(u.startswith("voicemail: ") for u in s["uses"]), s
    assert not status().get("SoundsReadOnly")
    f = io.BytesIO()
    with wave.open(f, "wb") as w:
        w.setnchannels(1)
        w.setsampwidth(2)
        w.setframerate(8000)
        w.writeframes(b"".join(struct.pack("<h", int(9000 * math.sin(2 * math.pi * 700 * i / 8000)))
                               for i in range(5 * 8000)))
    url = "/api/sound?name=greeting.wav"
    assert get(url, auth=None, method="POST", data=f.getvalue())[0] == 401
    assert not hears("speedport", 700)
    assert get(url, method="POST", data=b"no sound")[0] == 400
    assert get(url, method="POST", data=f.getvalue())[0] == 200
    s = greeting()
    assert s["own"] and s["duration_ms"] == 5000, s
    assert get(url) == (200, f.getvalue())
    for node in NODES:
        assert hears(node, 700), node
    assert get("/api/sound/delete?name=greeting.wav", method="POST")[0] == 200
    assert not greeting()["own"]
    assert not hears("speedport", 700)


def test_no_speech_server():
    """The speech server is optional: without it the page does not offer it."""
    if os.environ.get("SPEECH"):
        pytest.skip("this stack has one")
    assert status()["Speech"] is False
    assert get("/api/speech")[0] == 404
    assert b"From text" not in get("/")[1]


@pytest.mark.skipif(not os.environ.get("SPEECH"), reason="SPEECH=1 tests it")
def test_sound_from_text():
    """Piper says a text in each of its voices, and the nodes play it."""
    def speak(**form):
        return get("/api/speech", method="POST", data=json.dumps(form).encode(), timeout=60)

    assert b"From text" in get("/")[1]
    code, body = get("/api/speech")
    assert code == 200, body
    voices = [v["id"] for v in json.loads(body)["voices"]]
    assert {v[:2] for v in voices} == {"en", "de", "ru"}, voices
    for v in voices:
        code, wav = speak(text="Hello. Guten Tag. Привет.", voice=v)
        assert code == 200, wav[:200]
        with wave.open(io.BytesIO(wav)) as w:
            assert w.getnchannels() == 1 and w.getsampwidth() == 2
            assert w.getnframes() > w.getframerate(), v
            assert max(abs(x) for x, in struct.iter_unpack("<h", w.readframes(w.getnframes()))) > 3000, v
    length = lambda b: wave.open(io.BytesIO(b)).getnframes()
    slow, fast = (speak(text="One, two, three, four, five.", voice=voices[0], pace=p)[1] for p in (0.8, 1.25))
    assert length(slow) > 1.2 * length(fast)
    assert speak(text="...", voice=voices[0])[0] == 400
    assert speak(text="Hello", voice="../voices/x")[0] == 400
    assert get("/api/speech", auth=None)[0] == 401


def test_account_from_the_page():
    """An account added with the page's form registers at once and answers its
    number and its login; a wrong password is reported, a corrected one
    registers; deleted, it is gone."""
    reg = Registrar(users={"K0000000T1": "right"})
    ua = UA("speedport", NODES["speedport"])
    server = f"{ua.ip}:{reg.port}"
    url = "/api/account?node=speedport"
    form = {"preset": "other", "account": "trunk", "user": "K0000000T1", "password": "wrong",
            "server": server, "number": "+49 30 23125100", "scenario": "voicemail.json"}

    def account():
        return next((a for a in status()["Accounts"] if a["ID"] == "trunk"), {})

    def post(url, form=None):
        return get(url, method="POST", data=json.dumps(form or {}).encode())

    try:
        assert not status().get("AccountsReadOnly")
        assert get(url, auth=None, method="POST", data=json.dumps(form).encode())[0] == 401
        code, body = post(url, form)
        assert code == 200, body
        assert wait_for(lambda: account().get("State") == "failed", 10), account()
        assert account()["Code"] in (401, 403)

        code, body = get(url + "&account=trunk")
        got = json.loads(body)
        assert code == 200 and "password" not in got and got["number"] == form["number"], got
        assert "voicemail.json" in got["scenarios"] and "accounts.json" not in got["scenarios"]
        # the password does not follow to another server
        code, body = post(url + "&account=trunk", {**form, "password": "", "server": "192.0.2.1"})
        assert code == 400 and b"password again" in body, body
        assert post(url + "&account=trunk", {**form, "password": "right"})[0] == 200
        assert wait_for(lambda: account().get("State") == "registered", 10), account()

        for called in ("+493023125100", "493023125100", "K0000000T1"):
            c = ua.call(called)
            assert c.invite() == 200, called
            assert wait_for(lambda: any(x["Account"] == "trunk" for x in calls())), called
            c.hangup()
            assert wait_for(lambda: not calls())

        # what the node refuses is not saved: this number is taken now
        code, body = post(url, {**form, "account": "again", "user": "other"})
        assert code == 502 and b"nothing was changed" in body, body
        assert not [a for a in status()["Accounts"] if a["ID"] == "again"]

        assert post("/api/account/delete?node=speedport&account=trunk")[0] == 200
        assert not account()
        assert reg.wait(lambda r: r.authorized and r.expires == 0, 5), "not unregistered"
        assert ua.call("+493023125100").invite() == 404
    finally:
        ua.close()
        reg.close()


def test_scenario_from_the_page():
    """Every ready-made scenario is one the node takes, once an account is set
    to it; the first one with a conference makes the room its PIN is for. A file is taken as it is,
    one no account has can be deleted."""
    reg = Registrar(users={"tester": "right"})
    ua = UA("speedport", NODES["speedport"])
    account = "/api/account?node=speedport"
    form = {"preset": "other", "account": "ready", "user": "tester", "password": "right",
            "server": f"{ua.ip}:{reg.port}", "number": ""}

    def post(url, form=None):
        return get(url, method="POST", data=json.dumps(form or {}).encode())

    def scenario(base):
        return next((s for s in status()["Scenarios"] if s["base"] == base), None)

    try:
        assert not status().get("ScenariosReadOnly")
        assert get("/api/scenario/add", auth=None, method="POST", data=b"{}")[0] == 401
        assert post("/api/scenario/add", {"kind": "conference", "name": "x", "pin": "1"})[0] == 400
        ready = {"voicemail": {}, "hours": {"open": "09:00-18:00", "zone": "Europe/Berlin"},
                 "menu": {"pin": "4711"}, "conference": {}}    # the menu's room does for both
        url = account
        for kind, more in ready.items():
            code, body = post("/api/scenario/add", {"kind": kind, "name": f"Test {kind}", **more})
            assert code == 200, body
            s = scenario(f"test-{kind}.json")
            assert s and s["name"] == f"Test {kind}" and not s.get("accounts") and not s.get("unknown_sounds"), s
            code, body = post(url, {**form, "scenario": s["base"]})
            assert code == 200, (kind, body)
            url = account + "&account=ready"
            form["password"] = ""    # the one it has
            assert scenario(s["base"])["accounts"] == ["ready"]
        assert wait_for(lambda: any(a["ID"] == "ready" and a["State"] == "registered"
                                    for a in status()["Accounts"]), 10)

        c = ua.call("tester")
        assert c.invite() == 200
        time.sleep(0.5)
        c.rtp.send_rfc4733("11111")
        assert wait_for(c.rtp.idle)
        time.sleep(3)    # typed keys count once the caller pauses
        assert not status()["Rooms"]
        c.rtp.send_rfc4733("4711")
        assert wait_for(lambda: [r for r in status()["Rooms"] or [] if r["Name"] == "conference"], 10)
        c.hangup()
        assert wait_for(lambda: not calls())

        file = '{"start": "a",\n "blocks": {"a": {"type": "message", "files": ["hello.wav"]}}}\n'
        assert post("/api/scenario/add", {"name": "mine", "document": file})[0] == 200
        s = scenario("mine.json")
        assert s["unknown_sounds"] == ["hello.wav"], s
        assert get("/api/scenario?file=" + s["file"]) == (200, file.encode())
        assert get("/api/scenario/delete?file=" + s["file"], method="POST")[0] == 200
        assert post("/api/room/delete?room=conference")[0] == 200    # only asked for by its PIN
        used = scenario("test-conference.json")["file"]
        assert get("/api/scenario/delete?file=" + used, method="POST")[0] == 400

        assert post("/api/account/delete?node=speedport&account=ready")[0] == 200
        for kind in ready:
            file = scenario(f"test-{kind}.json")["file"]
            assert get("/api/scenario/delete?file=" + file, method="POST")[0] == 200
        assert not scenario("test-menu.json") and not scenario("mine.json")
    finally:
        ua.close()
        reg.close()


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


def test_rooms_from_the_page():
    """A room added on the page takes who types its PIN, at once and with its
    name; the invitation has the way there and is mailed. A room somebody is
    in cannot be deleted."""
    reg = Registrar(users={"tester": "right"})
    ua = UA("speedport", NODES["speedport"])

    def post(url, form=None):
        return get(url, method="POST", data=json.dumps(form or {}).encode(), timeout=10)

    def room():
        return next((r for r in status()["ConferenceRooms"] or [] if r["name"] == "Family call"), None)

    scenario = {"format": 1, "start": "pin", "blocks": {
        "pin": {"type": "room", "by_pin": True, "prompt": {"files": ["enter_pin.wav"]},
                "invalid": {"files": ["pin_wrong.wav"]}, "exhausted": "end", "announce": ["joined.wav"]},
        "end": {"type": "hangup"}}}
    try:
        assert post("/api/scenario/add", {"name": "Rooms", "document": json.dumps(scenario)})[0] == 200
        code, body = post("/api/account?node=speedport", {
            "preset": "other", "account": "rooms", "user": "tester", "password": "right",
            "server": f"{ua.ip}:{reg.port}", "number": "+49 30 23125100", "scenario": "rooms.json"})
        assert code == 200, body
        assert get("/api/room", auth=None, method="POST", data=b"{}")[0] == 401
        new = {"name": "Family call", "pin": "482915", "listen_pin": "904733", "max_participants": 5}
        code, body = post("/api/room", new)
        assert code == 200, body
        assert post("/api/room", {**new, "name": "Another"})[0] == 400       # the same PIN
        r = room()
        assert r["participants"] == 0 and "482915" not in json.dumps(status())
        url = f"room={r['room']}"

        code, body = get(f"/api/room/invitation?{url}")
        inv = json.loads(body)
        assert code == 200 and inv["mail"], body
        way = next(w for w in inv["ways"] if w["number"] == "+493023125100")
        assert "+493023125100,,482915" in way["text"] and "904733" in way["text"]
        code, body = post(f"/api/room/invitation?{url}", {"number": way["number"], "to": "anna@example.org"})
        assert code == 200, body
        with urllib.request.urlopen("http://mail:8025", timeout=3) as f:
            mails = [m for m in json.load(f) if m["to"] == ["anna@example.org"]]
        assert len(mails) == 1 and "482915" in json.dumps(mails)

        calls_ = []
        for pin in ("482915", "904733"):
            c = ua.call("tester")
            assert c.invite() == 200
            time.sleep(0.7)
            c.rtp.send_rfc4733(pin)
            calls_.append(c)
        assert wait_for(lambda: room()["participants"] == 2, 10), status()["Rooms"]
        assert sorted(m["Role"] for x in status()["Rooms"] for m in x["Members"]) == ["listener", "speaker"]
        assert post(f"/api/room/delete?{url}")[0] == 409
        for c in calls_:
            c.hangup()
        assert wait_for(lambda: not calls())

        assert post(f"/api/room/delete?{url}")[0] == 200 and not room()
        assert post("/api/account/delete?node=speedport&account=rooms")[0] == 200
        file = next(s for s in status()["Scenarios"] if s["base"] == "rooms.json")["file"]
        assert post("/api/scenario/delete?file=" + file)[0] == 200
    finally:
        ua.close()
        reg.close()
