# A node on another machine

Status: built. The protocol is in [protocol.md](protocol.md), 2.1 and 3.5; how to set it
up is in [deploy/all-in-one](../deploy/all-in-one/README.md#a-node-on-another-machine).
This page says why it is as it is. Tested with containers that share nothing, and tried
with a real server and a Mac at home.

## What it is for

The node stands at home next to the router, the control plane on a
server; or one control plane for nodes in several places. Calls and sound stay between the
node and the provider, as now.

Before step 1 this worked half: accounts, scenarios and rooms reach the node, calls are
on the page. Missing:

1. **The channel is not encrypted.** SIP passwords and room PINs go through it, so
   it needs a VPN.
2. **Sounds of your own** do not reach the node. They are in a folder both share.
3. **Messages and recordings of rooms** do not leave the node, for the same reason.

## What stays as it is

- The node connects, the control plane never does: nothing has to be opened at home
  for it.
- On one machine nothing changes: no TLS, no copies, the shared folders.
- Calls go on when the control plane is away.

## 1. The channel

`TAD_CONTROL_URL=wss://pbx.example.org/v1/node`. The node checks the certificate
and the name in it, against the CAs of the system or `TAD_CONTROL_CA=FILE` for one of
your own. There is no switch to turn the check off.

Caddy, which has the certificate already, lets `/v1/node` through only with
`WEB_NODES=1`. The page's password does not apply there; the node's token does.

**Tokens become a must** for a node that comes through the proxy: whoever has the token gets
the SIP passwords. Without tokens set, the control plane refuses such a connection,
so `WEB_NODES=1` alone opens nothing. A token is for one node. It goes into the header
`Authorization: Bearer …` and is checked, in constant time, before the connection is
upgraded; `hello.token` stays for nodes of today. Of a token made on the page (step 4) the
control plane keeps only its SHA-256.

In the node: libcurl makes the connection (TCP, TLS, certificate), the
WebSocket code we have runs on top of it. Tried out on 1 January 2027 with libcurl 8.14
of Debian 13, Caddy and our control plane: the upgrade goes through; a certificate of an
unknown CA and one for another name are refused. HTTP/1.1 has to be asked for, or
HTTP/2 is agreed on and there is no WebSocket. The image grows by 17 MB (107 to 124,
with the CA certificates). libcurl is under the curl license, which is like MIT but not on
the list in the README, so it got a row and a word there.

## 2. Files

`TAD_FILES=remote` on the node says that it shares no folders; `shared` is the
default. `hello` says it (`"files": "remote"`), so the control plane knows.

Files go over HTTP, next to the channel and with the same token, not through the WebSocket:
an hour in a room is 58 MB, and a command to hang up must not wait behind it.

| | |
|---|---|
| `GET /v1/node/sounds/<name>` | a sound of yours |
| `PUT /v1/node/recordings/<path>` | a message or a recording, as it lies in the node's folder |

### Sounds: to the node, before they are needed

`node.configure` gets the list, and is sent again when a sound changes:

```json
"sounds": [{"file": "greeting.wav", "sha256": "…", "bytes": 84044}]
```

(This replaces `sounds.dir` of the draft, which was never built.) The node
loads what is missing or different into a folder of its own, checks the sum, then
puts it in place at once. What is no longer listed it deletes there. A call never waits
for a download: until a sound is there, callers hear the old one, or the
one that came with the node. Files somebody put into the node's own `sounds` folder by hand
win, and are never touched.

If something cannot be loaded, the event `node.sounds` names it, and the page
says so.

### Messages and recordings: from the node, until they have arrived

The folder is the queue. A recording that is complete has its JSON file; the node
sends the WAV, then the JSON, and deletes its copy only after the control plane has
said that both are on its disk. After a restart or a time without
connection it goes on with what is there, the oldest first, and tries again after 10 s,
then less often, at least every 5 minutes.

- Sending the same one twice changes nothing. One that has other content under the same
  name is refused and stays on the node.
- The control plane takes a name only if it is `voicemail/<mailbox>/<id>` or
  `rooms/<room>/<id>`, puts it under the folder of **this** node, and checks that it is a WAV
  file of the length announced. 200 MB at most, about 3.5 hours.
- So that sending does not spoil the sound of a call at home: one file at a time, and no faster
  than 1 Mbit/s while there are calls.
- `heartbeat` says how many wait. The page shows it under Nodes: "2 recordings not
  here yet".

**Full mailboxes.** The node counts the messages in its folder, which is then empty. So the
control plane tells it how many there are (`node.mailboxes`, after connecting and
when a number changes), and the node adds those still waiting.

Mail, playing, downloading and `MESSAGES_DAYS` then work without any change: for the
control plane the files lie where they always did.

## 3. Setting it up

"Add node…" under Nodes: a name, and the page shows, once, a file `compose.yaml` and a
`.env` with address and token for the machine at home. "New token…" replaces a lost one;
the old one stops working at once, and the node is disconnected. Its calls go on. This
needs the page's password, and HTTPS: without `WEB_NODES=1` there is no button.

Of the token the accounts file has only the SHA-256. A node that has one needs it
everywhere; the node of the stack itself, which has none, is still let in on the
stack's network, and only there. The page changes only nodes that were added on it.

## Steps, each useful by itself

| | | Checked by |
|---|---|---|
| 1 | `wss://`, tokens, `WEB_NODES` | SIP suite through TLS; wrong CA, name and token |
| 2 | sounds | change, delete, broken download, no connection |
| 3 | recordings | connection cut while sending, restart, full disk, full mailbox |
| 4 | "Add node…", compose file for a node, documentation | a stack of two machines' worth of containers that share nothing |

## Not in this

- Callers of two nodes in one room.
- Updating nodes from the page.
- Several control planes for one node.

## Decided

1. **Does the node keep a copy after sending?** No. One place for
   callers' voices, and deleting on the page means deleted.
2. **libcurl, 17 MB more**, or OpenSSL by itself, which is in the image already? libcurl. By hand we
   would write checking of names, proxies and uploads ourselves, where mistakes are
   security holes.
3. **Does a deployment with settings from a repository** (view only) get tokens from the
   environment (`TAD_CONTROL_TOKENS`, as today)? Yes, both ways.
