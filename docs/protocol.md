# Node control protocol, version 1 (draft)

How a LittleTAD media node (`tad-node`) and the control plane (`tad-control`) talk to each other.
The control plane sends the node its SIP accounts, each with the scenario
of its calls ([scenario.md](scenario.md)); the node runs the calls by
those scenarios and reports what happens on them, so a call goes on when
the control plane is away. For special cases the control plane can drive
the calls of an account itself, step by step, with the media primitives
of section 4.3. The node knows nothing about customers, tariffs or
billing.

Status: draft. What the node implements so far is in section 9. It is the
inside of LittleTAD, not a promise to other programs: it may change with any
release, so the node and the control plane should be of the same version.

Two channels:

- **Control channel**: one WebSocket per node, JSON text frames. Commands,
  replies, events and node management.
- **Media streams**: one WebSocket per audio stream, opened by the node to a
  URL given in `stream.start`. The wire format is compatible with Twilio
  Media Streams, so existing voice agent frameworks can be used as they are.
  Audio never goes over the control channel.

## 1. Deployment assumptions (v1)

- One customer = one node (a container). Nodes are isolated from each other;
  there are no calls between nodes.
- Inbound calls reach a node only through its own SIP registrations at the
  customer's SIP provider. The control plane tells the node what to
  register.
- The control channel is plain `ws://` in a private network, and `wss://`
  (TLS) everywhere else: passwords of SIP accounts go through it. The messages
  are the same.
- One control plane endpoint per node. Several control plane instances
  behind a load balancer are a later concern: the node sticks to the
  connection it has.

## 2. Control channel

### 2.1 Connection

The node connects; the control plane never connects to the node.

- URL: from the environment, `TAD_CONTROL_URL`, for example
  `ws://control:8080/v1/node` or `wss://pbx.example.org/v1/node`. With `wss://`
  the node checks the server's certificate and the name in it, against the
  CAs of the system or those in `TAD_CONTROL_CA`; it cannot be told not to.
- Token: `Authorization: Bearer TOKEN` in the request, if the node has one.
  The control plane answers 401 to a token it does not know, before there is a
  connection. A request that came through a proxy (it has `X-Forwarded-For`
  or the like) has to have one: 401 without, and 403 if the control plane
  has no tokens set. Without a proxy it may be left out; `hello` has it
  too, and there it has to be the one of that `node_id`. A proxy in front of
  the control plane must set one of these headers.
- WebSocket subprotocol: `tad-control.1` (`Sec-WebSocket-Protocol`).
- One JSON object per text frame, UTF-8. Binary frames are not used and
  close the connection with 1003.
- Liveness: WebSocket ping every `heartbeat_s` seconds from both sides; a
  side that hears nothing (no frame, no pong) for `3 × heartbeat_s` drops
  the connection.
- Reconnect: on any loss the node reconnects with exponential backoff,
  0.5 s doubling up to 10 s, with ±20% jitter. Calls keep running while the
  channel is down (see 2.8).

Close codes used by the control plane:

| Code | Meaning | Node does |
|---|---|---|
| 4001, and HTTP 401 | bad `node_id` or token | logs an error and stops reconnecting until it is restarted; goes on with the accounts it has, as in 2.8 |
| 4002 | protocol version not supported | same as 4001 |
| 4003 | another connection with the same `node_id` took over | stops reconnecting |
| 1001 | control plane going away (restart) | reconnects |

### 2.2 Envelope

A message is an envelope; everything specific to an operation or event is
in `data`.

```json
{"kind": "cmd", "id": "c-41", "op": "call.play", "call": "0193b6e2-…",
 "data": {"files": ["welcome.wav"], "tag": "greeting"}}
```

| `kind` | Direction | Purpose |
|---|---|---|
| `hello` | node → cp | first message after connecting |
| `welcome` | cp → node | reply to `hello` |
| `cmd` | cp → node | a command |
| `ack` | node → cp | the command was accepted |
| `error` | node → cp | the command was refused |
| `event` | node → cp | something happened |
| `heartbeat` | node → cp | load report |

Envelope fields (the only fields allowed at the top level):

| Field | In | Meaning |
|---|---|---|
| `kind` | all | see above |
| `id` | `cmd`, `ack`, `error` | command id, chosen by the control plane, unique per connection; echoed in `ack` / `error` |
| `op` | `cmd` | operation name |
| `event` | `event` | event name |
| `seq` | `event` | per connection, starts at 1; makes loss visible in logs |
| `ts` | `event`, `heartbeat` | milliseconds since the Unix epoch, node clock |
| target id | `cmd`, `event` | the object the message is about, see below |
| `data` | all | everything else; an object, omitted when empty |

### 2.3 Names and targets

Every `op` and `event` is `<object>.<action>`:

- the object is one of `node`, `account`, `call`, `room`, `recording`,
  `stream`;
- the action is a verb for commands (`call.answer`) and a past participle or
  noun for events (`call.answered`, `call.dtmf`);
- exactly two levels: compound actions use an underscore
  (`call.play_stop`, not `call.play.stop`).

The object in the name decides the target field: a `call.*` message carries
the call id in a top-level `call`, `room.*` in `room`, `recording.*` in
`recording`, `stream.*` in `stream`, `account.*` in `account`. `node.*`
messages have no target: the connection is the node. Ids of other objects
that a message refers to (the room a call joins, the call a stream comes
from) are in `data`.

