# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
import os

import pytest

from lib import nodes
from lib.controlplane import ControlPlane
from lib.filesrv import Files
from lib.link import Link
from lib.sipua import UA

SERVER = os.environ.get("TAD_HOST", "tad-node")
RETRY = (2, 3)      # TAD_REG_RETRY_S: first retry, later ones (s)


@pytest.fixture
def ua():
    agent = UA(SERVER)
    yield agent
    agent.close()


@pytest.fixture
def make_call(ua):
    calls = []

    def _make(user, **kw):
        c = ua.call(user, **kw)
        calls.append(c)
        return c

    yield _make
    for c in calls:
        c.hangup()


@pytest.fixture
def start_node():
    """start_node(args, env) -> a running Node; removed after the test."""
    # Tests that start their own nodes need the Docker socket; they run
    # once, with MODE=local, not again for each way of driving calls.
    if not nodes.available() or os.environ.get("MODE", "local") != "local":
        pytest.skip("needs the Docker socket (tests/sip/run.sh) and MODE=local")
    started = []

    def _start(args=(), env=None, **kw):
        n = nodes.Node(list(args), env=env, **kw)
        started.append(n)
        return n

    yield _start
    for n in started:
        n.remove()


@pytest.fixture
def plane(start_node):
    """plane(configure, **kw) -> (control plane, node, user agent), all
    connected; everything is closed after the test. The node connects
    through cp.link, which can break (lib/link.py). With files, a dict of
    sounds, it is a node that shares no directories (lib/filesrv.py)."""
    made = []

    def _make(configure, heartbeat_s=10, env=None, files=None):
        cp = ControlPlane(configure=configure, heartbeat_s=heartbeat_s)
        if files is not None:
            cp.files = Files(cp.port)
            cp.files.sounds.update(files)
            configure.setdefault("sounds", cp.files.manifest())
            env = {"TAD_FILES": "remote", **(env or {})}
            made.append(cp.files)
        cp.link = Link(cp.files.port if files is not None else cp.port)
        made.extend([cp.link, cp])
        node = start_node([], env={
            "TAD_CONTROL_URL": f"ws://{nodes.TESTER}:{cp.link.port}/v1/node",
            "TAD_NODE_ID": "t-node",
            "TAD_REG_RETRY_S": f"{RETRY[0]},{RETRY[1]}",
            "TAD_LOG_LEVEL": "4",
            **(env or {}),
        })
        cp.wait_connected()
        ua = UA(node.name)
        made.append(ua)
        return cp, node, ua

    yield _make
    for x in made:
        x.close()
