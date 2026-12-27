# LittleTAD demo: try the IVR and PIN conferences by hand

Runs tad-node natively on a Mac with a small IVR menu and conferences
by PIN, with voice prompts made by macOS text-to-speech.

```bash
demo/run.sh            # builds on first run, generates prompts, starts the server
```

It prints the addresses to call, for example:

```
  IVR menu:            sip:menu@192.168.1.10
  Conference by PIN:   sip:conf@192.168.1.10
  Meeting for three:   sip:meeting@192.168.1.10 (PIN 1234)
  Office with hours:   sip:office@192.168.1.10
  Answering machine:   sip:voicemail@192.168.1.10
```

Ctrl-C stops the server. On the first start macOS may ask whether
`tad-node` may accept incoming connections: allow it, or phones on the
network cannot reach it.

## Softphone

The demo server does not accept registrations, so the client must be able
to call a SIP address directly.

### baresip (simplest)

A console SIP client that dials any address, no registration needed:

```bash
brew install baresip
mkdir -p ~/.baresip && echo '<sip:demo@127.0.0.1>;regint=0' >> ~/.baresip/accounts
baresip
```

`regint=0` turns registration off. Inside baresip:

| Input | |
|---|---|
| `/dial sip:menu@<ip>` | call the IVR menu |
| `/dial sip:conf@<ip>` | call the conference by PIN |
| `0`–`9`, `*`, `#` | DTMF during a call |
| `/hangup` | hang up |
| `/quit` | exit |

Audio goes through the Mac's default microphone and speakers.

### Linphone and other GUI softphones

Recent Linphone versions want an account with a password. Any username and
password will do, with the Mac's IP as the domain and transport **UDP**:
registration fails, but calls to `menu` and `conf` may still go through.
A phone in the same Wi-Fi network works as a second participant.

## What to try

`sip:menu@…` (`menu.json`):

| Key | Result |
|---|---|
| 1 | the operator (below); busy, no answer for 20 s or nobody there: the answering machine |
| 2 | conference: enter a four-digit PIN |
| 3 | the opening hours, and whether we are open now (Monday to Friday 9–18, Berlin time), then back to the menu |
| 4 | the answering machine: leave a message; say nothing and you are back in the menu |
| 5 | how the line answers outside its opening hours: leave a message, or say nothing and you are back in the menu |
| 0 | goodbye and hang up |
| other | "invalid choice", back to the menu; after the fifth time goodbye |
| none for 60 s | goodbye and hang up |

The PIN may be entered wrong three times; after that, or after 30 s
without a key, the call ends with a goodbye.

The operator is whatever answers at the `uri` of the block `operator` in
`menu.json` (and in `office.json`): `sip:operator@127.0.0.1:5070`, a second softphone on the same
machine that listens on port 5070. Put another address there, for example a
phone in your network, and restart. With the control plane (below) its
`dial_allow` has to let the address through as well; it is empty in
`accounts.json`, so there key 1 goes to the answering machine.

`sip:conf@…` (`conf.json`) asks for the PIN right away. Everyone who enters
the same PIN is in the same room (`room-<PIN>`); a wrong-length PIN is
asked again. Up to 10 members per room (`max_room_members` in `node.json`).

`sip:meeting@…` (`meeting.json`) is a conference line of your own: one room
with a fixed PIN, `1234`, for three. Three wrong PINs, or 30 s without a key,
end the call; a fourth caller hears that the conference is full. Before you put
it on a real number, change the PIN (`accept`, a list, so there can be several)
and, if you like, how many fit (`max_participants`).

To try it at home with a number of your router: give the account that
registers there the scenario `meeting.json`, and call that one number from all
three phones, for example a mobile, a phone at the router and a softphone. It
has to be the same node: rooms are not shared between nodes. A home line often
carries two outside calls at a time, so the third phone should call from inside
(by the router's internal number). All three should hear each other, and the
status page shows the room `meeting` with three members.

`sip:office@…` (`office.json`) is a line with opening hours, Monday to Friday
9–18, Berlin time. Open, it says hello and calls the operator; nobody there,
the caller leaves a message. Closed, it says when we are open and takes a
message, on public holidays with other words. Holidays that move, like
Easter, are listed with their year: `office.json` has the nationwide ones of
Germany for 2027. To hear the closed line in the daytime press 5 in the menu,
or change `week`.

`sip:voicemail@…` (`voicemail.json`) is an answering machine: a greeting (any
key skips it), a beep, then your message, until you hang up, press `#` or
say nothing for 5 s. The messages are WAV files in
`recordings/voicemail/main/`; with the control plane (below) they are on its
page.

DTMF works as RFC 4733 (the softphone default), SIP INFO or in-band tones.

## With the control plane

```bash
demo/run.sh --remote
```

The same numbers, but the accounts come from the control plane prototype
in `apps/tad-control/` (Go, needs `brew install go`): it reads
[accounts.json](accounts.json) and sends the node each account with its
scenario (`menu.json`, `conf.json`, `meeting.json`, `office.json`, `voicemail.json`, and `support.json` for
`sip:support@<ip>`, hold music). The node runs the calls and reports them;
the status page at http://localhost:8080 lists the connected node with its
load, accounts, and live calls with the scenario block each one is in.

Stop the control plane while the server runs (`kill` the `control`
process): calls go on, and new calls still work, since the node has the
accounts and their scenarios. The server reconnects by itself once the
control plane is back, and sends it the ends of the calls it missed.
Draining the node (`curl -X POST 'localhost:8080/api/drain?node=demo'`)
makes it refuse new calls with 503 and report on the status page when the
last call has ended.

## A second participant without a second phone

```bash
python3 demo/bot.py --host <ip> --pin 1234
```

The bot calls `conf` (with `--user meeting` the meeting), enters the PIN and keeps talking (it loops
`sounds/bot.wav`) until Ctrl-C. Call in with the same PIN to hear it, with
another PIN to check that rooms are separate. Several bots can join.

## Files

| File | |
|---|---|
| `node.json` | port 5060/udp, accounts `menu`, `conf`, `meeting`, `office` and `voicemail`, log level 4 to the console |
| `menu.json`, `conf.json`, `meeting.json`, `office.json`, `voicemail.json` | the scenarios ([format](../docs/scenario.md)); edit and restart to experiment |
| `accounts.json`, `support.json` | the accounts the control plane sends (`run.sh --remote`), with their scenarios |
| `make-sounds.sh` | the prompt texts in English, German and Russian (`PROMPT_LANG=en`, `de`, `ru`; English by default) and their synthesis into `sounds/`: `say` on a Mac, espeak-ng elsewhere; also used by the compose stack's node image, and with Piper by the image `tad-prompts` |
| `bot.py` | the conference bot, built on the test client in `tests/sip/lib` |

Check a scenario after editing it:

```bash
cd demo && ../apps/tad-node/build/tad-node --analyze=menu.json
```
