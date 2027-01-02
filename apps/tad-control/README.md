# tad-control

The LittleTAD control plane. Sends nodes their SIP accounts with the scenario of each
([docs/protocol.md](../../docs/protocol.md)), follows their calls, and can
drive calls step by step. Go, one binary.

```bash
go run ./cmd/tad-control -accounts ../../demo/accounts.json   # node id demo; ws://…:8080/v1/node, status page on /
go test ./...
docker build -t tad-control .
```

Its accounts file lists the accounts of each node, by node id (`nodes`; a node
that is not listed gets none), each with a scenario inline or as a file name
([demo/accounts.json](../../demo/accounts.json)).
Its web page, the control panel, is described in [docs/control-panel.md](../../docs/control-panel.md).
It updates itself every two seconds. What is wrong (a failed
registration, a node that is not connected or is draining) is on top of every
tab. The tabs, each with an address of its own:

- Calls (`/`): rooms and live calls of all nodes, with the block each call is
  in, and the calls that ended recently.
- Rooms (`/#rooms`): conference rooms, each with a name and a PIN.
- Messages (`/#messages`): what callers left.
- Accounts (`/#accounts`): each SIP account with a registrar has a card with its
  registration and the numbers, prefixes and catch-all it answers, each with
  its scenario (by file name) and the start of it in words; accounts without a
  registrar are folded away.
