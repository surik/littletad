# The control panel

The control plane has a web page, called "the page" below. Everything you do from day
to day is there. This goes through it tab by
tab. What is behind it: [components.md](components.md).

- [Open it](#open-it)
- [What is the same everywhere](#what-is-the-same-everywhere)
- [Calls](#calls) · [Rooms](#rooms) · [Voice messages](#voice-messages) · [Accounts](#accounts) ·
  [Scenarios](#scenarios) · [Sounds](#sounds) · [Nodes](#nodes)
- [Something cannot be changed](#something-cannot-be-changed)

## Open it

`http://localhost:8080`, from another computer or a phone the address of the
machine instead of `localhost`. The user is `admin`, the password your
`WEB_PASSWORD`. It works on a phone, too, and follows its light or dark setting.

First time? In this order:

1. **Accounts**, "Add account…": your number. It should say "registered".
2. Call it and leave a message. It is under **Messages**.
3. **Sounds**: put your own greeting in place of `greeting.wav`.
4. **Scenarios**, if an answering machine is not enough.

## What is the same everywhere

- **It updates itself** every 2 seconds. There is nothing to reload.
- **What is wrong** is on top of every tab: an account that is not registered,
  with the likely reason, a node that is not connected or takes no new calls.
- **The numbers on the tabs**: calls now, rooms, new messages, accounts
  registered of all (`2/2`), nodes connected of all.
- **JSON**, at the top: what the page knows, for scripts (`/api/status`).
- **Each tab has an address**, such as `/#messages`, for a bookmark.
- With more than one node a column "Node" says where something is.

Saving takes effect at once, for the next call. If a node refuses a change,
it is taken back and the page says why.

## Calls

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="images/status-dark.webp">
  <img src="images/status-light.webp" alt="The tab Calls: a room with three callers, two calls outside it, and the calls that ended">
</picture>

**Live.** Each room somebody is in is a card with its people; below are the calls
outside rooms, with the step each one is in and the keys pressed.

| Button | Does |
|---|---|
| Mute, Unmute | the others do not hear this caller; the caller still hears them |
| Remove | hangs up one caller |
| Call a number… | calls somebody into the room, through the account you choose. Needs `dial_allow`, [below](#calls-out); your provider charges for the call |
| End room | hangs up everybody in it |
| Hang up | ends a call outside a room |

"waiting for the host" on a room means that the others hear music. "host" and "listener"
mark people who came in with that PIN.

**Recently ended.** The last 20, with how long they talked and why they ended.
If somebody was asked for a message and left none, it says why: "only silence was heard" or
"too short".

## Rooms

![The tab Rooms: two rooms with their PINs, and a recording](images/page-rooms.webp)

A room is a conference with a name and a PIN. One phone number does for all rooms: the
PIN decides which one a caller joins. For that the number needs a scenario with the step
"Conference room"; "Conference with a PIN" under Scenarios is ready-made.

"New room…" and "Edit…":

<img src="images/page-room.webp" alt="The form of a room" width="420">

| Field | |
|---|---|
| Name | for you and for the invitation |
| PIN | 4 to 8 digits. Easy ones such as 1234 are refused, and no PIN may begin with another |
| PIN for listening only | who uses it hears the room and is not heard. Optional |
| At most | how many people the room takes, 10 if you leave it open. The host gets in even when it is full |
| PIN of the host | optional; needed for the next two. It can also be typed in the room: who began as a guest becomes the host |
| The others hear music until the host is there | nobody hears anybody before |
| The room ends when the host leaves | after 30 seconds, in case the call only dropped |
| Recording | "Always": everybody is told before they join. It begins when two can talk. Turned on during a conversation, it is for the next one. Ask what the law where you live wants besides |

**Copy invitation…** has a text to send: the number, the keys on the way, the PIN, and a
line "One tap" that a phone dials by itself. With [mail](#mail) set up you can send it
from there. If the number leads straight into a room, there is no PIN in it. A number that looks
like `**71` is an internal one of your router: give the account its "Number people
call" first.

**Delete** is in the form. A room that a scenario names cannot be deleted before that
step is changed.

**Recordings** are below the rooms once there are any: Play, Delete, and "Download
all" as a zip file. They are not mailed or sent to Telegram.

If numbers of two nodes lead into one room, its card says so: these are two separate
conversations. Give everyone the same number.

## Voice messages

The tab "Messages": what callers left, new ones marked. **Play** marks a message as heard. **Delete** is for good.
**Download all** gives a zip file and changes nothing. With `MESSAGES_DAYS` set,
messages are deleted after so many days, heard or not; the last week before that the page
says when.

"Mailbox" is the one named in the scenario's step. A node keeps at most 100 messages in
each, unless the scenario says otherwise; after that callers hear that it is full.

### Mail

"Mail settings…" sends every new message to you, with the recording. Mail and Telegram work side by
side.

| Field | |
|---|---|
| Gmail, GMX, iCloud, Other | the first three know their server. Gmail and iCloud want an app password, not your usual one; GMX wants access for other programs turned on first |
| Login, Password | of the account it is sent from. The password is never shown again |
| Sender, if it differs | an address this account may send from |
| Send to | several with commas. `sales=c@example.org` is for the mailbox `sales` only |
| Address of this page | for a link in the mail |

"Send test mail" tries what is in the form and saves nothing. "Turn off" deletes the settings.
Messages from before are not mailed. A recording over 7 MB, about seven minutes, stays on the page only.

### Telegram

"Telegram…" brings every new message into a chat as a voice message, with who called
and when. Or only a notice that there is one, if the callers shall stay out of Telegram.

<img src="images/page-telegram.webp" alt="The Telegram settings: what a chat gets, two chats, and the mailboxes each one gets" width="420">

1. In Telegram write `/newbot` to @BotFather, and choose a name. This bot is yours alone.
2. Put the token it answers with into the form and press "Connect".
3. "Open in Telegram", then press Start there. Or send the bot the code that is shown. It adds
   one chat, once, within ten minutes.

| On the page | |
|---|---|
| What a chat gets | "The recording, and who called", or "Only a notice, without number and recording": when, how long, which mailbox, and a link to the page if its address is known. For all chats, and for messages from then on |
| Add a chat… | a new code, for somebody else |
| The mailboxes of a chat | only if there are several. With all of them chosen, the chat also gets those you add later |
| Send a test | a text to every chat |
| Remove | this chat gets nothing any more |
| Turn off | deletes the token and the chats here. What is in the chats stays there |

| In the chat | |
|---|---|
| ✓ Heard | the message is not new any more, on the page either. Telegram does not tell the bot that you have listened |
| Delete | asks once more, then deletes it here, too, for good |
| `/messages` | what is new |
| `/status` | whether nodes and accounts are well |

It works the other way round as well: what you hear or delete on the page changes in the chat.
After 48 hours Telegram does not let a bot delete what it sent; then the message there only says
that it is deleted here.

Only chats with one person work, no groups, and nobody else gets an answer. Messages from
before a chat was added are not sent, and neither are recordings of rooms. Voices and
numbers go through Telegram's servers, unless the chats get only a notice, and chats with bots
are not end-to-end encrypted.
More: [deploy/all-in-one, Telegram](../deploy/all-in-one/README.md#telegram).

## Accounts

Your SIP logins, each with its state, the numbers it answers and the scenario of each.

<img src="images/page-account.webp" alt="The form of a new SIP account" width="420">

"Add account…" asks first what you have:

- **Speedport**: in the router add an IP phone; it shows the values.
- **easybell**: the SIP login of the number, from my.easybell.
- **Other provider**: anything else, also a FRITZ!Box (not tested yet).

| Field | |
|---|---|
| Internal number, SIP user name | whom the calls are for |
| User name, Login name | for the password, if it differs from that |
| Router address, Server (registrar) | where it registers |
| Domain, Transport | only if your provider says so |
| Your number | needed if the provider sends the number with a call, not the user name |
| Number people call | behind a router: your real number, for this page and invitations. Nothing else changes |
| What answers | the scenario |
| Name on this page | cannot be changed later |

| State | Means |
|---|---|
| registered | calls to this number arrive here |
| failed, 401 or 403 | user name or password is wrong |
| failed, 404 | the server does not know this user; on a router, no phone has this internal number |
| failed, 408 | nobody answers at this address |
| pending | has not tried yet, or its node is not connected |

Editing keeps the password if you leave it empty, unless the server changes: then it has to be
entered again. **Delete** lets calls that are on go on. Several numbers on one account, each
with its own scenario, are set in the node's [Config](#nodes).

"Local accounts" have no registrar; only phones in your network reach them.

## Scenarios

What callers get. The list says what each scenario does and which accounts answer with it.
Nobody gets a new one until you choose it in an account, under "What answers".

**New scenario…**

| Ready-made | |
|---|---|
| Answering machine | a greeting, a tone, the message |
| Conference with a PIN | asks for the PIN of a room. If there is no room yet, the first one is made with it |
| Opening hours | one greeting when open, another when closed |
| Menu | 1 for the conference, 2 for a message: a beginning to change |

Or "From a file": one you downloaded before, or wrote ([format](scenario.md)).

**Edit…** opens it as the steps of a call, from top to bottom:

<img src="images/page-steps.webp" alt="A scenario as steps: ring first, a menu, a conference" width="560">

- "Edit" on a step opens its form, "Done" closes it. The blue names say where a caller goes
  next; press one to get there.
- To add a step, choose "New step…" wherever you choose where to go.
- "Begin calls here", in a step's form, makes it the first one.
- Steps under "Nothing leads here yet" are kept, but no caller gets there.
- **Save** is for the next call. What a node would refuse is said before.
- **JSON** shows the same as a file. Rare settings are changed there only.

| Step | What for |
|---|---|
| Ring first | lets the phones at home ring before it answers, 60 s at most |
| Play a message | plays a sound, then goes on |
| Menu | the caller presses a key |
| Take a message | the answering machine |
| Conference room | any room by its PIN, only some rooms by their PINs, or one room without a PIN |
| Opening hours | one way when open, another when closed; holidays as `12-25` for every year or `2027-03-26` for one |
| Call someone | connects the caller to a phone, and has a way out if nobody answers. Needs `dial_allow` |
| Ask for a PIN | lets on only who types a right one. For rooms use "Conference room" |
| Tone | ringing or busy |
| Wait | some seconds of nothing |
| Transfer | hands the call over and is out of it. Needs `dial_allow` |
| Hang up | ends the call, or refuses it with a code if nothing has answered yet |

**Download** gives the file: keep a copy before larger changes. **Delete** is there only for a
scenario that no account has.

## Sounds

Every sound the scenarios play, and where. "the node's" is a ready prompt; "yours" is played in
its place.

- **Use your own…** and **Replace…** change a sound under its name: every scenario that
  plays it has the new one with the next call.
- **New sound…** is for one with a new name. Choose it in a step afterwards.
- **Delete** takes yours away. If there is a ready one of that name, callers hear it again.

| A sound comes from | |
|---|---|
| Record | the microphone. Browsers allow this on `localhost` or over HTTPS only |
| From a file | anything your browser can play. It is made right for the phone here |
| From text | a voice speaks it on your machine. There only if [tad-speech](components.md#tad-speech) runs |

Five minutes at most. Listen to it before you save.

Two are played without being in a scenario: `room_recorded.wav` before a room that is
recorded, and `wait_host.wav` before the music (`hold.wav`) in a room that waits for its host. For your own,
use "New sound…" with exactly that name.

## Nodes

The programs that take the calls: state, calls now and at most, CPU, version. "2 recordings
not here yet" is about a node on another machine that is still sending them.

| Button | Does |
|---|---|
| Config | its part of the accounts file, as JSON |
| Drain | it takes no new calls and lets those that are on end, before an update. It cannot be undone: restart the node |
| Add node… | a node on another machine, below |
| New token… | replaces the token of such a node. The old one stops working at once: put the new one into `.env` there and run `docker compose up -d` |
| Delete | a node without accounts. Recordings that still wait on it do not get here any more |

### A node on another machine

The control plane is on a server, and a node at home next to the router. The node connects by itself, so
nothing has to be opened at home. "Add node…" is there only if the server has a domain and
`WEB_NODES=1` ([how to](../deploy/all-in-one/README.md#a-node-on-another-machine)).

<img src="images/page-node.webp" alt="The form that adds a node" width="420">

1. Give it a name, the local address of that machine, and the language of the prompts.
2. Put the two files the page then shows, `compose.yaml` and `.env`, into an empty folder on that
   machine. `.env` is shown only this once: the token in it opens your SIP passwords.
3. Run `docker compose up -d` there. The page says when the node is connected.
4. Add a SIP account, and choose this node in it.

Its calls, messages and recordings are on the page like all others, and your own sounds get there by
themselves. Without a connection it goes on answering, and messages wait there and come later. Only if it is
restarted meanwhile, it answers nothing until the server is back.

### Calls out

**Allowing calls out** is done in Config only, on purpose. `dial_allow` is a list of patterns for the
addresses a node may call. For one phone at your router:

```json
"dial_allow": ["^sip:\\*\\*1@192\\.168\\.2\\.1$"]
```

and for German landlines and mobiles see
[apps/tad-control](../apps/tad-control/README.md). An empty list allows nothing.
Passwords show as `********`; leave them so to keep them.

## Something cannot be changed

"view only" next to a title says why:

- **The page has no password.** Set `WEB_PASSWORD`: without it accounts, rooms,
  scenarios and mail cannot be changed.
- **The file cannot be written.** It is mounted read-only, or belongs to another user.
  A server whose settings come from a repository may have that on purpose: change
  them there.
- **Mail is set by the environment** (`SMTP_SERVER`): change it there.
- **Nodes are set by the deployment** (`NODE_TOKENS`): the page does not change their tokens.

Telegram needs only the password: the bot keeps its settings itself, so it can be set up even
where the files are read-only.
