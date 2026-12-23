# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""The network between a node and its control plane, for tests that break
it: a TCP relay the node connects through.

    link = Link(cp.port)
    link.cut()       # connections are reset and new ones refused at once
    link.freeze()    # nothing passes and nobody is told: a dead network
    link.restore()
"""

import socket
import struct
import threading


class Link:
    def __init__(self, port):
        self._to = port
        self._mode = "up"
        self._lock = threading.Lock()
        self._pairs = []
        self._srv = socket.create_server(("0.0.0.0", 0))
        self.port = self._srv.getsockname()[1]
        threading.Thread(target=self._accept, daemon=True).start()

    def _accept(self):
        while True:
            try:
                a, _ = self._srv.accept()
            except OSError:
                return
            with self._lock:
                if self._mode == "cut":
                    self._reset(a)
                    continue
                if self._mode == "frozen":      # taken, but nobody answers
                    self._pairs.append((a,))
                    continue
                b = socket.create_connection(("127.0.0.1", self._to))
                self._pairs.append((a, b))
            for src, dst in ((a, b), (b, a)):
                threading.Thread(target=self._pump, args=(src, dst),
                                 daemon=True).start()

    def _pump(self, src, dst):
        try:
            while data := src.recv(65536):
                if self._mode != "frozen":
                    dst.sendall(data)
        except OSError:
            pass
        if self._mode != "frozen":
            for s in (src, dst):
                try:
                    s.shutdown(socket.SHUT_RDWR)
                except OSError:
                    pass

    @staticmethod
    def _reset(s):
        try:
            s.setsockopt(socket.SOL_SOCKET, socket.SO_LINGER, struct.pack("ii", 1, 0))
            s.shutdown(socket.SHUT_RDWR)
        except OSError:
            pass
        s.close()

    def _set(self, mode, drop):
        with self._lock:
            self._mode = mode
            if drop:
                for pair in self._pairs:
                    for s in pair:
                        self._reset(s)
                self._pairs = []

    def cut(self):
        self._set("cut", True)

    def freeze(self):
        self._set("frozen", False)

    def restore(self):
        self._set("up", True)

    def close(self):
        self._set("cut", True)
        self._srv.close()