- Sounds (`/#sounds`): the sound files the scenarios play, and your own ones.
- Nodes (`/#nodes`). With `TAD_NODES_URL=wss://HOST/v1/node`, where nodes on other
  machines connect, it adds them, too: it makes a token and shows the files that start the
  node there ([how](../../deploy/all-in-one/README.md#a-node-on-another-machine)).

Its buttons mute and unmute a participant, remove one from a
room, end a room (every call in it is hung up), call somebody into a room,
hang up any call and drain a node. The same over HTTP:

```sh
curl -X POST 'localhost:8080/api/call/mute?node=ID&call=CALL&muted=true'
curl -X POST 'localhost:8080/api/call/hangup?node=ID&call=CALL'
curl -X POST 'localhost:8080/api/room/end?node=ID&room=NAME'
curl -X POST 'localhost:8080/api/room/invite?node=ID&room=NAME' -d account=ACCOUNT --data-urlencode 'to=+49 30 1234567'
curl -X POST 'localhost:8080/api/drain?node=ID'
```

"Call a number…" on a room calls a phone number (or a SIP address) through one of
the registered accounts of the room's node; whoever answers is in the room,
voicemail too. A number goes to the account's registrar as it was typed,
without its spacing. The node calls only what its `dial_allow` lets through,
and that is nothing by default: these are POSIX regular expressions for the
SIP URI, set in the accounts file for all nodes or in one node's Config.
Keep them narrow, since every call costs money. German landline and mobile
numbers, without 0900, 0180 and the like:

```json
"dial_allow": ["^sip:(\\+49|0049|0)(1[5-7]|[2-6]|7[1-9]|8[1-9]|9[1-9])[0-9]{5,12}@"]
```

### Rooms

A room has a name, a PIN, if you like a second PIN for those who only listen,
and the most people it takes. One number does for all of them: its scenario
has a "Conference room" step that asks for the PIN (`"by_pin": true`,
[docs/scenario.md](../../docs/scenario.md)). They are in the accounts file and
go to every node, but a room is on one node: callers on two nodes do not meet.
If numbers of several nodes lead into a room, its card shows each node with its
numbers and how many are in; the limit is for each of them. To have two numbers
for one room, put both accounts on one node.

```json
"rooms": [{"room": "family", "name": "Family call", "pin": "482915",
           "listen_pin": "904733", "max_participants": 10}]
```

"Copy invitation…" has the number, the keys of a menu on the way, the PIN and
a line that a phone dials with one tap. With mail set up (below) it can be sent
from there, too. A number is offered if it is written with its country code,
or can be made so (`country_code` of the account); otherwise as it is, if
a phone can dial it. Behind a router, calls come in at an internal number, as
`**71` at a Speedport, which does not say which of your numbers was called.
Give the account the one people call: "Number people call" in the form of a
Speedport account, or `"public_number": "+49 30 1234567"` in the accounts file
(for an account without several `lines`). It is shown on the page and put into
invitations; what the account answers does not change.

PINs are on the page and in the accounts file, readable for whoever sees either;
`/api/status` and the log do not have them.

```sh
curl 'localhost:8080/api/room?room=family'
curl -X POST 'localhost:8080/api/room' -d '{"name": "Family call", "pin": "482915"}'   # a new one
curl -X POST 'localhost:8080/api/room?room=family' -d '{"name": "Family call", "pin": "730164"}'
curl -X POST 'localhost:8080/api/room/delete?room=family'
curl 'localhost:8080/api/room/invitation?room=family'
```

A caller with a phone number is shown as the number alone, any other SIP
address as `anna@example.com`, with the name they gave, if any, before it. The
address as SIP has it is in the tooltip and in `/api/status`.

With `-recordings DIR` the page also lists the messages callers left
(a scenario's `record` block, [docs/scenario.md](../../docs/scenario.md)):
who called and when, new ones marked; Play marks a message as heard, Delete
removes it for good. `DIR` is a directory the nodes write to as well, each
in `DIR/<node id>` (its `TAD_RECORDINGS_DIR`), under a user id that lets both
write; the compose stack does this with a volume. A node on another machine
(`TAD_FILES=remote`) sends its messages, and they are put there, too.

```sh
curl 'localhost:8080/api/status'          # "Messages", the newest first
curl -o message.wav 'localhost:8080/api/message/audio?node=ID&mailbox=main&id=MESSAGE'
curl -X POST 'localhost:8080/api/message/heard?node=ID&mailbox=main&id=MESSAGE'
curl -X POST 'localhost:8080/api/message/delete?node=ID&mailbox=main&id=MESSAGE'
curl -OJ 'localhost:8080/api/messages/export'   # all of them, a zip file
```

The export (on the page: Download all) has the recordings as
`<node>/<mailbox>/<time, UTC>_<caller>_<end of the id>.wav` and
`messages.json`, a list with the fields of `Messages` and the name of each
`file`. It changes nothing: new messages stay new. `?since=MS` takes only
those left at that moment or later (Unix time in ms, as in `at`). If
something goes wrong on the way the connection is cut, so a script notices:

```sh
# a copy every night; behind a password add: -u admin:PASSWORD
curl -fsS -o "messages-$(date +%F).zip" 'localhost:8080/api/messages/export'
```

With `-sounds DIR` the page lists the sound files the scenarios play, with the
blocks that play each, and your own ones: record one in the browser, upload
one, listen to it, delete it. `DIR` is the nodes' sounds directory
(`node.sounds_dir`), where a file replaces the one of the same name that came
with the node; the next call plays it, and nothing has to be restarted. A node
on another machine (`TAD_FILES=remote`) loads what changed a few seconds later; the
page says so if it could not. If
`DIR` cannot be written, the page shows and plays the files only. A name with
a variable in it (`${...}`) is not listed. The browser turns what it can read
into the one format taken here, WAV, 16 bit mono at 8 kHz, up to 5 minutes; a
script has to do that itself:

```sh
ffmpeg -i greeting.m4a -ac 1 -ar 8000 -c:a pcm_s16le greeting.wav
curl -X POST --data-binary @greeting.wav 'localhost:8080/api/sound?name=greeting.wav'
curl -o greeting.wav 'localhost:8080/api/sound?name=greeting.wav'
curl -X POST 'localhost:8080/api/sound/delete?name=greeting.wav'
```

With `-speech URL` (or `TAD_SPEECH_URL`), the address of the
speech server ([tad-speech](../tad-speech/README.md)), the form for
a sound also makes one from text. `/api/speech` has the voices, and speaks;
it saves nothing. A text has 2000 characters at most, `pace` is 0.5 to 2. The
answer is at 22050 Hz: make it 8 kHz, as above, before you save it:

```bash
curl localhost:8080/api/speech
curl -o greeting.wav -d '{"text": "Hello.", "voice": "en_US-ljspeech-medium", "pace": 1}' localhost:8080/api/speech
```

With a mail server the control plane mails every message with its recording.
It is set on the page (with `-page-password`, below; the settings are in
`mail.json` next to the accounts file), or by the environment, which the page
then does not change: `TAD_SMTP_SERVER` (`host:port`),
`TAD_SMTP_USER`, `TAD_SMTP_PASSWORD`, `TAD_SMTP_TLS`, `TAD_MAIL_FROM`,
`TAD_MAIL_TO`, `TAD_PAGE_URL` and `TZ`, which are the variables in
[deploy/all-in-one, Mail](../../deploy/all-in-one/README.md#mail).
`tad-control -mail-test` sends a test mail. What has been mailed is marked in
`DIR` (`<id>.mailed`), so nothing is lost or sent twice over a restart.

```sh
curl 'localhost:8080/api/mail'                                  # without the password
curl -X POST --data-binary @mail.json 'localhost:8080/api/mail/test'   # a test mail, nothing is saved
curl -X POST --data-binary @mail.json 'localhost:8080/api/mail'
curl -X POST 'localhost:8080/api/mail/off'                      # deletes the settings
```

`mail.json` has `server`, `user`, `password`, `from`, `to`, `page` and `zone`.

With `-notification URL` (or `TAD_NOTIFICATION_URL`), the address of the service with the bot
([tad-notification](../tad-notification/README.md)), the messages come into chats, too. The bot has its
settings itself; `/api/bot/telegram` and what is below it hand the page's requests on
to it, with `-page-password` only. What is pressed in a chat is done here: a message
is marked as heard, or deleted.

Messages stay until they are deleted. With `-messages-days N` (or
`TAD_MESSAGES_DAYS`) those older than N days are deleted for good, heard or
not, at the start and then every hour; the same goes for recordings of rooms.
The page says so, and next to a message
when it has less than a week left; `/api/status` has N as `MessagesDays`.

The last 20 ended calls are on the page. With `-calls FILE` they are still
there after a restart: every call that ends is a line of JSON in `FILE` (who
called which number, when, how long, why it ended). The file has callers'
numbers, so calls older than 90 days are taken out (`-calls-days N`; 0
keeps them all), and only its owner can read it. Its directory must be
writable. A call that ends while the control plane is away is added when the
node connects again; only one that ends just as the network dies, before the
node notices (up to half a minute), is lost.

A scenario's name on the page, or "Edit…" beside it, opens the scenario as
the steps of a call, in the order a caller meets them. Each step has a form:
what it plays (a sound can be recorded or spoken there), where each key leads,
opening hours, PINs, whom to call. Steps can be added, deleted and joined
anew; what a node would refuse is said before it can be saved. "JSON" shows
the same scenario as its file; fields the forms do not have are kept, and are
changed there. The editor is `cmd/tad-control/steps.js`, without any library.

A node's Config button opens its part of the accounts file. Save checks the JSON
(a scenario: a start block, blocks with a type, every `next` naming a
block; a node: as the accounts file is checked on start), writes the file
(a new file renamed over the old one) and sends `node.configure` again.
If a node refuses it, the old file is put back and sent again. Only scenarios
the accounts file names or that lie next to it can be read or written; passwords show as
`********`, and `********` saved back keeps the password. A file that
cannot be written opens for viewing only.

```sh
curl 'localhost:8080/api/scenario?file=/data/menu.json'
curl -X POST --data-binary @menu.json 'localhost:8080/api/scenario?file=/data/menu.json'
curl 'localhost:8080/api/node/config?node=ID'
curl -X POST --data-binary @node.json 'localhost:8080/api/node/config?node=ID'
```

Scenarios are listed under `/#scenarios` and as `Scenarios` in `/api/status`. A
new one is written next to the accounts file, under a file name made of its name
that is free, and the nodes hear of it once an account is set to it. It is a
document (`document`, a string, kept as it is) or a ready-made one
(`internal/config/ready`): `kind` is `voicemail`, `conference`, `menu`, or
`hours` (with `open`, Monday to Friday, and `zone`). `conference` and `menu` ask
for the PIN of a room; with a `pin` that room is made, too, which they need if
there is none yet. One that an
account has cannot be deleted. `unknown_sounds` are files it plays that are
neither among the owner's nor ready prompts of the demo; the node may still have
them.

```sh
curl -X POST -d '{"kind": "conference", "name": "Family", "pin": "PIN"}' 'localhost:8080/api/scenario/add'
curl -X POST -d '{"kind": "hours", "name": "Shop", "open": "09:00-12:00, 13:00-17:00", "zone": "Europe/Berlin"}' 'localhost:8080/api/scenario/add'
jq -n --rawfile d mine.json '{name: "Mine", document: $d}' | curl -X POST --data-binary @- 'localhost:8080/api/scenario/add'
curl -X POST 'localhost:8080/api/scenario/delete?file=/data/mine.json'
```

`-new NODE` starts from nothing: if there is no accounts file, it makes one with
that node and no accounts, and an answering machine (`voicemail.json`) next to
it. The page does the rest.

Scenarios and SIP accounts are changed only with `-page-password` (or
`TAD_PAGE_PASSWORD_SET=1`), which says that the proxy in front asks for a
password: the control plane cannot see that itself. Then the page has a form for
them, too:

```bash
curl 'localhost:8080/api/account?node=ID&account=NAME'      # without its password
curl -X POST --data-binary @form.json 'localhost:8080/api/account?node=ID&account=NAME'   # no account=: a new one
curl -X POST 'localhost:8080/api/account/delete?node=ID&account=NAME'
```

A form is what GET returns less `scenarios` and `nodes` (what there is to choose
from), with `"password"` for a new account; an empty password
keeps the one in the file as long as the server stays the same.

The page has no login of its own: keep port 8080 private and put a proxy
with a password in front (the compose stack in deploy/all-in-one has Caddy for that).

Logs: `-log-format text` (default) or `json`, or `TAD_LOG_FORMAT`. JSON is
one object per line with `time` (UTC), `level`, `msg`, `app` (`control`)
and fields such as `node`, `call`, `account`:

```json
{"time":"2026-12-20T15:58:39.970Z","level":"INFO","msg":"call ended","node":"local","call":"01a2942c-…","account":"easybell","reason":"remote_hangup","code":0,"driver":"node","app":"control"}
```
