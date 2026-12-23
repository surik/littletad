# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""A SIP registrar for tests: UDP, digest authentication (MD5, no qop).

    reg = Registrar(users={"alice": "secret"}, fail=[403])
    ...
    reg.wait(lambda r: r.authorized and r.expires > 0, timeout=5)

fail: status codes for the first REGISTERs, one per request, before the
normal challenge (401) and 200. expires: what the 200 grants (None: what
was asked for).
"""

import hashlib
import queue
import random
import re
import socket
import threading
import time

REALM = "test"


def _md5(s):
    return hashlib.md5(s.encode()).hexdigest()


class Register:
    """One REGISTER the registrar received."""

    def __init__(self, msg, at):
        self.msg = msg
        self.at = at
        self.user = re.search(r"sip:([^@>;]+)@", msg.get("To", "")).group(1)
        m = re.search(r";\s*expires=(\d+)", msg.get("Contact", "") or "")
        exp = m.group(1) if m else msg.get("Expires")
        self.expires = int(exp) if exp is not None else 3600
        self.authorized = False     # set when the digest was right
        self.code = None            # what the registrar answered


class Registrar:
    def __init__(self, users, fail=(), expires=None, port=0):
        self.users = dict(users)
        self.fail = list(fail)
        self.expires = expires
        self.nonce = "%016x" % random.getrandbits(64)
        self.requests = []              # every Register, in order
        self._new = queue.Queue()
        self.sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        self.sock.bind(("0.0.0.0", port))
        self.sock.settimeout(0.2)
        self.port = self.sock.getsockname()[1]
        self._stop = threading.Event()
        self._thread = threading.Thread(target=self._loop, daemon=True)
        self._thread.start()

    def close(self):
        self._stop.set()
        self._thread.join(1)
        self.sock.close()

    def _loop(self):
        from .sipua import Message
        while not self._stop.is_set():
            try:
                data, addr = self.sock.recvfrom(65535)
            except (socket.timeout, OSError):
                continue
            msg = Message(data.decode(errors="replace"))
            if msg.method != "REGISTER":
                continue
            r = Register(msg, time.monotonic())
            code, extra = self._decide(msg, r)
            r.code = code
            self.requests.append(r)
            self._new.put(r)
            self._reply(msg, addr, code, extra, r)

    def _decide(self, msg, r):
        if self.fail:
            return self.fail.pop(0), []
        auth = msg.get("Authorization")
        if not auth:
            return 401, [f'WWW-Authenticate: Digest realm="{REALM}", '
                         f'nonce="{self.nonce}", algorithm=MD5']
        f = dict(re.findall(r'(\w+)="?([^",]*)"?', auth))
        password = self.users.get(f.get("username"))
        if password is None:
            return 403, []
        ha1 = _md5(f"{f['username']}:{REALM}:{password}")
        ha2 = _md5(f"REGISTER:{f.get('uri', '')}")
        if f.get("response") != _md5(f"{ha1}:{f.get('nonce', '')}:{ha2}"):
            return 403, []
        r.authorized = True
        return 200, []

    def _reply(self, req, addr, code, extra, r):
        reasons = {200: "OK", 401: "Unauthorized", 403: "Forbidden",
                   503: "Service Unavailable"}
        to = req.get("To")
        if ";tag=" not in to:
            to += ";tag=reg%04d" % random.randrange(10000)
        lines = [f"SIP/2.0 {code} {reasons.get(code, 'Error')}"]
        lines += [f"Via: {v}" for v in req.get_all("Via")]
        lines += [f"From: {req.get('From')}", f"To: {to}",
                  f"Call-ID: {req.get('Call-ID')}", f"CSeq: {req.get('CSeq')}"]
        lines += extra
        if code == 200 and r.expires > 0:
            granted = self.expires if self.expires is not None else r.expires
            contact = re.sub(r";\s*expires=\d+", "", req.get("Contact"))
            lines += [f"Contact: {contact};expires={granted}", f"Expires: {granted}"]
        lines += ["Content-Length: 0", "", ""]
        self.sock.sendto("\r\n".join(lines).encode(), addr)

    def wait(self, pred=lambda r: True, timeout=10):
        """The next REGISTER (after those already seen by wait) matching
        pred; None on timeout."""
        deadline = time.monotonic() + timeout
        while True:
            left = deadline - time.monotonic()
            if left <= 0:
                return None
            try:
                r = self._new.get(timeout=left)
            except queue.Empty:
                return None
            if pred(r):
                return r
