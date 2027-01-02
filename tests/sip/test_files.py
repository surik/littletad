# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""A node that shares no directories with the control plane (TAD_FILES=remote,
docs/protocol.md 3.5): it loads the owner's sounds from there, and sends
messages and recordings there."""
import io
import json
import time
import wave

import pytest

from lib import nodes
from lib.controlplane import account
from lib.filesrv import tone_wav
from lib.rtp import share

CACHE = "/var/lib/littletad/cache/sounds"
PLAY = {"format": 1, "start": "main", "blocks": {
    "main": {"type": "menu", "prompt": {"files": ["say/hello.wav"], "loop": True},
             "options": [{"keys": "1", "next": "main"}]}}}
CONF = {"accounts": [dict(account("m", "6001"), scenario=PLAY)]}


def cached(node):
    return {n.removeprefix("sounds/"): b for n, b in node.files(CACHE).items()}


def loaded(cp, timeout=15):
    """The names missing after the next pass, None: no pass."""
    ev = cp.wait_event("node.sounds", timeout=timeout)
    return ev and [m["file"] for m in ev["data"]["missing"]]


def reconfigure(cp):
    r = cp.command("node.configure", data={**CONF, "sounds": cp.files.manifest()})
    assert r["kind"] == "ack", r


def hears(ua, freq):
    c = ua.call("6001")
    try:
        assert c.invite() == 200
        time.sleep(0.3)
        return share(c, freq) > 0.8
    finally:
        c.hangup()


def test_sounds_come_from_the_control_plane(plane):
    cp, node, ua = plane(dict(CONF), env={"TAD_NODE_TOKEN": "a-token"}, files={
        "say/hello.wav": tone_wav(700), "Größe & so.wav": tone_wav(440)})
    assert loaded(cp) == []
    assert cached(node) == cp.files.sounds
    assert cp.hello["files"] == "remote"
    for _, _, h in cp.files.requests:
        assert (h["Tad-Node"], h["Authorization"]) == ("t-node", "Bearer a-token")
    assert hears(ua, 700)

    # one changed, one gone, one new: only what differs is loaded
    cp.files.requests.clear()
    cp.files.sounds = {"say/hello.wav": tone_wav(1200), "new.wav": tone_wav(500)}
    reconfigure(cp)
    assert loaded(cp) == []
    assert cached(node) == cp.files.sounds
    assert hears(ua, 1200)
    cp.files.requests.clear()
    reconfigure(cp)
    assert loaded(cp) == [] and cp.files.requests == []

    # no list: they stay. An empty one: they go
    assert cp.command("node.configure", data=CONF)["kind"] == "ack"
    time.sleep(0.5)
    assert cached(node) == cp.files.sounds
    cp.files.sounds = {}
    reconfigure(cp)
    assert loaded(cp) == [] and cached(node) == {}


def test_a_call_keeps_the_old_sound_until_the_new_one_is_here(plane):
    cp, node, ua = plane(dict(CONF), files={"say/hello.wav": tone_wav(700)})
    assert loaded(cp) == []
    good = tone_wav(1200)
    cp.files.sounds = {"say/hello.wav": good}
    conf = {**CONF, "sounds": cp.files.manifest()}
    for spoiled in (good[:-100], good + b"more", b"x" * len(good)):
        cp.files.sounds["say/hello.wav"] = spoiled
        assert cp.command("node.configure", data=conf)["kind"] == "ack"
        assert loaded(cp) == ["say/hello.wav"]
    assert hears(ua, 700)
    cp.files.sounds["say/hello.wav"] = good
    assert loaded(cp, 15) == []                 # it tries again by itself
    assert hears(ua, 1200)


def test_after_a_lost_connection_it_goes_on(plane):
    cp, node, ua = plane(dict(CONF), files={})
    assert loaded(cp) == []
    cp.files.sounds["say/hello.wav"] = tone_wav(700)
    cp.files.status = lambda method, path: 503
    reconfigure(cp)
    assert loaded(cp) == ["say/hello.wav"]
    cp.files.status = lambda method, path: None
    cp.link.cut()
    assert node.wait_log("control plane disconnected", 5)
    cp.link.restore()
    cp.configure = {**CONF, "sounds": cp.files.manifest()}
    cp.wait_reconnected()
    assert loaded(cp, 8) == []


# -- messages and recordings of rooms ------------------------------------------

def machine(**record):
    return {"format": 1, "start": "msg", "blocks": {
        "msg": {"type": "record", "prompt": {"files": ["menu.wav"]}, "beep": False, "mailbox": "home",
                "next": "end", "empty": "end", "full": "full", **record},
        "end": {"type": "hangup"}, "full": {"type": "hangup"}}}


VM = {"accounts": [dict(account("v", "6002"), scenario=machine())]}
REC = {"TAD_RECORDINGS_DIR": "/tmp/rec", "TAD_LOG_LEVEL": "3"}


def leave(ua, s=1.5):
    """A message of about s seconds; the caller hangs up."""
    c = ua.call("6002")
    assert c.invite() == 200
    time.sleep(1.3)                             # the greeting
    c.rtp.tone = 700
    time.sleep(s)
    c.hangup()


def on_node(node):
    try:
        return sorted(n.removeprefix("rec/") for n in node.files("/tmp/rec"))
    except RuntimeError:
        return []


def until(cond, timeout=10):
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        if cond():
            return True
        time.sleep(0.1)
    return False


def whole(received, kind="voicemail/home"):
    """The ids of what arrived, each with its note and its sound."""
    ids = []
    for path, body in received.items():
        if path.endswith(".json"):
            note = json.loads(body)
            name = f"recordings/{kind}/{note['id']}"
            assert path == name + ".json"
            wav = received[name + ".wav"]
            assert len(wav) == note["bytes"]
            with wave.open(io.BytesIO(wav)) as w:
                assert abs(w.getnframes() / w.getframerate() * 1000 - note["duration_ms"]) < 50
            ids.append(note["id"])
    assert len(received) == 2 * len(ids), list(received)
    return ids


def test_a_message_moves_to_the_control_plane(plane):
    cp, node, ua = plane(VM, env=REC, files={}, heartbeat_s=1)
    leave(ua)
    assert until(lambda: len(cp.files.received) == 2), node.logs()[-3000:]
    assert len(whole(cp.files.received)) == 1
    assert [p[-4:] for m, p, _ in cp.files.requests] == [".wav", "json"]
    assert until(lambda: on_node(node) == []), on_node(node)
    while not cp.heartbeats.empty():
        cp.heartbeats.get()
    assert cp.heartbeats.get(timeout=3)["data"]["waiting"] == 0


def test_messages_wait_for_the_connection(plane):
    cp, node, ua = plane(VM, env=REC, files={})
    cp.link.cut()
    assert node.wait_log("control plane disconnected", 5)
    leave(ua)
    leave(ua)
    assert until(lambda: len(on_node(node)) == 4), on_node(node)
    assert cp.files.requests == []
    cp.link.restore()
    assert until(lambda: len(cp.files.received) == 4, 15), node.logs()[-3000:]
    ids = whole(cp.files.received)
    assert ids == sorted(ids)                   # the oldest first
    assert until(lambda: on_node(node) == [])


def test_a_server_in_trouble_gets_them_later(plane):
    cp, node, ua = plane(VM, env=REC, files={}, heartbeat_s=1)
    cp.files.status = lambda method, path: 507 if path.endswith(".json") else None
    leave(ua)
    assert node.wait_log("1 recording(s) wait here: 507", 8), node.logs()[-3000:]
    leave(ua)
    assert until(lambda: any(cp.heartbeats.get()["data"]["waiting"] == 2 for _ in range(4)))
    cp.files.status = lambda method, path: None
    assert until(lambda: len(whole(cp.files.received)) == 2
                 if len(cp.files.received) == 4 else False, 15), node.logs()[-3000:]
    assert until(lambda: on_node(node) == [])
    wavs = [p for m, p, _ in cp.files.requests if p.endswith(".wav")]
    assert len(wavs) == len(set(wavs)) == 2     # nothing long is sent twice


def test_one_it_does_not_take_does_not_keep_the_others(plane):
    cp, node, ua = plane(VM, env=REC, files={})
    cp.files.status = lambda method, path: 409
    leave(ua)
    assert node.wait_log("stays here: 409", 8), node.logs()[-3000:]
    cp.files.status = lambda method, path: None
    leave(ua)
    assert until(lambda: len(cp.files.received) == 2)
    assert until(lambda: len(on_node(node)) == 2)       # the first is still there
    assert len(cp.files.requests) == 3


def test_a_connection_that_breaks_while_sending(plane):
    cp, node, ua = plane(VM, env=REC, files={})
    cuts = []

    def cut(path):
        if len(cuts) < 2:
            cuts.append(path)
            cp.link.cut()
            time.sleep(0.3)
            cp.link.restore()

    cp.files.halfway = cut
    leave(ua, 8)                                # more than the sockets hold
    assert until(lambda: len(cp.files.received) == 2, 30), node.logs()[-3000:]
    assert len(cuts) == 2 and len(whole(cp.files.received)) == 1
    assert until(lambda: on_node(node) == [])


def test_with_a_call_on_the_node_it_sends_slowly(plane):
    """1 Mbit/s: 125 kB a second."""
    cp, node, ua = plane(VM, env=REC, files={})
    at = {}
    cp.files.halfway = lambda path: at.setdefault(path[-4:], time.monotonic())
    talk = ua.call("6002")
    assert talk.invite() == 200
    talk.rtp.tone = 440                         # silence would end it
    leave(ua, 16)                               # 256 kB and more
    assert until(lambda: len(cp.files.received) == 2, 15), node.logs()[-3000:]
    assert at["json"] - at[".wav"] > 0.7
    talk.hangup()


def test_a_full_mailbox_counts_those_at_the_control_plane(plane):
    def full():
        c = ua.call("6002")
        assert c.invite() == 200
        ev = cp.wait_event("call.block", lambda m: m["data"]["block"] != "msg", timeout=3)
        c.hangup()
        return bool(ev) and ev["data"]["block"] == "full"

    cp, node, ua = plane({"accounts": [dict(account("v", "6002"),
                                            scenario=machine(max_messages=3))]},
                         env=REC, files={})
    assert cp.command("node.mailboxes", data={"mailboxes": {"home": 2, "other": 9}})["kind"] == "ack"
    assert not full()
    while cp.wait_event_any(timeout=0.5):
        pass
    leave(ua)                                   # the third: sent, and counted here
    assert until(lambda: len(cp.files.received) >= 2 and not on_node(node))
    while cp.wait_event_any(timeout=0.5):
        pass
    assert full()
    assert cp.command("node.mailboxes", data={"mailboxes": {}})["kind"] == "ack"
    assert not full()
    assert cp.command("node.mailboxes", data={"mailboxes": 1})["data"]["code"] == "bad_request"


def test_a_recorded_room_moves_too(plane):
    room = {"format": 1, "start": "r", "blocks": {
        "r": {"type": "room", "room": "team"}}}
    cp, node, ua = plane({"accounts": [dict(account("r", "6003"), scenario=room)],
                          "rooms": [{"room": "team", "pin": "482915", "record": True}]}, env=REC, files={})
    a, b = ua.call("6003"), ua.call("6003")
    assert a.invite() == 200 and b.invite() == 200
    time.sleep(3)
    a.hangup()
    b.hangup()
    assert until(lambda: len(cp.files.received) == 2), node.logs()[-3000:]
    assert len(whole(cp.files.received, "rooms/team")) == 1


def test_it_goes_on_after_a_restart(plane, start_node):
    """What an earlier run left, one of them sent already and not deleted."""
    import os
    import shutil
    from lib.nodes import WORK
    ids = [f"0193b6e2-0000-7000-8000-00000000000{i}" for i in range(3)]
    sub = "rec-" + str(time.time_ns())
    box = f"{WORK}/{sub}/voicemail/home"
    os.makedirs(box)
    wav = tone_wav(700)
    for i, x in enumerate(ids):
        with open(f"{box}/{x}.wav", "wb") as f:
            f.write(wav)
        with open(f"{box}/{x}." + ("sent" if i == 0 else "json"), "w") as f:
            json.dump({"id": x, "bytes": len(wav), "duration_ms": 1000}, f)
    try:
        # the directory is read-only for the node: sent, but it cannot delete
        cp, node, _ = plane(VM, env={**REC, "TAD_RECORDINGS_DIR": f"{nodes.CONF}/{sub}"}, files={})
        assert until(lambda: len(cp.files.received) == 4), node.logs()[-3000:]
        assert whole(cp.files.received) == ids[1:]
        assert node.wait_log("cannot delete", 3)
        time.sleep(1)
        assert len(cp.files.requests) == 4      # not again and again
    finally:
        shutil.rmtree(f"{WORK}/{sub}")


@pytest.mark.parametrize("name", ["../x.wav", "/etc/x.wav", "a/../x.wav", ".hidden.wav",
                                  "a//b.wav", "a/", "", "x\n.wav", "a\\b.wav"])
def test_a_name_that_leaves_the_directory(plane, name):
    cp, node, _ = plane(dict(CONF), files={})
    r = cp.command("node.configure", data={**CONF, "sounds": [
        {"file": name, "sha256": "0" * 64, "bytes": 1}]})
    assert r["kind"] == "error" and "sounds[0].file" in r["data"]["message"], r


def test_settings(start_node):
    if not nodes.available():
        pytest.skip("needs the Docker socket")
    for env, says in (({"TAD_FILES": "remote"}, "TAD_CONTROL_URL"),
                      ({"TAD_FILES": "far"}, "shared or remote"),
                      ({"TAD_FILES": "remote", "TAD_CACHE_DIR": "/proc/no",
                        "TAD_CONTROL_URL": "ws://127.0.0.1:1/"}, "TAD_CACHE_DIR")):
        code, log = nodes.run([], env=env)
        assert code != 0 and says in log, log
