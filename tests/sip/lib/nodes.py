# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""Start extra tad-node containers from inside the tests.

The tests run in a container with the Docker socket mounted (run.sh), so
a test can start a node with its own options and environment, signal it,
and read its exit status and log. Only the few Docker Engine API calls
needed, over the Unix socket, with the standard library.

Environment set by run.sh: TAD_IMAGE (the node image), TAD_NETWORK (the
test network), TAD_WORK_HOST (host path of the generated configuration,
mounted at /work here and at /etc/littletad in nodes).
"""

import http.client
import io
import json
import os
import socket
import struct
import tarfile
import time
import uuid

SOCK = "/var/run/docker.sock"
WORK = "/work"                        # here
CONF = "/etc/littletad"            # in the node


class _UnixConnection(http.client.HTTPConnection):
    def __init__(self, timeout=30):
        super().__init__("localhost", timeout=timeout)

    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.settimeout(self.timeout)
        self.sock.connect(SOCK)


def _api(method, path, body=None, timeout=30, raw=False):
    conn = _UnixConnection(timeout)
    headers = {"Content-Type": "application/json"} if body is not None else {}
    conn.request(method, path, json.dumps(body) if body is not None else None, headers)
    resp = conn.getresponse()
    data = resp.read()
    conn.close()
    if resp.status >= 300:
        raise RuntimeError(f"docker {method} {path}: {resp.status} {data[:300]!r}")
    if raw:
        return data
    return json.loads(data) if data else None


def available():
    return os.path.exists(SOCK) and bool(os.environ.get("TAD_IMAGE"))


# where nodes reach the test container (its network alias in run.sh)
TESTER = os.environ.get("TAD_TESTER_HOST", "tester")


class Node:
    """A tad-node container. args: command line after the image's
    entrypoint (tad-node --foreground); env: dict; network: False for
    none; work: host directory mounted at /etc/littletad (default the
    generated configuration)."""

    def __init__(self, args, env=None, network=True, work=None):
        self.name = "tad-t-" + uuid.uuid4().hex[:10]
        net = os.environ["TAD_NETWORK"]
        work = work or os.environ["TAD_WORK_HOST"]
        cfg = {
            "Image": os.environ["TAD_IMAGE"],
            "Cmd": list(args),
            "Env": [f"{k}={v}" for k, v in (env or {}).items()],
            "HostConfig": {
                "Binds": [f"{work}:{CONF}:ro"],
                "NetworkMode": net if network else "none",
            },
        }
        if network:
            cfg["NetworkingConfig"] = {"EndpointsConfig": {net: {"Aliases": [self.name]}}}
        self.id = _api("POST", f"/containers/create?name={self.name}", cfg)["Id"]
        _api("POST", f"/containers/{self.id}/start")
        self.started = time.monotonic()

    def logs(self):
        data = _api("GET", f"/containers/{self.id}/logs?stdout=1&stderr=1", raw=True)
        out, i = [], 0
        while i + 8 <= len(data):         # multiplexed: 8-byte frame headers
            size = struct.unpack(">I", data[i + 4:i + 8])[0]
            out.append(data[i + 8:i + 8 + size])
            i += 8 + size
        return b"".join(out).decode(errors="replace")

    def running(self):
        return _api("GET", f"/containers/{self.id}/json")["State"]["Running"]

    def signal(self, sig="SIGTERM"):
        _api("POST", f"/containers/{self.id}/kill?signal={sig}")

    def wait(self, timeout=30):
        """Exit status, waiting for the node to stop."""
        return _api("POST", f"/containers/{self.id}/wait", timeout=timeout)["StatusCode"]

    def wait_log(self, text, timeout=15):
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            if text in self.logs():
                return True
            if not self.running():
                return text in self.logs()
            time.sleep(0.2)
        return False

    def files(self, path):
        """The files under a directory of the container: name -> bytes."""
        data = _api("GET", f"/containers/{self.id}/archive?path={path}", raw=True)
        with tarfile.open(fileobj=io.BytesIO(data)) as t:
            return {m.name: t.extractfile(m).read() for m in t if m.isfile()}

    def remove(self):
        try:
            _api("DELETE", f"/containers/{self.id}?force=1")
        except RuntimeError:
            pass


def run(args, env=None, network=False, work=None, timeout=30):
    """Run a node to completion: (exit status, log)."""
    n = Node(args, env=env, network=network, work=work)
    try:
        code = n.wait(timeout)
        return code, n.logs()
    finally:
        n.remove()