Ids:

- `call`: a UUIDv7 made by the node when the call arrives or is made. pjsua call
  numbers are reused and never leave the node.
- `room`, `recording`, `stream`, `account`: chosen by the control plane.
  Rooms are local to the node.

### 2.4 Rules for both sides

- Unknown fields are ignored, in the envelope and in `data`. New optional
  fields do not change the protocol version.
- An unknown `kind` is ignored and logged. An unknown `op` gets an `error`
  with `unknown_op`.
- All strings are UTF-8; SIP URIs are passed as they are.

### 2.5 Handshake

```json
{"kind": "hello",
 "data": {"proto": 1, "node_id": "n-7f3a", "token": "…", "version": "0.10.0",
          "files": "shared",
          "capacity": {"max_calls": 200},
          "calls": [{"call": "0193b6e2-…", "account": "acc-1", "driver": "node",
                     "state": "active", "from": "<sip:anna@example.com>",
                     "created_at": 1765720000123, "answered_at": 1765720001000,
                     "room": "weekly-sync", "role": "speaker", "muted": false,
                     "block": "room", "block_type": "room"}]}}
```

- `node_id` and `token` come from the environment (`TAD_NODE_ID`,
  `TAD_NODE_TOKEN`), set when the node is deployed.
- `files`: `remote` if the node shares no directories with the control plane
  (3.5), else `shared`, as when it is missing.
- `calls`: calls alive on the node right now. Empty after a fresh start;
  after a reconnect it lets the control plane resync its state. A call has
  what `call.incoming` said of it (`line`, `called`, `caller`, `ext`, `from`,
  `remote`), its times and where it is now (`room`, `block`); a call the node
  made has `uri` and `invited_to`, the room it is for.

```json
{"kind": "welcome", "data": {"proto": 1, "heartbeat_s": 10}}
```

Right after `welcome` the control plane sends `node.configure` (3.1). Until
the first configuration is applied the node has no SIP accounts and takes
no calls. After a reconnect the node keeps its current configuration until
a new one arrives.

### 2.6 Commands and replies

```json
{"kind": "ack", "id": "c-41"}
{"kind": "error", "id": "c-41", "data": {"code": "no_such_call", "message": "call ended"}}
```

- Every command gets exactly one `ack` or `error`.
- `ack` means "accepted and started", not "finished". Completion, if it
  matters, comes as an event (`call.play_done`, `call.dial_answered`, …).
- Commands for one call are executed in the order they arrive.
- The node replies within 1 s in practice; the control plane treats 5 s
  without a reply as a lost command.

Error codes:

| Code | Meaning |
|---|---|
| `bad_request` | missing or malformed field |
| `unknown_op` | the node does not know this `op` |
| `no_such_call` | the call does not exist (any more) |
| `no_such_room` | the room does not exist |
| `invalid_state` | not possible in the call's current state (e.g. `call.play` before `call.answer`/`call.progress`) |
| `not_found` | a file or account does not exist |
| `forbidden` | refused by node policy (e.g. `call.dial` to a destination outside `dial_allow`) |
| `busy` | out of capacity (calls, streams, recordings) |
| `draining` | the node is draining and takes no new work of this kind |
| `internal` | anything else; `message` says what |

### 2.7 Events

```json
{"kind": "event", "event": "call.dtmf", "seq": 17, "ts": 1765720000123,
 "call": "0193b6e2-…", "data": {"digit": "5", "method": "rfc4733"}}
```

- Events of one call are sent in the order they happened.
- There is no replay, except for the events listed in 2.8.

### 2.8 When the control channel is down

- Calls keep running: playbacks, bridges, conferences, recordings and
  streams continue. Node-driven calls go on through their scenarios.
  Commands cannot arrive, so a call the control plane drives waits in
  whatever it was doing.
- Events are dropped, except `call.ended`, `recording.done`, `room.closed`
  and `node.drained`. These carry billing and file data (or end a node's
  life), so the node keeps them (up to 10 000,
  oldest dropped first) and sends them after the next `welcome`. The CDR in
  `call.ended` says what call it was, for one the control plane never heard of.
- A network that goes dead without closing the connection is noticed after
  `3 × heartbeat_s` (2.1). Until then new calls of `control_plane` accounts
  wait for `incoming_timeout_ms` before they fall back, and events sent in
  that time are lost, `call.ended` too: events are not acknowledged.
- New calls of node-driven accounts run as usual; new calls of
  `control_plane` accounts get the configured `fallback` (3.1) immediately.
- After `orphan_timeout_s` (from the configuration, default 0 = never) the
  node hangs up calls that are not in a conference. Conferences survive a
  control plane restart.

## 3. Node management

### 3.1 `node.configure`

Declarative: the message is the whole desired configuration. The node
compares it with what it has and adds, changes or removes accounts. Sending
the same configuration twice changes nothing.

