# The parts of LittleTAD

What runs, what each part does, how they talk, and where your data is. "The page"
is the web page of the control plane, where you set everything up and see calls and
messages: [control-panel.md](control-panel.md).

```mermaid
flowchart LR
  P[Your provider<br>or router]
  B[Your browser]
  subgraph one [Your machine or server]
    N[tad-node<br>takes the calls]
    C[Caddy<br>password, HTTPS]
    T[tad-control<br>settings, the page]
    F[(recordings,<br>your sounds)]
    S[tad-speech<br>text to sound file]
    G[tad-notification]
  end
  B -->|"HTTP 8080<br>or HTTPS"| C
  P <-->|"SIP 5060<br>sound 4000–4049"| N
  C -->|HTTP| T
  N <-->|WebSocket| T
  N --- F
  F --- T
  T <-.->|HTTP| S
  T -.->|HTTP| G
  G -.-> X[Telegram]
  T -.-> M[Your mail provider]
```

Dotted lines are there only if you turn that part on. The sound of a call goes between the
provider or router and the node, never through the other parts.

| Part | In one line | Needed |
|---|---|---|
| [tad-node](#tad-node) | answers the phone: SIP, sound, scenarios, rooms, recordings | yes |
| [tad-control](#tad-control) | the control plane: keeps the settings, sends them to the nodes, and has the web page where you change them | yes, to set things up; see [what if it stops](#if-a-part-stops) |
| [Caddy](#caddy) | web server in front of the control plane: asks for the password, and does HTTPS | yes, for changing accounts and scenarios on the page |
| [tad-speech](#tad-speech) | makes sound files from text, when you ask for it on the page; not during calls | no |
| [tad-notification](#tad-notification) | brings the messages into Telegram | no; idle until you give it a token |
| [tad-prompts](#tad-prompts) | brings the ready voice prompts, then exits | no, if you bring every sound yourself |

## tad-node

The media node, in C. It registers your SIP accounts at the provider or router,
takes the calls and does everything a caller hears: plays sounds, understands
the keys callers press (DTMF), runs [scenarios](scenario.md), takes voice messages,
connects to another phone, mixes conference rooms and records them.

- **Gets** its accounts, scenarios and rooms from the control plane, each time it
  connects and after every change.
- **Writes** messages and recordings as files.
- **Ports:** 5060 UDP and TCP for SIP, 4000–4049 UDP for sound: two for each call,
  so 25 calls. They have to be reachable for your router or provider.
- `PUBLIC_ADDR` (`TAD_PUBLIC_ADDR` of the node) is the address it tells others. If
  it is wrong, calls come in and stay silent.

There can be several nodes, each with a name (its id), ports and accounts of its own. A
room is on one node: callers of two nodes do not meet in it.

The **name** is set where the node starts, as `TAD_NODE_ID` in the Compose file: `home` in the
one-file installation, `speedport` in the stack from a clone. In `accounts.json` the node's accounts are
under the same name, in `nodes`; the page takes care of that. For a node on another machine you choose the name in
"Add node…", and it goes into the file `.env` there as `NODE_ID`.

A node can stand on **another machine**: at home next to the router, for example, with
the control plane on a server. It connects to it over HTTPS with a token of its own, so
nothing has to be opened where it is. In the same way
it loads your own sounds from the control plane, sends it messages and
recordings of rooms, and then deletes them on its side.
[How to set it up](../deploy/all-in-one/README.md#a-node-on-another-machine).

```mermaid
flowchart LR
  R[Router at home]
  subgraph two [At home]
    E[tad-node<br>takes the calls]
  end
  subgraph one [Server]
    C[Caddy<br>HTTPS]
    T[tad-control<br>checks the token]
    F[(recordings,<br>your sounds)]
  end
  R <-->|"SIP 5060<br>sound 4000–4049"| E
  E -->|"WebSocket over HTTPS:<br>settings, calls"| C
  E -->|"HTTPS: sends recordings,<br>loads your sounds"| C
  C -->|"HTTP and<br>WebSocket"| T
  T --- F
```

More: [apps/tad-node](../apps/tad-node/README.md).

## tad-control

The control plane, in Go. It reads the accounts file with your SIP accounts,
rooms and the names of the scenarios, sends each node its part, follows the
calls and keeps the list of ended ones. New voice messages it sends by mail or hands to the
Telegram bot, if you want that, and deletes old ones. It has [the page](control-panel.md) and an
HTTP API. What you change on the page is written to the same files.

It has no password of its own and has to stay behind a proxy that asks for one.
No sound of a call goes through it.

More: [apps/tad-control](../apps/tad-control/README.md).

## Caddy

A web server that is not ours, set up by a script in the Compose file. It is the
only part that publishes the page: port 8080, or 80 and 443 with a certificate
from Let's Encrypt if you set `WEB_DOMAIN`. It asks for the user (`admin`) and
your `WEB_PASSWORD`. It does not let anybody reach the nodes' channel, unless
`WEB_NODES=1` opens it for nodes on other machines: then only over HTTPS, and only
with a token.

More: [deploy/all-in-one, Web page](../deploy/all-in-one/README.md#web-page).

## tad-speech

Makes a sound file from a text you write on the page ("From text" under Sounds), with
[Piper](https://github.com/OHF-Voice/piper1-gpl). It does not speak in calls: they play
the finished file. Off by default; `COMPOSE_PROFILES=speech`
turns it on. It runs on a network without a way out: the text stays on your
machine. A container `voices` loads the voices once, 60 MB each, and exits.

More: [apps/tad-speech](../apps/tad-speech/README.md).

## tad-notification

Sends new messages as voice messages into Telegram chats, through a bot that you make
yourself and that is yours alone. What you press in a chat, "✓ Heard" or "Delete", the control
plane does. Without a token it does nothing and contacts nobody. It asks Telegram for news itself,
so no port has to be open. It can also send only a notice, without number and recording.

It is built for more than one messaging service; Telegram is the only one so far. Mails are
not its work: the control plane sends them itself. How to turn it on: [control-panel.md, Telegram](control-panel.md#telegram).

More: [apps/tad-notification](../apps/tad-notification/README.md).

## tad-prompts

Only the sound files of the ready prompts ("Please enter your PIN" and the like), in
English, German and Russian. In the one-file installation it copies those of
`PROMPT_LANG` into a volume at the start and exits; "Exited (0)" is right for it.

## Two ways to install it

The parts are the same in both; the difference is where the files come from.

**With one file**, if you just want to use it. You copy one
[Compose file](../deploy/one-file/compose.yaml) and a password, and Docker loads the finished
images. It starts empty: you add your SIP account on the page, and change everything else
there, too. How to: [Quick start](../README.md#quick-start-an-answering-machine-for-your-home-number).

**From a clone of this repository**, if you want to change the code, run several nodes on one machine, or
keep accounts and scenarios as files of your own. `deploy/all-in-one/run-local.sh` builds the
images on your machine and takes the files from `deploy/all-in-one/local/`. The page works the
same. How to: [deploy/all-in-one](../deploy/all-in-one/README.md).

## Where your data is

Volumes of the one-file installation (with `run-local.sh` the same is in
`deploy/all-in-one/local/`):

| Volume | What | Worth a backup |
|---|---|---|
| `config` | `accounts.json` (SIP accounts **with passwords**, rooms with PINs), the scenarios, `mail.json` (**with password**), `calls.jsonl` (ended calls, 90 days) | yes |
| `recordings` | `<node>/voicemail/<mailbox>/` messages, `<node>/rooms/<room>/` recordings of rooms: a WAV and a JSON file each | if you want to keep them |
| `sounds` | your own sound files | yes |
| `notification` | the **token** of your bot, which chats get messages, and what was sent | no: a new token and a new code are quicker |
| `prompts` | the ready prompts | no, comes again |
| `voices` | voices for speech from text | no, comes again |
| `caddy-data` | certificates | no, comes again |

A node on another machine has a volume `data` there, with the recordings that are not on the
server yet, and a copy of your own sounds.

There is no database. `docker compose down` keeps the volumes, `down -v`
deletes them **all**. Messages and recordings stay until you delete them, or for
`MESSAGES_DAYS`. Nothing makes a copy by itself: "Download all" on the page gives
messages and recordings as zip files.

## What happens when somebody calls

1. The provider or router sends the call to the node, which is registered there.
2. The node looks which account, and which of its numbers, was called, and takes the
   scenario of that number. If nothing answers this number, the call is refused (404).
3. It goes through the scenario step by step by itself, and tells the control
   plane what happens: that is what you see under Calls.
4. A message ends when the caller hangs up, presses a key or is silent for some
   seconds. Only then is it in `recordings`, on the page, mailed, and sent to
   Telegram. From a node on another machine it goes to the server first.

A change on the page is for the next call. Calls that are on are not cut off.

## If a part stops

| Stops | Calls | The page |
|---|---|---|
| tad-control | go on, and new ones are answered: the node keeps its accounts and scenarios. A node that is **restarted** meanwhile has none until the control plane is back | does not open |
| tad-node | are cut off; nobody answers until it is back | says "not connected" |
| Caddy | go on | does not open |
| tad-speech | go on | "From text" does not work |
| the connection to a node on another machine | go on there, and new ones are answered | says "not connected". Recordings wait on the node and come later |
| tad-notification, or Telegram | go on | says so; the messages follow later |
| the mail server | go on | says so; the mails follow later |

## Who can reach what

- From outside your network only the provider has to reach the node, never anybody
  the control plane (port 8080 inside the stack). Put the page on the
  internet with `WEB_DOMAIN` and a good password, or not at all.
- A node with a public address should take calls only from the provider:
  `allow_from` ([deploy/all-in-one](../deploy/all-in-one/README.md#your-own-accounts)).
- No call goes **out** unless `dial_allow` has its number. It is empty at first,
  because a stranger's calls abroad would be on your bill.
- Inside the stack the channel between node and control plane is not encrypted and is not
  reachable from outside. A node on another machine comes through Caddy: encrypted, and
  with a token that is as good as your SIP passwords.
- The bot answers only the chats you have added. It has no password itself, and only
  the control plane is on its network. Voices and numbers of your callers go through
  Telegram's servers once it is on, unless you choose that chats get only a notice.

## Words

| Word | Means |
|---|---|
| account | a SIP login at a provider or router |
| line | a number, or several, that an account answers, with a scenario of its own |
| scenario | what a caller goes through, as steps |
| step, block | one thing in it: play, menu, take a message… On the page "step", in the file "block" |
| mailbox | a name under which messages are kept |
| room | a conference |
| host | who a room can wait for, known by a PIN of their own |
| node | one running tad-node |
| token | what a node on another machine, or your bot, shows instead of a password |
| chat | one person's conversation with your bot |
| drain | take no new calls and let the current ones end, before a restart |
