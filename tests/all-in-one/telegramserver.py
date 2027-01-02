# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""Telegram for the stack test, on port 8081: a bot whose token is TOKEN, and
what people do and see in their chats (POST /do with an update, GET /chats).
Prints nothing."""
import email
import http.server
import json
import signal
import sys
import threading

TOKEN = "123456789:AAtesttesttesttesttesttesttesttest"
updates, messages, lock = [], {}, threading.Condition()


def fields(headers, body):
    """The parameters of a method, and the file that came with them."""
    kind = headers["Content-Type"]
    if kind.startswith("application/json"):
        return json.loads(body), b""
    out, file = {}, b""
    for p in email.message_from_bytes(b"Content-Type: " + kind.encode() + b"\r\n\r\n" + body).get_payload():
        name, data = p.get_param("name", header="content-disposition"), p.get_payload(decode=True)
        if p.get_filename():
            file = data
        else:
            out[name] = data.decode()
    out["reply_markup"] = json.loads(out["reply_markup"])
    return out, file


def call(method, p, file):
    if method == "getMe":
        return {"id": 123456789, "username": "my_tad_bot"}
    if method == "getWebhookInfo":
        return {"url": ""}
    if method == "getUpdates":
        lock.wait_for(lambda: any(u["update_id"] >= p["offset"] for u in updates), p["timeout"])
        return [u for u in updates if u["update_id"] >= p["offset"]]
    if method in ("sendVoice", "sendMessage"):
        i = len(messages) + 1
        messages[i] = {"id": i, "chat": p["chat_id"], "text": p.get("caption") or p.get("text"), "length": p.get("duration"),
                       "buttons": p.get("reply_markup"), "voice": file.hex(), "deleted": False}
        return {"message_id": i, "chat": {"id": int(p["chat_id"])}}
    if method == "editMessageCaption":
        messages[p["message_id"]].update(text=p["caption"], buttons=p["reply_markup"])
    if method == "deleteMessage":
        messages[p["message_id"]]["deleted"] = True
    return True


class HTTP(http.server.BaseHTTPRequestHandler):
    def reply(self, code, v):
        self.send_response(code)
        self.end_headers()
        self.wfile.write(json.dumps(v).encode())

    def do_GET(self):
        with lock:
            self.reply(200, list(messages.values()))

    def do_POST(self):
        body = self.rfile.read(int(self.headers["Content-Length"]))
        if self.path == "/do":
            with lock:
                updates.append({"update_id": len(updates) + 1, **json.loads(body)})
                lock.notify_all()
            return self.reply(200, {})
        bot, method = self.path.split("/")[1:]
        if bot != "bot" + TOKEN:
            return self.reply(401, {"ok": False, "error_code": 401, "description": "Unauthorized"})
        p, file = fields(self.headers, body)
        with lock:
            result = call(method, p, file)
        try:
            self.reply(200, {"ok": True, "result": result})
        except OSError:     # nobody waits for it any more
            pass

    def log_message(self, *args):
        pass


signal.signal(signal.SIGTERM, lambda *_: sys.exit(0))
if __name__ == "__main__":
    server = http.server.ThreadingHTTPServer(("", 8081), HTTP)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    threading.Event().wait()