```json
{"kind": "cmd", "id": "c-1", "op": "node.configure",
 "data": {
   "accounts": [
     {"account": "acc-1",
      "registrar": "sip:sipgate.de",
      "user": "1234567e0", "auth_user": "1234567e0", "password": "…",
      "domain": "sipgate.de", "transport": "udp",
      "expires_s": 600, "outbound_proxy": null}
   ],
   "codecs": ["G722/16000", "PCMA/8000", "PCMU/8000", "opus/48000"],
   "dtmf_methods": ["rfc4733", "info", "inband"],
   "max_calls": 50,
   "dial_allow": ["^\\+49[1-9]", "^sip:.*@sipgate\\.de$"],
   "incoming_timeout_ms": 2000,
   "fallback": {"action": "reject", "code": 503},
   "orphan_timeout_s": 0,
   "sounds": [{"file": "greeting.wav", "sha256": "…", "bytes": 84044}]}}
```

- `accounts[].account`: the control plane's id for the account (letters,
  digits, `-`, `_`, `.`; at most 64); events refer to it and `call.incoming`
  carries it as `account`. Accounts from the node's configuration file are
  not touched by `node.configure`; their `account` id and user are the file's, and an id
  or user in `accounts` must not clash with one.
- `accounts[].user` (required): the SIP user; its user part routes incoming
  calls (SPEC S3) and must be unique on the node. `domain` (required) makes
  the account URI `sip:user@domain`. `registrar`: registrar URI; absent or
  null: no registration. `auth_user` defaults to `user`; `password` may be
  empty. `transport`: `udp` (default) or `tcp`. `expires_s`: default 600.
  `outbound_proxy`: a SIP URI or null.
- `accounts[].country_code`: digits without `+` (`"49"`), optional. It lets
  numbers be written in national form (`030 1234567`) and recognises E.164
  sent without the `+`; without it numbers are compared as written (SPEC 3.1).
- `accounts[].public_number`: what people call to reach an account behind a
  router; for the control plane's page, ignored by the node.
- `accounts[].lines`: which numbers the account answers, each line with its
  own `scenario` and `driver` (as for the account, below); without `lines`
  the account is one line for its `user`, with `scenario` and `driver`
  of its own, and `scenario` is not allowed with `lines`. A line has
  `line` (its name, default `line1`, `line2`, …, unique in the account),
  `numbers` (exact), `prefixes` (the rest of the number is the call's
  `ext`) and `any: true` (every number no other line has); at least one of
  them. Numbers are compared as made canonical (SPEC N2). The same number
  or prefix, or two `any`, in any two lines of the node is an error
  (`bad_request` names both accounts).
- `accounts[].scenario`: a scenario document ([scenario.md](scenario.md))
  for the account's calls; absent or null: none. It is checked with the
  rest (`bad_request` names the place, as
  `accounts[0].scenario.blocks.pin.next: no block "rom"`); calls running
  the old one keep it when it is replaced.
- `accounts[].driver`: who runs the account's calls. `node` (the default
  with a `scenario`): the node runs the scenario and reports the call
  (4.2); the call is not affected by the control channel going down.
  `control_plane` (the default without one): the control plane drives
  each call with commands, and `scenario`, if any, is the fallback.
  `node` without a `scenario` is an error.
- `accounts[].allow_from`: where the account's calls may come from, a list
  of `"registrar"` (the address its registrar answers REGISTER from; no
  calls until it has), IPv4 addresses and networks (`"192.0.2.0/24"`), at
  most 16. Absent, null or `["any"]`: from anywhere. A call from elsewhere
  gets 403 and is not reported. A change applies to new calls and does not
  register again (SPEC S23).
- `accounts[].dtmf_methods`: as `dtmf_methods` below, for this account
  only; absent: the node-wide value.
- An account whose fields changed is re-registered; one that is no longer
  listed is unregistered and removed. Calls in progress are not dropped.
  A changed `driver` applies to new calls.
- `codecs`: order of preference, as `name/clock_rate`; codecs not listed
  are disabled. Absent: the configuration file's priorities.
- `max_calls`: lowers the node's call limit (it is never raised above the
  value the node started with); absent: unchanged.
- `dtmf_methods`: which DTMF methods produce `call.dtmf` events, for the
  accounts in `accounts` (file accounts keep their own `dtmf_methods`); in-band
  detection costs CPU per call, so it is off unless listed. Default:
  `["rfc4733", "info"]`.
- `dial_allow`: regular expressions (POSIX ERE) matched against the URI in
  `call.dial` and `call.transfer`, and in the `dial` and `transfer` blocks
  of scenarios from the control plane (a refused `dial` takes its `failed`
  target, a refused `transfer` hangs up). Empty list = nothing allowed. This is a last line
  of defence against toll fraud; the control plane checks destinations
  itself as well.
- `incoming_timeout_ms`: how long a new call of a `control_plane` account waits for the control plane to
  act on `call.incoming` (any of `call.ring`, `call.progress`,
  `call.answer`, `call.hangup`)
  before `fallback` applies.
- `fallback.action`: `scenario` (the default: the account's scenario, from
  the configuration file or from `accounts[].scenario`), `reject` (with
  `code`), or `play` (`file`, then hang up; not implemented yet).
