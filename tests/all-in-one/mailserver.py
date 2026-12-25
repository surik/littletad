# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""A mail server for the stack test: takes every mail on port 2525, without
TLS, and gives them as a JSON list over HTTP on port 8025. Prints nothing."""
import http.server
import json
import signal
import socketserver
import sys
import threading

mails = []


class SMTP(socketserver.StreamRequestHandler):
    def say(self, line):
        self.wfile.write(line.encode() + b"\r\n")

    def handle(self):
        self.say("220 test")
        to = []
        while line := self.rfile.readline():
            verb = line[:4].upper()
            if verb == b"RCPT":
                to.append(line.decode().split("<")[1].split(">")[0])
            if verb == b"DATA":
                self.say("354 go")
                body = b""
                while (line := self.rfile.readline()) not in (b".\r\n", b""):
                    body += line[1:] if line.startswith(b".") else line
                mails.append({"to": to, "mail": body.decode()})
                to = []
            if verb == b"QUIT":
                self.say("221 bye")
                return
            self.say("250 ok")


class HTTP(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200)
        self.end_headers()
        self.wfile.write(json.dumps(mails).encode())

    def log_message(self, *args):
        pass


signal.signal(signal.SIGTERM, lambda *_: sys.exit(0))
for port, handler in (2525, SMTP), (8025, HTTP):
    server = socketserver.ThreadingTCPServer(("", port), handler)
    server.daemon_threads = True
    threading.Thread(target=server.serve_forever, daemon=True).start()
threading.Event().wait()
