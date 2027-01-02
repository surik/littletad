# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""A fake control plane (docs/protocol.md) for tests that drive the node
directly: the test sends commands and waits for events.

    cp = ControlPlane(configure={"accounts": [...]})
    node = Node([], env={"TAD_CONTROL_URL": cp.url})
    cp.wait_connected()
    ev = cp.wait_event("call.incoming")
    cp.command("call.answer", call=ev["call"])

With auto_answer, every call.incoming the control plane is to drive is
answered at once.
"""

import itertools
import json
import queue
import socket
import threading
import time

from websockets.sync.server import serve

SUBPROTOCOL = "tad-control.1"


class ControlPlane:
    """tls: an ssl.SSLContext, for wss://. token: refuse a connection
    without it, with 401."""

    def __init__(self, configure=None, heartbeat_s=10, auto_answer=True,
                 tls=None, token=None):
        self.token = token
        self.refused = 0
        self.configure = configure if configure is not None else {}
        self.heartbeat_s = heartbeat_s
        self.auto_answer = auto_answer
        self.events = queue.Queue()
        self.heartbeats = queue.Queue()
        self.hello = None
        self._hellos = 0
        self._more = threading.Condition()
        self.configured = threading.Event()
        self._conn = None
        self._send_lock = threading.Lock()
        self._pending = {}
        self._ids = itertools.count(1)
        self._connected = threading.Event()
        self._server = serve(self._handler, "0.0.0.0", 0,
                             subprotocols=[SUBPROTOCOL], ping_interval=None,
                             ssl=tls, process_request=self._admit)
        self.port = self._server.socket.getsockname()[1]
        self.url = f"{'wss' if tls else 'ws'}://{socket.gethostname()}:{self.port}/v1/node"
        self._thread = threading.Thread(target=self._server.serve_forever,
                                        daemon=True)
        self._thread.start()

    def close(self):
        self._server.shutdown()
        self._thread.join(2)

    # -- connection ------------------------------------------------------------
    def _admit(self, conn, request):
        if self.token is None or \
                request.headers.get("Authorization") == "Bearer " + self.token:
            return None
        self.refused += 1
        return conn.respond(401, "no\n")

    def _send(self, msg):
        with self._send_lock:
            self._conn.send(json.dumps(msg))

    def _handler(self, conn):
        hello = json.loads(conn.recv(timeout=10))
        assert hello["kind"] == "hello", hello
        self.hello = hello["data"]
        self._conn = conn
        self._send({"kind": "welcome",
                    "data": {"proto": 1, "heartbeat_s": self.heartbeat_s}})
        self._connected.set()
        with self._more:
            self._hellos += 1
            self._more.notify_all()
        threading.Thread(target=self._configure, daemon=True).start()
        try:
            for text in conn:
                self._dispatch(json.loads(text))
        except Exception:               # connection closed
            pass
        if self._conn is conn:
            self._connected.clear()

    def _configure(self):
        try:
            reply = self.command("node.configure", data=self.configure)
        except queue.Empty:             # the connection broke first
            return
        assert reply["kind"] == "ack", reply
        self.configured.set()

    def _dispatch(self, msg):
        kind = msg.get("kind")
        if kind in ("ack", "error"):
            q = self._pending.pop(msg.get("id"), None)
            if q:
                q.put(msg)
        elif kind == "heartbeat":
            self.heartbeats.put(msg)
        elif kind == "event":
            if msg["event"] == "call.incoming" and self.auto_answer and \
                    msg["data"].get("driver") != "node":
                threading.Thread(target=self.command, daemon=True,
                                 args=("call.answer",),
                                 kwargs={"call": msg["call"]}).start()
            self.events.put(msg)

    def wait_connected(self, timeout=20):
        """Until the node has connected and taken node.configure."""
        assert self._connected.wait(timeout), "the node did not connect"
        assert self.configured.wait(5), "node.configure was not acked"

    def wait_reconnected(self, times=2, timeout=20):
        """Until the node has connected for the times-th time; its hello."""
        with self._more:
            assert self._more.wait_for(lambda: self._hellos >= times, timeout), \
                "the node did not reconnect"
        return self.hello

    # -- use ---------------------------------------------------------------------
    def command(self, op, data=None, call=None, timeout=5, **target):
        """Send a command; returns the ack or error envelope. target: other
        target fields, such as room= or recording=."""
        cid = f"t-{next(self._ids)}"
        msg = {"kind": "cmd", "id": cid, "op": op, **target}
        if call:
            msg["call"] = call
        if data is not None:
            msg["data"] = data
        q = queue.Queue()
        self._pending[cid] = q
        self._send(msg)
        return q.get(timeout=timeout)

    def wait_event_any(self, pred=lambda m: True, timeout=10):
        """The next event for which pred(message) holds, whatever its name;
        events in between are dropped. None on timeout."""
        deadline = time.monotonic() + timeout
        while True:
            left = deadline - time.monotonic()
            if left <= 0:
                return None
            try:
                m = self.events.get(timeout=left)
            except queue.Empty:
                return None
            if pred(m):
                return m

    def wait_event(self, name, pred=lambda m: True, timeout=10):
        """The next event called name for which pred(message) holds; events
        in between are dropped. None on timeout."""
        deadline = time.monotonic() + timeout
        while True:
            left = deadline - time.monotonic()
            if left <= 0:
                return None
            try:
                m = self.events.get(timeout=left)
            except queue.Empty:
                return None
            if m["event"] == name and pred(m):
                return m


def account(acc_id, user, registrar=None, password="", **kw):
    """An entry of node.configure accounts."""
    a = {"account": acc_id, "user": user, "domain": "example.com",
         "registrar": registrar, "password": password}
    a.update(kw)
    return a