- `rooms`: conference rooms callers find by a PIN, for `room` blocks with
  `by_pin` ([scenario.md](scenario.md)), at most 256; absent or null: none.
  `{"room": "family", "name": "Family call", "pin": "482915",
  "listen_pin": "904733", "max_participants": 10}`: `room` is the id that
  events have (letters, digits, `-`, `_`, `.`; at most 63), `name` is for
  people and ignored by the node. `pin` lets a caller in as a speaker,
  `listen_pin` (optional) as a listener; each has 4 to 8 digits, and none
  of all PINs may begin with another, since a PIN is taken as soon as it is
  complete. `max_participants` (optional) wins over the one of a scenario or
  `call.join`. A change is for those who join later: nobody is taken out of
  a room. Errors do not show a PIN.
  A room may have a host: `host_pin` (optional, as the others) lets a caller
  in as one, also when the room is full; typed later, in the room, it makes a
  member the host. Until then their keys are not passed on to the others. With `wait_for_host` (default false)
  everybody else hears music, and not each other, until the first host is
  there; then the room is open until it is empty. With `end_after_host_s`
  (0–3600; absent: never) the room is closed and its members hung up that
  long after the last host left, unless one comes back. Both need `host_pin`.
  The music is `hold.wav`, and who has to wait hears `wait_host.wav` before,
  in place of the block's `announce`: sound files like any other.
  With `record` (default false) the node records the room by itself (6.1.2).
  Everybody hears `room_recorded.wav` before they join, also who is called
  with `room.invite`; if the node has no such file or no recordings dir, it
  records nothing. Turned on while people are in the room, it is for the next
  time the room opens, since these were not told; turned off, the recording
  stops at once. A control plane that puts a call into such a room with
  `call.join` has to tell the caller itself.
- Passwords and PINs travel in clear text on the private network until TLS is on.

- `sounds`: the owner's sound files, for a node with `"files": "remote"` (3.5);
  all of them, at most 1000. An empty list deletes what the node has loaded,
  none at all leaves it. Names are relative, and no part of one is empty or begins with a dot.

The `ack` comes once the configuration is valid and applied; registrations
then run on their own and report through `account.registration`. An
invalid configuration is rejected as a whole with `bad_request` and a
`message` naming the field (`accounts[1].user: duplicate`); nothing of it
is applied.

Details of the node: `expires_s` is 30–86400; a codec the node
does not have is skipped with a warning, and a `codecs` list with none it
has is invalid; `accounts` absent or `null` means no accounts from the
control plane (all are removed). An account whose `user`, `domain` or
`transport` changed is removed and added again; other changes re-register
it in place.

### 3.2 `node.drain`

```json
{"kind": "cmd", "id": "c-90", "op": "node.drain"}
```

The node stops taking new calls (new INVITEs get `503`), lets the current
ones finish, then sends `node.drained` and keeps running until it is
stopped. Commands for existing calls still work. A drain cannot be undone;
the node is replaced.

### 3.3 Node events

| Event | Fields | When |
|---|---|---|
| `account.registration` | target `account`; `state` (`registered`, `failed`, `unregistered`), `code` (last SIP status, 408 for no answer), `expires_s` (when registered) | registration state or code changed; not repeated on a refresh that changes nothing. After `welcome` the node sends the current state of every account that has one, so a control plane that reconnects learns it. Accounts of the node's file report too, with their user part as id |
| `node.drained` | | the last call ended after `node.drain` |
| `node.sounds` | `files` (how many are to be there), `missing` (list of `file`, `error`) | the node went through the `sounds` of 3.1; again after each new try |

### 3.4 `heartbeat`

Sent every `heartbeat_s` seconds:

```json
{"kind": "heartbeat", "ts": 1765720000000,
 "data": {"calls": 12, "rooms": 2, "streams": 3, "recordings": 2,
          "cpu": 0.18, "draining": false}}
```

`heartbeat_s` comes in `welcome`. The first heartbeat goes right after
`welcome`. `calls` counts calls of all accounts, local ones included;
`rooms` counts rooms with at least one member; `cpu` is the process CPU
time used in the last interval divided by its length (may be above 1 with
several threads) and may be absent where it cannot be measured. A node with
`"files": "remote"` has `waiting`, too: how many recordings it has not sent yet (3.5).

### 3.5 Files of a node that shares no directories

Nodes and control plane on one machine share the directories of the recordings
and of the owner's sounds. A node somewhere else (`TAD_FILES=remote`) says
`"files": "remote"` in `hello`, and files go over HTTP at the address of the control
channel, outside of it, so a command never waits behind a file.

Every request has `Tad-Node: <node id>` and, if the node has a token, `Authorization:
Bearer <token>`: it must be the one for that node. What is said of tokens
and proxies in 2.1 holds here, too.

| Request | |
|---|---|
| `GET /v1/node/sounds/<file>` | a sound of `sounds` in `node.configure` |
| `PUT /v1/node/recordings/<path>` | a message or the recording of a room, under its path in the node's recordings dir (6.1); with `Content-Length` |

The node loads the sounds that are missing or different, one at a time, and no
faster than 1 Mbit/s while there are calls. A file takes its place at once, and only
if it has the size and the SHA-256 announced; until then callers hear the one
before it. What could not be loaded is tried again after 10 s, then less often, at
least every 5 minutes, and at once after a new connection. The control plane sends
`node.configure` again when a sound has changed.

Messages and recordings of rooms (6.1.1, 6.1.2) are sent when they are complete, the
oldest first, the `.wav` before the `.json`, one at a time and also no faster than 1 Mbit/s
while there are calls. The node deletes both files once the control plane has said
of each that it is on its disk (`2xx`); until then they stay, through restarts as well.

