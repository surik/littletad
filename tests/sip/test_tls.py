# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""The control channel over TLS: wss://, whose certificate the node trusts,
and the token it shows before there is a connection (protocol.md 2.1)."""
import os
import shutil
import ssl
import subprocess
import time
import uuid

import pytest

from lib.controlplane import ControlPlane, account
from lib.link import Link
from lib.nodes import CONF, TESTER, WORK
from lib.sipua import UA

MENU = {"format": 1, "start": "main", "blocks": {
    "main": {"type": "menu", "prompt": {"files": ["menu.wav"], "loop": True},
             "options": [{"keys": "1", "next": "main"}]}}}
BIG = {"format": 1, "start": "b0", "blocks": {
    f"b{i}": {"type": "menu", "prompt": {"files": ["a-long-name-" * 8 + ".wav"]},
              "options": [{"keys": "1", "next": "b0"}]} for i in range(60)}}
TOKEN = "t0ken-for-the-test"


def openssl(*args):
    subprocess.run(["openssl", *args], check=True, capture_output=True)


class Certs:
    """A CA and a certificate for one name, in a directory nodes see."""

    def __init__(self, name):
        sub = "tls-" + uuid.uuid4().hex[:8]
        self.dir = f"{WORK}/{sub}"
        os.mkdir(self.dir)
        f = lambda n: f"{self.dir}/{n}"                         # noqa: E731
        openssl("req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256",
                "-nodes", "-keyout", f("ca.key"), "-out", f("ca.pem"), "-days", "2",
                "-subj", f"/CN=test {sub}")
        openssl("req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256",
                "-nodes", "-keyout", f("key.pem"), "-out", f("cert.pem"), "-days", "2",
                "-subj", "/CN=server", "-addext", f"subjectAltName=DNS:{name}",
                "-addext", "basicConstraints=critical,CA:FALSE",
                "-CA", f("ca.pem"), "-CAkey", f("ca.key"))
        os.chmod(f("ca.pem"), 0o644)
        self.ca = f"{CONF}/{sub}/ca.pem"                        # in the node
        self.server = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        self.server.load_cert_chain(f("cert.pem"), f("key.pem"))


@pytest.fixture
def secure(start_node):
    """secure(...) -> (control plane, node), the node connecting by wss://."""
    made, dirs = [], []

    def _make(configure=None, name=TESTER, ca="own", token=None, heartbeat_s=10):
        certs = Certs(name)
        dirs.append(certs.dir)
        cp = ControlPlane(configure=configure or {}, tls=certs.server, token=TOKEN,
                          heartbeat_s=heartbeat_s)
        cp.link = Link(cp.port)
        made.extend([cp.link, cp])
        env = {"TAD_CONTROL_URL": f"wss://{TESTER}:{cp.link.port}/v1/node",
               "TAD_NODE_ID": "t-node",
               "TAD_NODE_TOKEN": TOKEN if token is None else token}
        if ca == "own":
            env["TAD_CONTROL_CA"] = certs.ca
        elif ca == "other":
            other = Certs(name)
            dirs.append(other.dir)
            env["TAD_CONTROL_CA"] = other.ca
        return cp, start_node([], env=env)

    yield _make
    for x in made:
        x.close()
    for d in dirs:
        shutil.rmtree(d)


def test_calls_and_reconnect_over_tls(secure):
    # a configuration of many TLS records, more than one read
    accounts = [dict(account("m", "6001"), scenario=MENU)] + \
        [dict(account(f"a{i}", f"7{i:03d}"), scenario=BIG) for i in range(20)]
    cp, node = secure({"accounts": accounts}, heartbeat_s=1)
    cp.wait_connected()
    assert cp.configured.wait(10), node.logs()[-3000:]
    assert cp.hello["token"] == TOKEN
    ua = UA(node.name)
    try:
        c = ua.call("6001")
        assert c.invite() == 200
        call = cp.wait_event("call.incoming", timeout=3)["call"]
        time.sleep(3.5)                         # pings are answered
        assert "no traffic" not in node.logs()
        cp.link.cut()
        assert node.wait_log("control plane disconnected", 5), node.logs()[-6000:]
        cp.link.restore()
        assert [x["call"] for x in cp.wait_reconnected()["calls"]] == [call]
        assert cp.command("call.hangup", call=call)["kind"] == "ack"
        assert c.wait_request("BYE", 5) is not None
    finally:
        ua.close()
    t0 = time.monotonic()
    node.signal("SIGTERM")
    assert node.wait() == 0 and time.monotonic() - t0 < 8


@pytest.mark.parametrize("case,says", [
    ({"ca": "other"}, "certificate"),
    ({"ca": "system"}, "certificate"),
    ({"name": "elsewhere.example.org"}, "no alternative certificate subject name"),
])
def test_a_certificate_it_cannot_trust(secure, case, says):
    cp, node = secure(**case)
    assert node.wait_log("cannot connect", 10), node.logs()
    time.sleep(2)                               # it goes on trying
    log = node.logs()
    assert says in log, log
    assert log.count("cannot connect") == 1, log    # but says it once
    assert cp.hello is None and cp.refused == 0     # nothing was sent


def test_a_wrong_token(secure):
    cp, node = secure(token="wr0ng-one")
    assert node.wait_log("refused node id or token", 10), node.logs()
    time.sleep(2)
    assert cp.refused == 1 and cp.hello is None     # no hello, no second try
    assert node.running() and "wr0ng-one" not in node.logs()
