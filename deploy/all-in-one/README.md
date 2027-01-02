# Compose stack (LittleTAD all-in-one)

The control plane prototype (`apps/tad-control`), a media node and Caddy,
each in its own container, with the demo: an IVR menu, conferences by PIN, an
office with opening hours, an answering machine and hold music, with English prompts (German or Russian: `PROMPT_LANG=de` or
`ru` for `build.sh` and `run-local.sh`). For trying the server and for
development; a production node runs alone and connects to a control plane
elsewhere. To install an answering machine from the published images, without this
repository, use [deploy/one-file](../one-file/compose.yaml)
([quick start](../../README.md#quick-start-an-answering-machine-for-your-home-number)).

```bash
deploy/all-in-one/build.sh      # the node image, the demo node and the control plane
PUBLIC_ADDR=192.168.1.20 docker compose -f deploy/all-in-one/compose.yaml up
```

`PUBLIC_ADDR` is the address a softphone reaches the host at (on a Mac:
`ipconfig getifaddr en0`); the nodes put it into SIP and SDP, since behind
Docker's port mapping their own address is not reachable. (Without a
`docker compose` plugin, `docker-compose` takes the same arguments.)

Then call, with any SIP softphone over UDP (no registration needed), the
node `speedport` on port 5060:

| Number | |
|---|---|
| `sip:menu@HOST` | 1: the operator (nobody until you set one, see below: the answering machine), 2: the conference by PIN, 3: the opening hours, 4: leave a message, 5: how a closed line sounds, 0: goodbye |
| `sip:conf@HOST` | enter a four-digit PIN; the same PIN is the same room |
| `sip:meeting@HOST` | one room for three, PIN 1234 (`meeting.json`) |
| `sip:office@HOST` | a line with opening hours: the operator, or a message |
| `sip:support@HOST` | hold music |
| `sip:voicemail@HOST` | the answering machine: a greeting, a beep, your message; it is then on the status page |

The status page at http://localhost:8080 plays the messages callers left and shows the SIP accounts with the
numbers each one answers and their scenarios, the live calls with the
scenario block each one is in, and the nodes; `/api/status` has
the same as JSON. A scenario's name opens it as JSON, and a node's Config
button its part of the accounts file; Save checks the JSON, writes the
file and sends the nodes their new configuration (a node that refuses it
gets the old one back, and the file is not changed). Passwords show as
`********`, which keeps them. Files the control plane cannot write (the
image's own) open for viewing only.

"Scenarios" lists what there is to answer with, and which accounts do. "New
scenario…" adds a ready-made one (an answering machine, a conference with a PIN,
opening hours, a menu) or a file of yours, next to the accounts file. The
conference and the menu ask for the PIN of a room; if there is none yet, the
first one is made with them. Callers get it once you choose it in an account. The ready ones play the
demo's prompts and call nobody: a number to connect to needs `dial_allow`, which
is set in the accounts file only. Only a scenario that no account has can be
deleted.

"Add account…" and "Edit…" under Accounts are a form for the same file. For a
Speedport and easybell it asks only for what they give you. An account with a
number answers that number and its SIP user name, since some providers send one
with a call and some the other (at easybell it is a setting,
"Rufnummernsignalisierung"). Several numbers with a scenario each, and
`dial_allow`, are not in the form.

SIP accounts (there and in a node's Config) and scenarios can be changed only if
the page has a password. A SIP password is never shown, and has to be entered again when the
account's server changes: whoever gets to the page cannot have it sent to a
server of theirs.

## What runs

| Service | Image | |
|---|---|---|
| `control` | `tad-control:demo` | the control plane, listening on 8080 inside the stack only; reads `/etc/littletad/accounts.json` ([accounts.json](accounts.json): the demo numbers) |
| `caddy` | `caddy:2` | the web server in front of the control plane's page ([caddy.sh](caddy.sh)); the only service that publishes the page (8080) |
| `notification` | `tad-notification:demo` | brings the messages to [Telegram](#telegram); does nothing until it has a token |
| `speech` | `tad-speech:demo` | only with [compose.speech.yaml](compose.speech.yaml): [speech from text](#speech-from-text) |
| `speedport` | `tad-node:demo` | the media node, its id is the service name: SIP 5060, RTP 4000–4049 (25 calls: a call takes two ports); published on the host under the same numbers |

The nodes start with the basic configuration of the image
([node.json](node.json): settings, no accounts) and the environment of
`compose.yaml` (`TAD_CONTROL_URL`, `TAD_NODE_ID`, ports, `TAD_PUBLIC_ADDR`).
Once a node has connected, the control plane sends it `node.configure` with
its accounts, each with its scenario ([docs/scenario.md](../../docs/scenario.md));
a node that is restarted, or joins later, is configured the same way. The
node's channel `/v1/node` is reachable only on the stack's network, and
Caddy does not serve it unless you [want it to](#a-node-on-another-machine). `docker compose down` ends the calls and stops
everything; every container exits with status 0.

Sound files in scenarios are relative names looked up in
`/var/lib/littletad/sounds` (yours), then in `/usr/share/littletad/sounds`
(the prompts of the demo, made by espeak-ng). WAV, 16 bit mono; 8 kHz is best.
Under "Sounds" on the page you record yours or upload them, in any format your
browser reads. Recording needs HTTPS or `localhost`: browsers give no other
page the microphone. The files are in the volume `sounds`. If a deployment of
yours fills that folder instead, mount it into the control plane read-only
(`:ro`): then the page plays the files, but does not change them.

## Speech from text

If you do not want to record your own voice, the page can make a sound from
text. This is an extra container, off by default:

```bash
SPEECH=1 deploy/all-in-one/run-local.sh      # with your own accounts, below
# or with the demo:
deploy/all-in-one/build.sh speech
docker compose -f deploy/all-in-one/compose.yaml -f deploy/all-in-one/compose.speech.yaml up
```

"New sound…" and "Use your own…" then also have "From text": enter it, choose a
voice and the pace, listen, save. The sound is a file like any other: a call
does not need the container, and you may stop it once your sounds are made.

The speech is made by [Piper](https://github.com/OHF-Voice/piper1-gpl)
(GPL-3.0-or-later) on your machine. The container is on a network without a way
out, so the text stays there. It takes about 250 MB of memory
while it speaks, next to none otherwise. On a server too small for it, make the
sounds at home and upload them there.

The voices are not in the image: at the first start a container of its own loads
them from Hugging Face into the volume `voices`, 60 MB each, and exits.
`SPEECH_LANG` says which: languages or names, with commas (`de`,
`en_US-ljspeech-medium,ru`); without it all of these.

There are `ljspeech` and `norman` (English), `thorsten` (German), `denis`
and `dmitri` (Russian). The recordings they learned from are in the public
domain, or under CC0 or CC BY 4.0 ([tad-speech](../../apps/tad-speech/README.md)).

## Published images

Every push to `main` that passes the tests, and every version tag, puts the
images of the stack into the GitHub container registry, for amd64 and
arm64 (a Raspberry Pi 4 or 5 with a 64-bit system):
`ghcr.io/OWNER/tad-node`, `ghcr.io/OWNER/tad-control`,
`ghcr.io/OWNER/tad-notification` (messages in Telegram),
`ghcr.io/OWNER/tad-speech` (speech from text, without its voices) and
`ghcr.io/OWNER/tad-prompts` (the voice prompts in three languages, for the
one-file installation; Piper speaks them when the image is built
(`build.sh prompts`), the image has only the sound files), where `OWNER` is the
owner of the repository on GitHub, in lower case.

| Tag | |
|---|---|
| `main` | the newest state of `main` |
| `1.2.3`, `1.2`, `latest` | a release: the git tag `v1.2.3` |
| `1.2.3-rc1` | a pre-release: the git tag `v1.2.3-rc1` |

Tags ending in `-amd64` and `-arm64` are the parts these are made of. With
them nothing has to be built:

```bash
export TAD_NODE_IMAGE=ghcr.io/OWNER/tad-node:main TAD_CONTROL_IMAGE=ghcr.io/OWNER/tad-control:main
docker compose -f deploy/all-in-one/compose.yaml pull
SKIP_BUILD=1 deploy/all-in-one/run-local.sh
```

The node image has no prompts: give it your sound files as a volume on
`/var/lib/littletad/sounds` (`demo/make-sounds.sh DIR` makes the demo's, in
`en`, `de` or `ru`). On a Mac `run-local.sh` does that itself. While a package
is private, `docker login ghcr.io` first, with a
personal access token (classic) that has `read:packages`.

The version is the git tag; it is written nowhere else
([deploy/version.sh](../version.sh)). A release:

```bash
git tag v1.2.3
git push origin v1.2.3
```

Attach `deploy/one-file/compose.yaml` to the release on GitHub: the quick start
downloads it from the latest one.

Between releases it says how far from the last tag a build is
(`1.2.3-5-gabc1234`: five commits later, at `abc1234`; `-dirty`: with changes
not committed). `tad-node --version` and `tad-control -version` print it, and the
status page shows it for the control plane and each node. A plain
`docker build` without `--build-arg VERSION=…` makes `dev`.

## Your own accounts

On your own machine, the quickest way: copy
[accounts.example.json](accounts.example.json) to `local/accounts.json`
(ignored by git, not sent to `docker build`), fill in your SIP accounts,
and run `deploy/all-in-one/run-local.sh`. It builds the images, finds this
machine's address for `PUBLIC_ADDR`, starts the project `tad-local` with
[compose.local.yaml](compose.local.yaml) and shows whether the nodes were
configured and the accounts registered (`run-local.sh logs`,
`run-local.sh stop`). On a Mac it mounts prompts made with `say` over the
image's. Sound files of your own, from the page or put there by hand, are in
`local/sounds/`: `greeting.wav` there replaces the demo's greeting. The messages
callers leave are in `local/recordings/<node>/voicemail/<mailbox>/`, a WAV and a
JSON file each, and the calls of the last 90 days in `local/calls.jsonl`.
By hand:

```bash
mkdir -p deploy/all-in-one/local/recordings deploy/all-in-one/local/sounds
PUBLIC_ADDR=192.168.1.20 docker compose \
  -f deploy/all-in-one/compose.yaml -f deploy/all-in-one/compose.local.yaml up -d
```

On Linux add `TAD_UID=$(id -u)`: the control plane then runs as you and can
read `local/` (`run-local.sh` does that itself).

- `accounts.json`: as [accounts.json](accounts.json); an
  account with a `registrar` (and `password`) registers at your SIP
  provider, so calls to your number arrive there (protocol.md 3.1).
  `scenario` is a file name next to it, or the document itself; the
  control plane image has the demo's scenarios in `/etc/littletad`.
  `run-local.sh` copies them into `local/` (unless there is a copy
  already) and mounts the folder writable, so the page can edit them.
- `nodes`: the accounts of each node, by node id. A node that is not listed
  is connected and gets none. Each node may also have its own `dial_allow`
  and `dtmf_methods`, in place of the top-level ones. The example gives
  `speedport` the router's number, a trunk of a SIP provider and the demo
  numbers (`menu`, `conf`, `meeting`, `support`, `office`, `voicemail`): one node can
  register at several places.
- `country_code` and `lines`: an account is the SIP identity (the login the
  provider registers), its `lines` the numbers it answers, each with its own
  scenario: `numbers` (exact), `prefixes`, `any` (catch-all). Numbers can be
  written the way you read them (`+49 30 12345678`); the example uses a line
  for the trunk's number. Without `lines` the account answers its `user`
  (SPEC 3.1; the log shows which line and number took each call).
- `allow_from`: an account takes calls from anywhere by default. On a
  server with a public address, let only the provider in:
  `"allow_from": ["registrar"]`, with its other addresses if calls come from
  those too (`["registrar", "192.0.2.0/24"]`). Others get 403, and the
  node's log names the address. Not for Docker on a Mac: there the node
  sees Docker's own address instead of the caller's.
- The operator (key 1 of the demo menu) is the `uri` of the block `operator`
  in `menu.json` and `office.json`, and `dial_allow` has to let it through. For a phone at your
  router, by its internal number: `"uri": "sip:**1@192.168.1.1"` and
  `"dial_allow": ["^sip:\\*\\*[0-9]+@192\\.168\\.1\\.1$"]`. Until then, and
  when nobody answers, the caller gets the answering machine.
- Point the router at port 5060 (the node registers with `PUBLIC_ADDR` and
  its own port).
- Another node: a service in a compose file of your own, like `speedport`
  (own `TAD_NODE_ID`, `TAD_RECORDINGS_DIR`, SIP port and RTP range, published
  the same), and its id under `nodes`. `run-local.sh` reads
  `local/compose.yaml` for this, if it is there. Each node has its own
  status, registrations and calls on the page.
- `tad-node --analyze=FILE` checks a scenario:
  `docker run --rm -v "$PWD/my:/data:ro" --entrypoint tad-node tad-node:demo --analyze=/data/menu.json`.

Logs are JSON, one object per line from the nodes, the control plane and
Caddy (`"app"`: `node`, `control`, `caddy`), for a log collector;
`TAD_LOG_FORMAT=text` gives lines to read by eye (`run-local.sh` sets that
unless you set `TAD_LOG_FORMAT` yourself). The nodes' own variables (apps/tad-node
README, Configuration), such as `TAD_LOG_LEVEL`, can be added to a node's
`environment`.

## Web page

The control plane's page (calls, rooms, the conference buttons) is served
by Caddy; the control plane itself is not published.

| Variable | |
|---|---|
| none | HTTP on :8080 without a password: everybody who reaches it can listen to the messages; SIP accounts cannot be changed |
| `WEB_PASSWORD` | basic auth, user `admin` (`WEB_USER`); hashed with bcrypt at start |
| `WEB_PASSWORD_HASH` | the same with a hash made beforehand: `docker run --rm -it caddy:2 caddy hash-password` |
| `WEB_DOMAIN` | HTTPS for this domain on 443 with a Let's Encrypt certificate; a password is required. Its DNS A record must point at the host, and ports 80 and 443 must reach it: add [compose.public.yaml](compose.public.yaml). `WEB_EMAIL` is given to Let's Encrypt for expiry notices |
| `WEB_PORT` | the host's port for the page (default 8080) |
| `WEB_NODES` | `1`: nodes on other machines may connect, and the page can add them; needs `WEB_DOMAIN`, see below |

On a server with a public address:

```bash
export PUBLIC_ADDR=203.0.113.10 WEB_DOMAIN=pbx.example.org WEB_EMAIL=you@example.org
export WEB_PASSWORD_HASH='$2a$14$…'
docker compose -f deploy/all-in-one/compose.yaml -f deploy/all-in-one/compose.local.yaml \
  -f deploy/all-in-one/compose.public.yaml up -d
```

Messages callers left are in the volume `recordings` (with
`compose.local.yaml` in the folder `local/recordings`), a directory for each
node; `docker compose down` keeps them, `down -v` deletes them. The nodes
and the control plane run under the same user id (10001, or `TAD_UID` with
`compose.local.yaml`), since both write there. Nothing makes copies of them:
that is up to you. "Download all" on the page, or `/api/messages/export` for
a script ([apps/tad-control](../../apps/tad-control/README.md)), gives all of
them in one zip file.

Recordings of rooms are in the same volume, and on the page under Rooms, with
a "Download all" of their own (`/api/room/recordings/export`).

They stay until you delete them. `MESSAGES_DAYS=30` deletes every message and
every recording of a room 30 days after it was made, whether anybody has heard it or not: also those that
are older already when you turn it on, and those a mail server has not taken
yet. The page says so, and next to a message when it has less than a week
left. Copies in your mailbox are not touched.

### A node on another machine

The server has the page, and a node stands somewhere else, next to your router
for example. It connects to the server, so nothing has to be opened where it is,
and calls and their sound do not go through the server.

It gets its accounts, scenarios, rooms and your own sounds from the server, and its calls
are on the page. Messages and recordings of rooms are sent to the server as soon as
they are complete, and then deleted on the node. Without a connection they wait there,
and the page says how many, under Nodes, as soon as there is one again.

On the server set `WEB_NODES=1`, with `WEB_DOMAIN` and a password as above. Then, on
the page, "Add node…" under Nodes asks for a name and shows two files for the
other machine, [compose.yaml](../node/compose.yaml) and `.env`, which has the node's
token. Put them into an empty folder there and run `docker compose up -d`. Last, add a
SIP account on the page, and choose that node in it.

The token is as good as the SIP passwords the node gets for it. It is shown only
once: the server keeps its SHA-256 (`token_sha256` in `accounts.json`). "New token…"
replaces it, and the old one stops working at once. A node without accounts can be
deleted on the page. For all of this the folder of `accounts.json` has to be writable.

In the volume `data` there are the recordings that wait, so they outlive the container.

If the page says that the node is not connected, its log says why (`docker compose
logs node`, in that folder): `404` is a server without `WEB_NODES`, `403` one without any
token, `401` a token that is not valid (any more). After that the node does not try
again until it is restarted, as by `docker compose up -d` with a new `.env`.

**Without the page**, for a server whose settings come from a repository: put the node
under `nodes` in `accounts.json`, and give every node a token by its id, made by
`openssl rand -hex 32`. The same `compose.yaml` starts it; what goes into `.env` is at
its top.

```bash
export WEB_NODES=1 NODE_TOKENS=speedport=TOKEN1,home=TOKEN2   # every node, by its id
export NODE_TOKEN=TOKEN1                                      # the one in this stack
```

The page does not change these tokens. Once `NODE_TOKENS` is set, every node needs
one, the one in the stack too; with tokens made on the page only, it does not.

With a web server of your own in place of Caddy here, tell the control plane its
address, `TAD_NODES_URL=wss://pbx.example.org/v1/node`, and let it pass `/v1/node`
and everything below it without a password, only over HTTPS, and with two headers:
`X-Forwarded-For`, by which the control plane knows that a token is needed, and
`X-Tad-Nodes-Only: 1`, with which it answers with nothing of the page. Recordings
are up to 200 MB long; nginx, for one, has to be told (`client_max_body_size`).

### Mail

The control plane can send a mail about every message, with the recording,
through your account at a mail provider.

"Mail settings…" under Messages on the page sets it up, for Gmail, GMX, iCloud and
others, and sends a test mail before anything is saved. The page needs a
password for that, and the folder of the accounts file has to be writable (as
with `compose.local.yaml`): the settings are in `mail.json` there, readable for
its owner only. The mail password is never shown, and has to be entered again
for another server. "Turn off" deletes them.

Or the deployment sets it, with these variables; then the page shows the
settings and sends a test mail, but does not change them:

| Variable | |
|---|---|
| `SMTP_SERVER` | `host:port` of the provider's server for sending; without it no mail is sent |
| `SMTP_USER`, `SMTP_PASSWORD` | the login there; many providers want an app password |
| `MAIL_FROM` | the sender: an address the provider lets you send from |
| `MAIL_TO` | who gets it: `me@example.org,you@example.org`; `sales=c@example.org` is for the mailbox `sales` only, which then goes to nobody else |
| `PAGE_URL` | the page's address, for a link in the mail (default: `https://WEB_DOMAIN`) |
| `TZ` | the time zone of the times in it, e.g. `Europe/Berlin` (default UTC) |
| `SMTP_TLS` | `off` for a server in your own network without TLS and login |

`run-local.sh` reads them from `local/mail.env` (`chmod 600`: it has a
password), one `NAME='value'` on a line. To see whether it works, use "Send
test mail" on the page, or:

```bash
docker compose -p tad-local -f deploy/all-in-one/compose.yaml exec control tad-control -mail-test
```

Port 465 is TLS from the start, any other one STARTTLS; nothing is sent
without. Some hosting companies block 25, 465 or 587: if the server cannot be
reached, try its other ports or a provider that has 2525 as well.

Messages from before it was turned on are not mailed. While the mail server
cannot be reached the page says so, and the mails follow later: tried again
after a minute, then less and less often, at least every hour. A recording
over 7 MB (some seven minutes) stays on the page only. Mail puts voices and
numbers of callers into your mailbox and your provider's hands: delete them
there too.

### Telegram

The messages can come into a Telegram chat as voice messages, each with who called,
when, and two buttons: "✓ Heard" and "Delete". What you press there counts on
the page, and the other way round.

"Telegram…" under Messages on the page sets it up; the page needs a password for
that:

1. In Telegram write `/newbot` to [@BotFather](https://t.me/BotFather) and choose a
   name. This bot is yours alone.
2. Put the token it answers with into the dialog.
3. Open the link the dialog shows, and press Start. The code in it adds one chat, once,
   within ten minutes. "Add a chat…" makes another one, for somebody else.

The bot answers only these chats, and only chats with one person: in a group
everybody could hear and delete the messages. With several mailboxes you choose which ones a
chat gets; with all of them chosen, it also gets those you add later. `/messages` lists
what is new, `/status` says whether the nodes and accounts are well.

- "Only a notice" under "What a chat gets" keeps the callers out of Telegram: the chat is told
  that there is a message, when, how long and in which mailbox, with the buttons and, if it is known
  (`WEB_DOMAIN` or `PAGE_URL`), a link to the page. Neither number nor recording leaves
  LittleTAD. It is for all chats of the bot, and for messages from then on.
- The bot asks Telegram for news itself: no port has to be open, and no domain is
  needed. Use its token nowhere else, a bot can have only one program.
- Messages from before a chat was added are not sent. What cannot be sent is tried again
  after ten seconds, then less and less often, at least every ten minutes, and the page
  says why.
- Telegram does not tell the bot that you have listened to a voice message, hence the
  button.
- A message deleted here, by you or after `MESSAGES_DAYS`, is deleted in the chat,
  too. Telegram allows that for 48 hours; an older one stays there, and says that it is
  deleted here. Delete it in the chat yourself.
- Voices and numbers of your callers go through Telegram's servers, unless you choose the notice,
  and chats with bots are not end-to-end encrypted.
- "Turn off" deletes the token and the chats here. The token is in the volume `notification`,
  readable for the bot only, and never shown. If somebody else has seen it, `/revoke` at
  @BotFather gives you a new one.

Caddy keeps its certificates in the volume `caddy-data`. Set `WEB_PASSWORD`
or `WEB_PASSWORD_HASH` whenever the page is reachable from outside; the page
can hang up calls, end rooms and play the messages.

## Tests

`tests/all-in-one/run.sh` builds the images, starts the stack without
publishing ports and with a second node
([compose.test.yaml](compose.test.yaml)), calls the demo numbers of both from a container on its network, checks the page, its
password and the JSON logs, and stops the stack: every container must exit
with 0.