| Answer | The node |
|---|---|
| `2xx` | sends the next. The same file once more gets `2xx`, too |
| `400` not a name of 6.1; `409` another one of that name is there; `413` over 200 MB; `422` not a WAV file, or a `.json` of other `id` or `bytes` | says so in its log, keeps this one until it connects again, sends the others |
| `412` the `.wav` of this `.json` is not there | sends it again |
| anything else, or none | tries again later, as with the sounds |

The control plane puts them under the directory of the node that the token is for.
Files of `recording.start` (6.1) are not sent.

So that a full mailbox is full although its messages are not on the node, the control plane
says how many there are, before the first `node.configure` and when a number changes; the node
adds those that wait and those it has sent since:

```json
{"kind": "cmd", "id": "c-2", "op": "node.mailboxes", "data": {"mailboxes": {"sales": 12}}}
```

## 4. Calls

### 4.1 Call states

```
incoming ──call.ring/progress──▶ early ──call.answer──▶ active ──▶ ended
    │                              │                      ▲
    └────────────call.answer───────┼──────────────────────┘
    └──call.hangup / fallback──────┴─────────────────────────────▶ ended
```

`state` in `hello` `data.calls` is one of these.

### 4.2 Call events

All have the target `call`; the fields are in `data`.

| Event | `data` | When |
|---|---|---|
| `call.incoming` | `account`, `line`, `called`, `caller`, `ext`, `driver`, `from`, `to`, `request_uri`, `headers`, `remote` | a new INVITE; with `driver` `control_plane` the call waits for a decision, with `node` the node runs the account's scenario |
| `call.outgoing` | `account`, `driver`, `uri`, `room` | the node calls `uri` for `room.invite` (5.1); no `call.incoming` for this id. `driver` is `node` |
| `call.block` | `block`, `type` | a node-driven call entered a scenario block (its id and type) |
| `call.answered` | | the A leg is confirmed (ACK received) |
| `call.ended` | `reason`, `code`, `cdr` | the call is gone; nothing more for this id |
| `call.dtmf` | `digit`, `method` | a digit from the A leg |
| `call.play_done` | `leg`, `tag` | a non-looping playback of `call.play` finished by itself (not sent for the scenario's own playbacks) |
| `call.dial_answered` | `code` | the B leg answered and is bridged to the A leg |
| `call.dial_ended` | `code`, `reason` | the B leg failed or ended; the A leg stays |
| `call.joined` | `room`, `participants`, `role`, `muted` | the call is in a room (5.2) |
| `call.left` | `room`, `reason`, `participants` | the call left a room (5.2) |

`call.incoming`:

```json
{"kind": "event", "event": "call.incoming", "seq": 17, "ts": 1765720000123,
 "call": "0193b6e2-…",
 "data": {"account": "acc-1", "driver": "node",
          "from": "<sip:+4930123456@sipgate.de>;tag=a73k",
          "to": "<sip:+4930999999@sipgate.de>",
          "request_uri": "sip:1234567e0@10.0.0.5:5060",
          "headers": {"User-Agent": ["sipgate"],
                      "P-Asserted-Identity": ["<sip:+4930123456@sipgate.de>"]},
          "remote": "217.10.79.9:5060"}}
```

- `driver`: who runs the call (3.1, `accounts[].driver`). The events of a
  node-driven call are the same as of any other, plus `call.block`; of the
  commands of 4.3 only `call.hangup` and `call.mute` are accepted for it
  (others: `invalid_state`), and recordings can be started on it.
- `headers`: every header of the INVITE except the ones pjsip parses into
  the fields above (Via, From, To, Call-ID, CSeq, Contact, Content-*,
  Max-Forwards, Route, Record-Route). Names as received; values as a list,
  in order.
- `digit`: `0`–`9`, `*`, `#`, `A`–`D`. `method`: `rfc4733`, `info` or
  `inband`. Which methods are accepted is `dtmf_methods` in the
  configuration.
- `leg`: `a` or `b`.

`call.ended`:

```json
{"kind": "event", "event": "call.ended", "seq": 52, "ts": 1765720360500,
 "call": "0193b6e2-…",
 "data": {"reason": "remote_hangup", "code": 200,
          "cdr": {
            "account": "acc-1", "from": "<sip:anna@example.com>",
            "created_at": 1765720000123,
            "a": {"answered_at": 1765720001000, "ended_at": 1765720360500},
            "b": {"uri": "sip:+4930555@sipgate.de", "started_at": 1765720100000,
                  "answered_at": 1765720105000, "ended_at": 1765720300000, "code": 200}}}}
```

- `reason`: `remote_hangup`, `local_hangup` (by the node: a `call.hangup`
  command, a scenario, a room closed with its members),
  `rejected` (ended before answer by the node), `canceled`
  (the caller gave up before answer), `media_timeout` (RTP/RTCP watchdog),
  `transferred` (REFER accepted), `error`. A call the node made
  (`call.outgoing`) that was never answered ends with `failed` (busy,
  declined, unreachable: see `code`), `no_answer` (it rang for `timeout_s`)
  or `canceled` (taken back: `call.hangup`, or the room closed).
- `code`: the final SIP status of the A leg.
- `cdr`: all times in ms since the epoch; a leg that never answered has no
  `answered_at`; `b` is present if a B leg was ever dialled (the last one,
  if several); `a` has a `uri` if the node made the call. `line`, `called`,
  `caller`, `ext` and `from` are as in `call.incoming`; `room` is the last
  room the call was in. `no_message` is there if the caller was recorded
  (`record`, [scenario.md](scenario.md)) and nothing of it was kept:
  `silence`, or `short` (less than `min_s`). Minutes are computed by the control plane, not the node.

### 4.3 Call commands

All have the target `call`; the fields are in `data`.

| `op` | `data` | Does |
|---|---|---|
| `call.ring` | | `180 Ringing` |
| `call.progress` | | `183 Session Progress` with early media; `call.play` and `call.tone` work from here |
| `call.answer` | | `200 OK` |
| `call.hangup` | `code` (optional, default 486 before answer, BYE after) | ends both legs |
| `call.transfer` | `uri` | REFER the A leg to `uri`; checked against `dial_allow` |
| `call.play` | `files`, `leg` (default `a`), `loop` (default false), `tag` (optional) | play files one after another; replaces the current playback on that leg without `call.play_done` |
| `call.play_stop` | `leg` (default `a`) | stop playback, no `call.play_done` |
| `call.tone` | `tone`, `loop` (default true) | play a tone to the A leg |
| `call.tone_stop` | | stop the tone |
| `call.dial` | `uri`, `account` (optional), `from` (optional), `headers` (optional), `timeout_s` (default 60) | call `uri` as the B leg and bridge it to the A leg when it answers; checked against `dial_allow` |
| `call.dial_cancel` | | drop the B leg, keep the A leg; no `call.dial_ended` |

- `files`: names relative to the node's sounds dir. Absolute paths and `..`
  are refused (`bad_request`). Fetching files by URL is a later addition.
- `tone`: `"ringback"` (425 Hz, 1 s on, 4 s off), `"busy"`,
  `"congestion"`, or `{"freq": [425, 0], "on_ms": 1000, "off_ms": 4000}`.
- `call.dial` `headers`: extra headers for the outgoing INVITE,
  `{"Name": "value"}`.
- `call.dial` `account`: which account to call through; default the one the call
  came in on.

Digit collection (masks, timeouts, barge-in) is the control plane's job in
v1: it gets each `call.dtmf` event and stops the prompt with
`call.play_stop`. A
node-side `gather` can be added if latency ever requires it.

## 5. Conferences

A room is created by the first `call.join` with its id and destroyed when
the last participant leaves. Every participant is a call on this node (or
a virtual participant, see 6.3).

### 5.1 Commands

| `op` | Target | `data` | Does |
|---|---|---|---|
| `call.join` | `call` | `room`, `role` (`speaker` default, `listener` or `host`), `muted` (default false), `max_participants` (optional, set by the first join) | put the call into the room; stops its playback and tones |
| `call.leave` | `call` | | take the call out of the room; the call stays |
| `call.mute` | `call` | `muted` | mute or unmute a participant |
| `room.play` | `room` | `files`, `tag` (optional) | play files into the room, everyone hears them (announcements) |
| `room.close` | `room` | `hangup` (default true) | end the room; hang up participants or just take them out |
| `room.invite` | `room` | `uri`, `account`, `timeout_s` (5–300, default 45) | call `uri` through `account` and put whoever answers into the room as a speaker |

`call.join` to a full room fails with `busy`.

`room.invite` needs a room that exists (`no_such_room`) and a `uri` that
`dial_allow` lets through (`forbidden`). It fails with `busy` when the room
is full or the node is at its call limit, and with `invalid_state` on a
draining node. The ack means that the call was started; it is then a call
like any other the node drives: `call.outgoing`, `call.answered`,
`call.joined`, `call.ended`, and it takes `call.hangup` and `call.mute`. The
node takes it back when the room closes before the answer, and hangs it up
when it is out of the room (`room.close` with `hangup` false as well): it
has no scenario to go on with. Whatever answers is put through, voicemail
too.

### 5.2 Events

| Event | Target | `data` | When |
|---|---|---|---|
| `call.joined` | `call` | `room`, `participants`, `role` (`speaker`, `listener` or `host`), `muted`, `waiting` (true, or absent) | the call is in the room; again with the new role and mute when a `call.join` to the same room changes them, and without `waiting` when the host is there |
| `call.left` | `call` | `room`, `reason` (`hangup`, `left`, `closed`), `participants` | the call left the room |
| `room.play_done` | `room` | `tag` | a room announcement finished |
| `room.closed` | `room` | `created_at`, `max_participants` | the room is gone |

## 6. Recording and streams

### 6.1 Recording

| `op` | Target | `data` | Does |
|---|---|---|---|
| `recording.start` | `recording` (new id) | `call` or `room`, `format` (`wav`, default) | record what the call hears and says, or the room mix |
| `recording.stop` | `recording` | | stop; `recording.done` follows |

Event `recording.done`: target `recording`; `data`: `call` or `room`, `file` (path under the
node's recordings dir), `duration_ms`, `bytes`. A recording also stops when
its call ends or its room closes. The file stays on the node.

#### 6.1.1 Messages callers leave

A `record` block of a scenario (scenario.md 3) records without a command.
`recording.done` then has an id made by the node as its `recording`, and in
`data` also `mailbox`, `account`, `line`, `caller`, `from`, `called` (each if
known; as in `call.incoming`) and `at` (when the recording began, Unix time
in ms). The files, under the recordings dir:

| File | |
|---|---|
| `voicemail/<mailbox>/<id>.wav` | the message |
| `voicemail/<mailbox>/<id>.json` | the same fields as in the event, with `id` and `duration_ms`, `bytes`; written last, so a message is complete when this file is there |

The files are the store, the event is only news: a control plane that sees
the directory (a shared volume, with one directory per node:
`TAD_RECORDINGS_DIR=/recordings/<node id>`) reads the messages from it and
misses none that were left while it was away. It may delete both files; the
node counts the `.json` files against `max_messages`. A node that shares no
directory sends them (3.5).

#### 6.1.2 Rooms that are recorded

A room with `record` (3.1) is recorded without a command, from when two are in
it and nobody waits for the host any more, until it closes. The store is the
same as for messages:

| File | |
|---|---|
| `rooms/<room>/<id>.wav` | what was said, all in one |
| `rooms/<room>/<id>.json` | `id`, `room`, `at`, `participants` (the most at a time), `duration_ms`, `bytes`; written last |

`recording.done` has `at` and `participants`, too. Each time the room opens
makes a new recording. The id of a recorded room may not begin with a dot.

### 6.2 Streams

```json
{"kind": "cmd", "id": "c-77", "op": "stream.start", "stream": "s-1",
 "data": {"call": "0193b6e2-…",
          "url": "ws://agent:8765/media",
          "tracks": "inbound", "format": "mulaw8",
          "parameters": {"tenant": "t-12", "room": "weekly-sync"}}}
```

| Field | Meaning |
|---|---|
| `stream` (target) | id chosen by the control plane; also the Twilio `streamSid` |
| `call` or `room` | what to stream, see below |
| `url` | the agent's WebSocket URL; the node connects to it |
| `tracks` | `inbound` (what the caller says), `outbound` (what the caller hears), `both`; for a room, see 6.3 |
| `bidirectional` | default false; true lets the agent send audio back (6.4) |
| `format` | `mulaw8` (Twilio default: μ-law, 8 kHz) or `pcm16` (16-bit little-endian, 16 kHz, our extension) |
| `parameters` | string map, passed as `customParameters` in the Twilio `start` message |

Sources:

- `call`, not in a room: the call's audio.
- `call` in a room: that participant only (`inbound` = what they say). This
  is the input for a transcript that knows who spoke.
- `room`: a virtual participant, see 6.3.

Stop: `stream.stop` with the target `stream`. A stream also stops when its call ends
or its room closes, or when the agent closes the WebSocket.

Events, target `stream`: `stream.started` (after the agent's WebSocket is
open and `start` is sent) and `stream.stopped` (`data.reason`: `stopped`,
`call_ended`, `room_closed`, `peer_closed`, `connect_failed`, `error`).

### 6.3 A room as a stream source: the virtual participant

`stream.start` with `room` adds a participant without a call. The agent
hears the room mix (everything except itself); with `bidirectional: true`,
whatever it sends is heard by everyone in the room. This is how an AI joins
a conference (taking notes, answering questions). `call.joined` /
`call.left` are not sent for it; it counts in `participants`.

### 6.4 Media stream wire format

The node is the client and speaks the Twilio Media Streams message set on
text frames. Field names and value types (including string-typed numbers)
follow Twilio, so a Twilio serializer works without changes.

Node → agent:

```json
{"event": "connected", "protocol": "Call", "version": "1.0.0"}
{"event": "start", "sequenceNumber": "1", "streamSid": "s-1",
 "start": {"streamSid": "s-1", "accountSid": "acc-1", "callSid": "0193b6e2-…",
           "tracks": ["inbound"],
           "mediaFormat": {"encoding": "audio/x-mulaw", "sampleRate": 8000, "channels": 1},
           "customParameters": {"tenant": "t-12", "room": "weekly-sync"}}}
{"event": "media", "sequenceNumber": "2", "streamSid": "s-1",
 "media": {"track": "inbound", "chunk": "1", "timestamp": "20", "payload": "<base64>"}}
{"event": "dtmf", "sequenceNumber": "40", "streamSid": "s-1",
 "dtmf": {"track": "inbound_track", "digit": "5"}}
{"event": "mark", "sequenceNumber": "41", "streamSid": "s-1", "mark": {"name": "reply-3"}}
{"event": "stop", "sequenceNumber": "900", "streamSid": "s-1",
 "stop": {"accountSid": "acc-1", "callSid": "0193b6e2-…"}}
```

- `media`: 20 ms per message (160 bytes μ-law, or 640 bytes for `pcm16`);
  `timestamp` is ms since the stream started; `chunk` counts per track.
- `accountSid` is the account id from the configuration; `callSid` is the
  call id, or the room id for a room stream.
- `pcm16` sets `mediaFormat` to `{"encoding": "audio/l16", "sampleRate":
  16000, "channels": 1}`; nothing else changes.

Agent → node (only with `bidirectional: true`):

```json
{"event": "media", "streamSid": "s-1", "media": {"payload": "<base64>"}}
{"event": "mark", "streamSid": "s-1", "mark": {"name": "reply-3"}}
{"event": "clear", "streamSid": "s-1"}
```

- `media`: audio to play, in the stream's format, any length; the node
  queues it and plays it in order.
- `mark`: the node sends the same `mark` back when everything queued before
  it has been played.
- `clear`: the node drops all queued audio at once and sends back every
  pending `mark`. This is barge-in: the agent hears the caller start
  talking and stops itself.
- Played audio is mixed with what the call or room hears; it does not stop
  `call.play` or `call.tone`. The control plane stops those if needed.

The stream protocol has no way to hang up. An agent that wants to end the
call asks the control plane, which sends `call.hangup`. Frameworks that hang up
through the Twilio REST API need that turned off.

## 7. Example: PIN conference with notes

Target id first, then `data`:

```
node → call.incoming   C1 {to: +4930999999}
cp   → call.answer     C1
cp   → call.play       C1 {files: [enter-pin.wav], tag: pin}
node → call.dtmf       C1 {digit: 1} … {digit: #}
cp   → call.play_stop  C1
cp   → call.play       C1 {files: [recording-notice.wav], tag: notice}
node → call.play_done  C1 {tag: notice}
cp   → call.join       C1 {room: R-1234}
node → call.joined     C1 {room: R-1234, participants: 1}
cp   → recording.start rec-1 {room: R-1234}
cp   → stream.start    s-C1 {call: C1, url: ws://notes/media, tracks: inbound}
     … more participants, one stream each …
node → call.left       C1 {room: R-1234, participants: 0}
node → call.ended      C1 {reason: remote_hangup, cdr: …}
node → stream.stopped  s-C1 {reason: call_ended}
node → recording.done  rec-1 {room: R-1234, file: …}
node → room.closed     R-1234
```

## 8. Open questions

- Should a dropped control channel replay more than the events of 2.8?
  Probably not, while calls survive and
  `hello` gives a snapshot of live calls.
- `heartbeat` load figures: which ones the control plane actually needs to
  size nodes per tariff (measure it once there are streams).
- Verify the Twilio-compatible stream with Pipecat, including
  `clear`/`mark` timing and turning off its REST hang-up.

## 9. Implementation status

Node (`apps/tad-node/src/remote.c`, `ws.c`, with the core in `node.c`,
`accounts.c`, `settings.c`) and control plane
(`apps/tad-control/`):

| Area | Implemented | Not yet |
|---|---|---|
| Connection | `hello` (with live calls), `welcome`, ping/pong liveness, reconnect with backoff and jitter, `wss://`, tokens, close codes 4001–4003 stop reconnecting, `heartbeat` (`calls`, `rooms`, `recordings`, `cpu`, `draining`; `streams` 0) | |
| `node.configure` | `accounts` (all-or-nothing validation, add/change/remove, registration with digest auth and retries, unregistration on removal, calls on removed accounts go on), `codecs`, `max_calls` (lowers only), `dtmf_methods`, `dial_allow`, `incoming_timeout_ms`, `fallback` (`reject`, and `scenario`: the account's scenario, the default; 503 for accounts without one), `rooms`, `accounts[].scenario`, `driver`, `lines`, `country_code`, `allow_from`, `dtmf_methods`, `sounds` | `orphan_timeout_s`; `fallback.action: play` |
| Files of a remote node | sounds, messages, recordings of rooms, `node.mailboxes` | files of `recording.start` |
| `node.drain` | new INVITEs get 503, `node.drained` when the last call ends (kept while the channel is down) | |
| Account events | `account.registration` | |
| Call commands | `call.ring`, `call.progress`, `call.answer`, `call.hangup`, `call.transfer`, `call.play`, `call.play_stop`, `call.tone`, `call.tone_stop`, `call.dial`, `call.dial_cancel`, `call.join` (`role`, `muted`, `max_participants`), `call.leave`, `call.mute` | `call.dial` `headers`, `account`, `from`, `timeout_s` |
| Call events | `call.incoming` (with `driver`), `call.block`, `call.answered`, `call.ended` (with CDR; reason `transferred` after a successful REFER), `call.dtmf` (with `method`), `call.play_done`, `call.dial_answered`, `call.dial_ended`, `call.joined`, `call.left` (before `call.ended` when the call ends in a room) | |
| Rooms, recordings, streams | `room.play`, `room.close`, `room.invite` (with `call.outgoing`), `room.play_done`, `room.closed` (kept while the channel is down); `recording.start` (`call` or `room`, WAV, file `<recording id>.wav`), `recording.stop`, `recording.done` (kept), messages of the `record` block | `stream.*`; other recording formats |
| Channel down | node-driven calls go on; new calls of `control_plane` accounts and calls without a decision fall back; `call.ended`, `recording.done`, `room.closed` and `node.drained` kept and sent after the next `welcome` | `orphan_timeout_s` |

Accounts come from `node.configure`, or from the node's config file
(`accounts`, in the same format as here; see SPEC 1.1): `"driver":
"control_plane"` hands the calls of an account to the control plane, with
its `scenario` as the fallback.

The control plane sends the accounts of its accounts file, each
with its scenario, and follows the calls the nodes run: its status page
shows each node's load, drain state, account registrations and calls with
the block each is in. It drains a node with `POST /api/drain?node=ID`. It
no longer drives calls itself; `internal/node` keeps the command API for
that.

A call that fell back is run by the node from then on: the control plane
gets its events up to `call.ended`, and of the commands it takes only
`call.hangup` and `call.mute` (others get `invalid_state`), like any call of
a node-driven account.
