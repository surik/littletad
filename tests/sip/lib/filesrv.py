# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""The control plane's side of the files (docs/protocol.md 3.5) in front of a
ControlPlane: the control channel goes through to it, sounds and recordings
are answered here. The test sees every request and can spoil the answers."""
import hashlib
import io
import math
import socket
import struct
import threading
import wave
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import unquote

PREFIX = "/v1/node/"


class Files:
    """sounds: name -> bytes, served. received: path -> bytes, of PUT.
    requests: (method, path, headers), in order. status(method, path) may
    return a status to answer with instead."""

    def __init__(self, to_port):
        self.sounds, self.received, self.requests = {}, {}, []
        self.status = lambda method, path: None
        self.halfway = lambda path: None        # half of a PUT is here
        files = self

        class Handler(BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"

            def log_message(self, *a):
                pass

            def _answer(self, code, body=b""):
                self.send_response(code)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def _asked(self):
                path = unquote(self.path).removeprefix(PREFIX)
                files.requests.append((self.command, path, self.headers))
                return path, files.status(self.command, path)

            def do_GET(self):
                if self.headers.get("Upgrade"):
                    return self._through()
                path, spoil = self._asked()
                body = files.sounds.get(path.removeprefix("sounds/"))
                if spoil or body is None:
                    return self._answer(spoil or 404)
                self._answer(200, body)

            def do_PUT(self):
                path, spoil = self._asked()
                size = int(self.headers["Content-Length"])
                body = self.rfile.read(size // 2)
                files.halfway(path)
                body += self.rfile.read(size - size // 2)
                if len(body) < size:                    # it broke off
                    self.close_connection = True
                    return
                if not spoil:
                    files.received[path] = body
                self._answer(spoil or 204)

            def _through(self):
                up = socket.create_connection(("127.0.0.1", to_port))
                up.sendall((self.raw_requestline.decode() + str(self.headers))
                           .replace("\r\n", "\n").replace("\n", "\r\n").encode())
                down = self.connection

                def pump(src, dst):
                    try:
                        while data := src.recv(65536):
                            dst.sendall(data)
                    except OSError:
                        pass
                    for s in (src, dst):
                        try:
                            s.shutdown(socket.SHUT_RDWR)
                        except OSError:
                            pass

                t = threading.Thread(target=pump, args=(up, down), daemon=True)
                t.start()
                pump(down, up)
                t.join()
                up.close()
                self.close_connection = True

        self._srv = ThreadingHTTPServer(("0.0.0.0", 0), Handler)
        self._srv.daemon_threads = True
        self.port = self._srv.server_address[1]
        threading.Thread(target=self._srv.serve_forever, daemon=True).start()

    def manifest(self):
        return [{"file": n, "sha256": hashlib.sha256(b).hexdigest(), "bytes": len(b)}
                for n, b in self.sounds.items()]

    def asked(self, path):
        return [m for m, p, _ in self.requests if p == path]

    def close(self):
        self._srv.shutdown()
        self._srv.server_close()


def tone_wav(freq, seconds=1, rate=8000):
    out = io.BytesIO()
    with wave.open(out, "wb") as w:
        w.setnchannels(1)
        w.setsampwidth(2)
        w.setframerate(rate)
        w.writeframes(b"".join(
            struct.pack("<h", int(8000 * math.sin(2 * math.pi * freq * i / rate)))
            for i in range(int(rate * seconds))))
    return out.getvalue()
