# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""A small SIP user agent (UDP; TcpUA: TCP) for black-box tests of tad-node.

Only what the tests need: outgoing INVITE with SDP, in-dialog requests,
automatic answers to requests from the server (BYE, INFO, REFER, ...),
and incoming INVITEs (the server's outgoing legs), answered per user.
"""

import queue
import random
import re
import socket
import threading
import time

from .rtp import RtpStream, PT_EVENT, PT_PCMA


def _rand():
    return "%08x" % random.getrandbits(32)


class Message:
    def __init__(self, raw: str):
        head, _, self.body = raw.partition("\r\n\r\n")
        lines = head.split("\r\n")
        self.first = lines[0]
        self.headers = []
        for line in lines[1:]:
            if ":" in line:
                k, v = line.split(":", 1)
                self.headers.append((k.strip(), v.strip()))
        if self.first.startswith("SIP/2.0"):
            self.code = int(self.first.split(" ", 2)[1])
            self.method = None
        else:
            self.code = None
            self.method = self.first.split(" ", 1)[0]

    COMPACT = {"v": "via", "f": "from", "t": "to", "i": "call-id",
               "m": "contact", "l": "content-length", "c": "content-type",
               "r": "refer-to"}

    def get_all(self, name):
        name = name.lower()
        return [v for k, v in self.headers
                if k.lower() == name or self.COMPACT.get(k.lower()) == name]

    def get(self, name, default=None):
        vals = self.get_all(name)
        return vals[0] if vals else default

    @property
    def cseq(self):
        num, method = self.get("CSeq").split()
        return int(num), method

    def tag(self, header):
        m = re.search(r";\s*tag=([^;>\s]+)", self.get(header, ""))
        return m.group(1) if m else None


class UA:
    def __init__(self, server_host, server_port=5060, local_port=0):
        self.server = (socket.gethostbyname(server_host), server_port)
        probe = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        probe.connect(self.server)
        self.ip = probe.getsockname()[0]
        probe.close()
        self.sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        self.sock.bind((self.ip, local_port))
        self.sock.settimeout(0.2)
        self.port = self.sock.getsockname()[1]
        self.via = f"{self.ip}:{self.port};rport"   # what our Via says
        self.calls = {}                    # Call-ID -> Call
        self.responses = queue.Queue()     # responses to out-of-dialog requests
        self.incoming = queue.Queue()      # answered incoming calls
        self.invites = queue.Queue()       # every new INVITE received
        self.answer = {}                   # user -> final code for new INVITEs
                                           # (200); 180: ring, never answer
        self.answer_codecs = ""            # more rtpmap lines for our answers
        self.ringing = {}                  # Call-ID -> (INVITE, To) of those
        self.cancelled = queue.Queue()     # CANCELs received for them
        self._stop = threading.Event()
        self._thread = threading.Thread(target=self._recv_loop, daemon=True)
        self._thread.start()

    def close(self):
        for call in list(self.calls.values()):
            call.close()
        self._stop.set()
        self._thread.join(1)
        self.sock.close()

    # -- transport ---------------------------------------------------------
    def send(self, text: str, addr=None):
        self.sock.sendto(text.encode(), addr or self.server)

    def _recv_loop(self):
        while not self._stop.is_set():
            try:
                data, addr = self.sock.recvfrom(65535)
            except (socket.timeout, OSError):
                continue
            self._message(data, addr)

    def _message(self, data, addr):
        msg = Message(data.decode(errors="replace"))
        call = self.calls.get(msg.get("Call-ID"))
        if msg.code is not None:
            (call.responses if call else self.responses).put(msg)
        else:
            self._answer_request(msg, call, addr)

    def _answer_request(self, req, call, addr):
        code, reason = {"REFER": (202, "Accepted")}.get(req.method, (200, "OK"))
        if req.method == "ACK":
            return
        if req.method == "INVITE" and call is None:
            self._new_invite(req, addr)
            return
        if req.method == "CANCEL" and req.get("Call-ID") in self.ringing:
            invite, to = self.ringing.pop(req.get("Call-ID"))
            self._plain(req, req.get("To"), 200, "OK", addr)
            self._plain(invite, to, 487, "Request Terminated", addr)
            self.cancelled.put(req)
            return
        if call is None and req.method not in ("OPTIONS",):
            code, reason = 481, "Call/Transaction Does Not Exist"
        to = req.get("To")
        if call and ";tag=" not in to:
            to += ";tag=" + call.local_tag
        lines = [f"SIP/2.0 {code} {reason}"]
        lines += [f"Via: {v}" for v in req.get_all("Via")]
        lines += [f"From: {req.get('From')}", f"To: {to}",
                  f"Call-ID: {req.get('Call-ID')}", f"CSeq: {req.get('CSeq')}"]
        body = ""
        if req.method == "INVITE" and call:      # re-INVITE: keep our SDP
            body = call.sdp()
            lines += [f"Contact: <sip:tester@{self.ip}:{self.port}>",
                      "Content-Type: application/sdp"]
        lines += [f"Content-Length: {len(body)}", "", body]
        self.send("\r\n".join(lines), addr)
        if call:
            call.requests.put(req)
            if req.method == "BYE":
                call.close()

    def _plain(self, req, to, code, reason, addr):
        """A response without a body."""
        lines = [f"SIP/2.0 {code} {reason}"]
        lines += [f"Via: {v}" for v in req.get_all("Via")]
        lines += [f"From: {req.get('From')}", f"To: {to}",
                  f"Call-ID: {req.get('Call-ID')}", f"CSeq: {req.get('CSeq')}",
                  "Content-Length: 0", "", ""]
        self.send("\r\n".join(lines), addr)

    def _new_invite(self, req, addr):
        """A call from the server: answer with self.answer[user] (200).
        An offer of anything but one audio stream gets 488, as from home
        routers."""
        self.invites.put(req)
        if re.findall(r"^m=(\w+)", req.body, re.M) != ["audio"]:
            self._plain(req, req.get("To") + ";tag=" + _rand(), 488,
                        "Not Acceptable Here", addr)
            return
        user = req.first.split()[1].split(":", 1)[1].split("@", 1)[0]
        code = self.answer.get(user, 200)
        if code == 180:
            to = req.get("To") + ";tag=" + _rand()
            self.ringing[req.get("Call-ID")] = (req, to)
            self._plain(req, to, 180, "Ringing", addr)
            return
        call = Call(self, user, {}, rtp=(code == 200))
        self.calls.pop(call.call_id, None)
        call.call_id = req.get("Call-ID")
        call.remote_tag = req.tag("From")
        call.to_uri = re.search(r"<([^>]+)>|(sips?:[^;\s]+)",
                                req.get("From")).group(0).strip("<>")
        m = re.search(r"<([^>]+)>", req.get("Contact", ""))
        call.target = m.group(1) if m else call.to_uri
        call.cseq = 100
        call.invite_request = req
        to = req.get("To") + ";tag=" + call.local_tag
        lines = [f"SIP/2.0 {code} {'OK' if code == 200 else 'Busy Here'}"]
        lines += [f"Via: {v}" for v in req.get_all("Via")]
        lines += [f"From: {req.get('From')}", f"To: {to}",
                  f"Call-ID: {call.call_id}", f"CSeq: {req.get('CSeq')}"]
        body = ""
        if code == 200:
            body = call.sdp()
            for pt, name in re.findall(r"(\d+) (\S+)", self.answer_codecs):
                body = re.sub(r"(m=audio .*)", rf"\1 {pt}", body)
                body = body + f"a=rtpmap:{pt} {name}\n"
            lines += ["Allow: INVITE, ACK, CANCEL, BYE, UPDATE"]
            lines += [f"Contact: <sip:{user}@{self.ip}:{self.port}>",
                      "Content-Type: application/sdp"]
        lines += [f"Content-Length: {len(body)}", "", body]
        self.send("\r\n".join(lines), addr)
        if code != 200:
            call.close()
            return
        call.final = _Answered()
        self.calls[call.call_id] = call
        call.rtp.start(Call.parse_sdp(req.body))
        self.incoming.put(call)

    # -- requests ------------------------------------------------------------
    def build(self, method, ruri, call_id, from_tag, cseq, to_uri,
              to_tag=None, headers=None, body="", ctype=None, branch=None,
              cseq_method=None):
        lines = [f"{method} {ruri} SIP/2.0",
                 f"Via: SIP/2.0/UDP {self.via};branch={branch or 'z9hG4bK' + _rand()}",
                 "Max-Forwards: 70",
                 f"From: <sip:tester@{self.ip}:{self.port}>;tag={from_tag}",
                 f"To: <{to_uri}>" + (f";tag={to_tag}" if to_tag else ""),
                 f"Call-ID: {call_id}",
                 f"CSeq: {cseq} {cseq_method or method}",
                 f"Contact: <sip:tester@{self.ip}:{self.port}>"]
        for k, v in (headers or {}).items():
            lines.append(f"{k}: {v}")
        if ctype:
            lines.append(f"Content-Type: {ctype}")
        body = body.replace("\r\n", "\n").replace("\n", "\r\n")
        lines += [f"Content-Length: {len(body.encode())}", "", body]
        return "\r\n".join(lines)

    def options(self, user="test", timeout=3):
        self.send(self.build("OPTIONS", f"sip:{user}@{self.server[0]}", _rand(),
                             _rand(), 1, f"sip:{user}@{self.server[0]}"))
        return self.responses.get(timeout=timeout)

    def call(self, user, headers=None, **kw):
        return Call(self, user, headers or {}, **kw)


class TcpUA(UA):
    """A caller over one TCP connection. Its Contact is a port it listens on
    (listen=True), or one where nobody can reach it: it is behind NAT."""

    def __init__(self, server_host, server_port=5060, listen=False):
        self.conn = socket.create_connection((server_host, server_port), 5)
        self.listener = None
        self.accepted = 0                  # connections the server opened
        super().__init__(server_host, server_port)
        self.port = 9                      # nobody listens there
        if listen:
            self.listener = socket.create_server((self.ip, 0))
            self.port = self.listener.getsockname()[1]
            threading.Thread(target=self._accept, daemon=True).start()
        self.via = f"{self.ip}:{self.port};rport"

    def _accept(self):
        while True:
            try:
                conn, _ = self.listener.accept()
            except OSError:
                return
            self.accepted += 1
            threading.Thread(target=self._read, args=(conn,), daemon=True).start()

    def close(self):
        super().close()
        self.drop()
        if self.listener:
            self.listener.close()

    def drop(self):
        """Close the connection the caller opened."""
        try:
            self.conn.shutdown(socket.SHUT_RDWR)
        except OSError:
            pass
        self.conn.close()

    def build(self, *args, **kw):
        text = super().build(*args, **kw)
        own = f"<sip:tester@{self.ip}:{self.port}>"
        return (text.replace("Via: SIP/2.0/UDP", "Via: SIP/2.0/TCP", 1)
                .replace(f"Contact: {own}", f"Contact: {own[:-1]};transport=tcp>", 1))

    def send(self, text, addr=None):
        # responses go back on the connection the request came on (addr)
        (addr if isinstance(addr, socket.socket) else self.conn).sendall(text.encode())

    def _recv_loop(self):
        self._read(self.conn)

    def _read(self, conn):
        buf = b""
        while not self._stop.is_set():
            try:
                data = conn.recv(65535)
            except socket.timeout:
                continue
            except OSError:
                return
            if not data:
                return
            buf += data
            while b"\r\n\r\n" in buf:
                buf = buf.lstrip(b"\r\n")
                head = buf.partition(b"\r\n\r\n")[0]
                m = re.search(rb"(?im)^(?:content-length|l)\s*:\s*(\d+)", head)
                end = len(head) + 4 + (int(m.group(1)) if m else 0)
                if len(buf) < end:
                    break
                self._message(buf[:end], conn)
                buf = buf[end:]


class _Answered:
    code = 200


class Call:
    """One outgoing call to the server, with an RTP stream."""

    def __init__(self, ua, user, headers, rtp=True):
        self.ua = ua
        self.user = user
        self.headers = headers
        self.call_id = _rand() + "@test"
        self.local_tag = _rand()
        self.remote_tag = None
        self.cseq = 0
        self.to_uri = f"sip:{user}@{ua.server[0]}"
        self.target = f"sip:{user}@{ua.server[0]}:{ua.server[1]}"
        self.responses = queue.Queue()
        self.requests = queue.Queue()
        self.rtp = RtpStream(ua.ip) if rtp else None
        self.provisional = []
        self.final = None
        self.closed = False
        ua.calls[self.call_id] = self

    # -- SDP ---------------------------------------------------------------
    def sdp(self):
        port = self.rtp.port if self.rtp else 9
        ip = self.ua.ip
        return (f"v=0\no=- 1 1 IN IP4 {ip}\ns=-\nc=IN IP4 {ip}\nt=0 0\n"
                f"m=audio {port} RTP/AVP {PT_PCMA} {PT_EVENT}\n"
                f"a=rtpmap:{PT_PCMA} PCMA/8000\n"
                f"a=rtpmap:{PT_EVENT} telephone-event/8000\n"
                f"a=fmtp:{PT_EVENT} 0-16\na=ptime:20\na=sendrecv\n")

    @staticmethod
    def parse_sdp(body):
        ip = re.search(r"^c=IN IP4 (\S+)", body, re.M).group(1)
        port = int(re.search(r"^m=audio (\d+)", body, re.M).group(1))
        return ip, port

    # -- dialog ------------------------------------------------------------
    def invite(self, timeout=10):
        """Send INVITE, wait for the final response, ACK it. Returns the code."""
        self.send_invite()
        return self.wait_final(timeout)

    def send_invite(self):
        """Send the INVITE only; then wait_final() (or cancel() first)."""
        self.cseq += 1
        self.invite_branch = "z9hG4bK" + _rand()
        self.ua.send(self.ua.build("INVITE", self.target, self.call_id,
                                   self.local_tag, self.cseq, self.to_uri,
                                   headers=self.headers, body=self.sdp(),
                                   ctype="application/sdp",
                                   branch=self.invite_branch))

    def wait_provisional(self, code, timeout=5):
        """Wait until the INVITE got a provisional response with code."""
        deadline = time.monotonic() + timeout
        while code not in self.provisional:
            resp = self.responses.get(timeout=max(0.1, deadline - time.monotonic()))
            if resp.cseq[1] == "INVITE" and resp.code < 200:
                self.provisional.append(resp.code)
            elif resp.cseq[1] == "INVITE":
                self.responses.put(resp)      # final: leave it for wait_final
                return False
        return True

    def cancel(self, timeout=5):
        """CANCEL the pending INVITE; returns the CANCEL's final code.
        wait_final() then gets the INVITE's 487."""
        self.ua.send(self.ua.build("CANCEL", self.target, self.call_id,
                                   self.local_tag, self.cseq, self.to_uri,
                                   branch=self.invite_branch))
        deadline = time.monotonic() + timeout
        while True:
            resp = self.responses.get(timeout=max(0.1, deadline - time.monotonic()))
            if resp.cseq == (self.cseq, "CANCEL"):
                return resp.code
            self.responses.put(resp)
            time.sleep(0.02)

    def wait_final(self, timeout=10):
        deadline = time.monotonic() + timeout
        while True:
            resp = self.responses.get(timeout=max(0.1, deadline - time.monotonic()))
            if resp.cseq[1] != "INVITE":
                continue
            if resp.code < 200:
                self.provisional.append(resp.code)
                continue
            self.final = resp
            break
        self.remote_tag = resp.tag("To")
        if 200 <= resp.code < 300:
            m = re.search(r"<([^>]+)>", resp.get("Contact", ""))
            if m:
                self.target = m.group(1)
            ack_cseq = self.cseq
            self.ua.send(self.ua.build("ACK", self.target, self.call_id,
                                       self.local_tag, ack_cseq, self.to_uri,
                                       to_tag=self.remote_tag))
            if self.rtp:
                self.rtp.start(self.parse_sdp(resp.body))
        else:
            # ACK for non-2xx is part of the INVITE transaction
            self.ua.send(self.ua.build("ACK", self.target, self.call_id,
                                       self.local_tag, self.cseq, self.to_uri,
                                       to_tag=self.remote_tag))
            self.close()
        return resp.code

    def request(self, method, body="", ctype=None, timeout=5):
        self.cseq += 1
        self.ua.send(self.ua.build(method, self.target, self.call_id,
                                   self.local_tag, self.cseq, self.to_uri,
                                   to_tag=self.remote_tag, body=body, ctype=ctype))
        deadline = time.monotonic() + timeout
        while True:
            resp = self.responses.get(timeout=max(0.1, deadline - time.monotonic()))
            if resp.cseq == (self.cseq, method) and resp.code >= 200:
                return resp.code

    def send_info_dtmf(self, digits, gap=0.2):
        for d in digits:
            code = self.request("INFO", f"Signal={d}\nDuration=160\n",
                                "application/dtmf-relay")
            assert code == 200, f"INFO {d} -> {code}"
            time.sleep(gap)

    def wait_request(self, method, timeout):
        """Wait for a request from the server; None on timeout."""
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            try:
                req = self.requests.get(timeout=deadline - time.monotonic())
            except queue.Empty:
                return None
            if req.method == method:
                return req
        return None

    def hangup(self):
        if not self.closed and self.final and 200 <= self.final.code < 300:
            try:
                self.request("BYE", timeout=3)
            except queue.Empty:
                pass
        self.close()

    def close(self):
        if self.closed:
            return
        self.closed = True
        if self.rtp:
            self.rtp.stop()
        self.ua.calls.pop(self.call_id, None)
