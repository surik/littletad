# Call scenarios

A scenario says what happens on a call when the node drives it itself:
normally for an account the control plane sent with
`accounts[].scenario` (protocol.md 3.1), while the control plane follows
the call through its events (`call.block` names each block entered); or
for an account of the configuration file (its `scenario`, a file name or the document itself); or as
the fallback of an account the control plane drives itself. It is a JSON
document made of **blocks**.

## 1. Document

```json
{
  "format": 1,
  "start": "main",
  "blocks": {
    "main": {"type": "menu", "...": "..."},
    "info": {"type": "message", "...": "..."}
  }
}
```

| Field | Meaning |
|---|---|
| `format` | 1 |
| `name` | optional: what the scenario is called, text for people |
| `start` | id of the first block |
| `blocks` | block id → block. Ids: letters, digits, `-`, `_`; at most 31 characters; at most 256 blocks |

Every block has `type`, may have `name` (text for people) and `ui` (any
JSON, kept for the editor, ignored by the node); the document may have `ui` too. Any other field not listed
for its type is an error, so a typo is found when the scenario is loaded,
not during a call.

A field that names another block (`next`, `failed`, …) must name one that
exists. Where it is optional and absent, the call is hung up at that point.

## 2. How a call runs

- The scenario starts when the call arrives, before it is answered.
- An `answer` block answers it. Any other block except `wait`, `hangup`
  and `hours` answers the call first if nothing has (200 OK), and starts
  after the caller has confirmed the answer and a short pause (`pause_ms` of
  `answer`).
- A block runs until it says where to go next. Blocks that never finish on
  their own (`room`, a connected `dial`, `transfer`, a looping `message`)
  hold the call until it ends.
- When the caller hangs up the scenario stops.

## 3. Blocks

### `answer`

| Field | Default | Meaning |
|---|---|---|
| `ring_s` | 0 | send 180 Ringing and wait this long (0–60 s) |
| `pause_ms` | 500 | silence after the answer, before `next` starts (0–5000 ms) |
| `next` | | then answer (200 OK) and go here |

The pause is for callers from a mobile phone: their network opens the audio a
moment after the answer, and without it they miss the first word. A key
pressed in the pause ends it. A call answered by another block has the
default pause. There is no pause before a `room`, unless it asks for a PIN.

### `message`

| Field | Default | Meaning |
|---|---|---|
| `files` | | sound files, played one after another (1–16) |
| `loop` | false | play them again and again; the block never finishes |
| `next` | | after the last file |

### `menu`

The caller picks an option with the keypad.

| Field | Default | Meaning |
|---|---|---|
| `prompt` | | `{"files": [...], "loop": false}`, played when the block starts |
| `options` | | `[{"keys": "1", "next": "info"}, ...]`, 1–32 options |
| `invalid` | ask again | what to do with input that matches no option: `{"files": [...], "next": id}`; both fields optional; without `next` the menu starts again (the prompt too) |
| `attempts` | 0 | after this many invalid inputs the call goes straight to `exhausted` (the last one is not answered with the `invalid` prompt); 0 = no limit |
| `exhausted` | | where to go when they are used up |
| `silence` | wait forever | `{"s": 60, "next": id}`: no key for that long (1–3600 s) |

### `input`

The caller types a number: a PIN, an extension, an account.

| Field | Default | Meaning |
|---|---|---|
| `prompt` | | as in `menu` |
| `digits` | | exactly this many digits (1–32) … |
| `mask` | | … or input matching a mask (4.1) … |
| `until` | | … or digits up to this key (`#` or `*`), without the key; `max` (default 32) limits them |
| `accept` | any | the only valid inputs, e.g. `["1234", "5678"]` (1–32): a PIN. Others are `invalid`, once they are complete, so the caller does not learn which digit was wrong |
| `save_as` | `digits` | variable that gets the input (4.2) |
| `next` | | after valid input |
| `invalid`, `attempts`, `exhausted`, `silence` | | as in `menu` |

Exactly one of `digits`, `mask`, `until`.

### `tone`

| Field | Default | Meaning |
|---|---|---|
| `tone` | | `"ringback"`, `"busy"`, `"congestion"`, or `{"freq": [425, 0], "on_ms": 1000, "off_ms": 4000}` |
| `s` | 0 | how long; 0 = until a key or the end of the call |
| `next` | | after `s` |
| `any_key` | | a key ends it early and goes here |

### `room`

| Field | Default | Meaning |
|---|---|---|
| `room` | | room id (1–63 characters after expansion; variables allowed) |
| `role` | `speaker` | or `listener`: hears the room and is not heard |
| `muted` | false | |
| `max_participants` | node setting | the member limit, if this call creates the room |
| `announce` | | files played to the caller before joining |
| `full` | | where to go when the room is full. Without it an unanswered call is rejected with 486, an answered one is hung up |

The call stays in the room until it ends.

If the room has a host (`host_pin`, [protocol.md](protocol.md) 3.1), a caller
becomes the host by typing that PIN, before or in the room; the first 40 keys
count. If the room waits for its host, the caller hears `wait_host.wav` instead
of `announce`, then music (`hold.wav`) until the host is there. Your own sounds
of these names replace them.

If the room is recorded (`record`, same place), the caller hears
`room_recorded.wav` first, and the PIN of the host does not skip it.

With `by_pin` the caller says which room, by typing its PIN. The rooms and
their PINs are not in the scenario: the control plane sends them (`rooms` in
[protocol.md](protocol.md) 3.1; on its page, the tab Rooms), so one number and
one scenario do for all of them. A node without them takes no PIN for right.

```json
"conference": {"type": "room", "by_pin": true,
  "prompt": {"files": ["enter_pin.wav"]}, "invalid": {"files": ["pin_wrong.wav"]},
  "attempts": 3, "exhausted": "bye", "announce": ["joined.wav"]}
```

| Field | Default | Meaning |
|---|---|---|
| `by_pin` | false | ask for the PIN; then without `room`, `role` and `max_participants`, which the room of the PIN sets |
| `rooms` | all | with `by_pin`: a list of room ids, only their PINs are right |
| `prompt`, `invalid`, `exhausted`, `silence` | | as in `menu` |
| `attempts` | 3 | as in `menu` |
| `muted`, `announce`, `full` | | as above |

A right PIN is taken at once. A wrong one is told when it is as long as the
longest PIN, at `#`, or after a pause of 2.5 s. The PIN is not kept in a
variable and not reported in events.

### `dial`

Call someone and connect the caller to them.

| Field | Default | Meaning |
|---|---|---|
| `uri` | | SIP URI to call (variables allowed) |
| `timeout_s` | 60 | give up after this long (1–600) |
| `play_to_callee` | | files played to the called party when they answer |
| `failed` | | busy, no answer, error or timeout: go here, the caller stays on the line |

When the called party answers, both hear each other until one hangs up;
then the other is hung up too.

### `record`

An answering machine: a greeting, a beep, then the caller's message.

```json
"message": {"type": "record", "prompt": {"files": ["greeting.wav"]},
            "mailbox": "main", "next": "thanks", "empty": "end", "full": "mailbox_full"}
```

| Field | Default | Meaning |
|---|---|---|
| `prompt` | none | `{"files": [...]}`, the greeting; any key skips it (no `loop`) |
| `mailbox` | `main` | where the message goes: letters, digits, `-`, `_`; at most 31 characters |
| `beep` | true | a tone before the recording begins |
| `until` | `#` | the key that ends the message (`#` or `*`) |
| `max_s` | 120 | the message ends after this long (1–600) |
| `silence_s` | 5 | … or after this much silence (1–60); 0 = never |
| `min_s` | 0 | a message shorter than this, from the first sound to the last, is thrown away (0–60); 0 keeps a single word |
| `max_messages` | 100 | how many messages of this node the mailbox holds (1–1000) |
| `next` | | after a message |
| `empty` | | nobody spoke; nothing is kept |
| `full` | | the mailbox was full when the block began (the greeting is not played then), or the recording could not be started |

Hanging up ends the message and keeps it. Only the caller is recorded, not
the greeting nor the beep. The message is a file on the node, with a note of
who called and when (protocol.md 6.1.1). The control plane's page lists and
plays the messages if it sees the node's recordings directory or the node sends them
(`TAD_FILES=remote`), and deletes
old ones if told to (`-messages-days`).

### `transfer`

| Field | Meaning |
|---|---|
| `uri` | REFER the caller to this URI; the call ends when the transfer succeeds |

### `wait`

| Field | Meaning |
|---|---|
| `s` | seconds, 1–3600 |
| `next` | then go here |

### `hangup`

| Field | Default | Meaning |
|---|---|---|
| `code` | 486 | status for a call that is not answered yet (400–699); an answered call gets BYE |

### `hours`

Opening hours: goes on at once to `open`, `closed` or `holiday`, by the
time in the block's own time zone (not the node's). It does not answer the
call, so a closed line can still refuse it (`hangup` with `code` 480).

```json
"when": {"type": "hours", "timezone": "Europe/Berlin",
         "week": {"mon": ["09:00-12:00", "13:00-17:00"], "tue": ["09:00-17:00"],
                  "sat": ["10:00-14:00"]},
         "holidays": ["12-24", "12-25", "12-26", "01-01", "2027-03-26"],
         "open": "main", "closed": "after_hours", "holiday": "holiday_msg"}
```

| Field | Default | Meaning |
|---|---|---|
| `timezone` | | an IANA time zone, e.g. `Europe/Berlin`, `Europe/London`, `UTC`; summer time follows the zone's rules |
| `week` | | weekdays `mon` … `sun`, each with up to 8 spans `"HH:MM-HH:MM"` (from before to, to at most `24:00`). A day not listed, or with `[]`, is closed. A span over midnight is two: `"fri": ["22:00-24:00"], "sat": ["00:00-02:00"]` |
| `holidays` | none | up to 64 dates when the line is closed whatever the week says: `"2027-03-26"` once, `"12-25"` every year |
| `open` | | where to go during the spans |
| `closed` | | where to go outside them |
| `holiday` | `closed` | where to go on a holiday |

Public holidays are not built in: list the ones of your region (moving
ones, like Easter, with their year). Hours blocks may follow each other,
but not lead back to themselves without another block in between.

The node reads the zones from the system's tzdata (`/usr/share/zoneinfo`,
or `TAD_ZONEINFO`); the node image has it.

## 4. Digits and variables

### 4.1 Keys and masks

`keys` (in `menu`) and `mask` (in `input`) use the same masks: digits,
`*`, `#` and `A`–`D` match themselves, `?` matches any one key, `%` any
keys up to the end of the input (also none). Options are tried in order;
the first match wins.

Typed keys are matched when the caller pauses: 2.5 s after the last key if
a longer input could still match, 0.5 s otherwise (SPEC L2). With `until`
the input ends at once on the end key. The first key stops the prompt
(barge-in, SPEC L3).

### 4.2 Variables

Strings in `files`, `announce`, `play_to_callee`, `uri` and `room` may use
`${name}`:

| Name | Value |
|---|---|
| `digits` | the last input of a `menu` or `input` |
| a `save_as` name | what that `input` saved |
| `from`, `to` | user part of the caller and of the called number |
| `header.NAME` | the value of header `NAME` in the INVITE, e.g. `${header.X-Room}` |

An unknown or unset variable is empty. Variable names: letters, digits,
`_`, `-`, `.`; at most 31 characters; at most 16 variables per call, values
up to 127 characters.

Sound files are looked up in the node's sounds directory (`node.sounds_dir`,
by default `/var/lib/littletad/sounds`), then among those that came with the
package (`/usr/share/littletad/sounds`), then relative to the working
directory: a file of your own replaces a stock one of the same name. A name that contains
`..` after the variables are filled in is not played (a header could put
it there), nor is an absolute name in a scenario from the control plane:
the block goes on as if the file were missing.

## 5. Checking

A scenario is checked as a whole when it is loaded (the node's start,
`--check`, `--analyze`, `node.configure`); a bad one is refused. An error
names the place, e.g. `blocks.pin.options[1].keys: invalid mask` or
`blocks.main.next: no block "mian"`. Blocks that cannot be reached from
`start` are reported as a warning.

## 6. Example

The demo menu (`demo/menu.json`): ring, answer, a menu that connects to an
operator, joins a conference by a four-digit PIN, tells the opening hours
and takes a message. If the operator does not answer, the answering machine
does. Key 5 lets you hear a line outside its opening hours at any time. The
names of the blocks are left out here. A line with opening hours of its own,
with other words on holidays, is `demo/office.json`.

```json
{
  "format": 1,
  "start": "answer",
  "blocks": {
    "answer": {"type": "answer", "ring_s": 1, "next": "main"},
    "main": {
      "type": "menu",
      "prompt": {"files": ["menu.wav"], "loop": true},
      "options": [
        {"keys": "1", "next": "operator"},
        {"keys": "2", "next": "pin"},
        {"keys": "3", "next": "hours"},
        {"keys": "4", "next": "message"},
        {"keys": "5", "next": "after_hours"},
        {"keys": "0", "next": "bye"}
      ],
      "invalid": {"files": ["wrong.wav"]},
      "attempts": 5, "exhausted": "bye",
      "silence": {"s": 60, "next": "bye"}
    },
    "operator": {"type": "dial", "uri": "sip:operator@127.0.0.1:5070", "timeout_s": 20, "failed": "message"},
    "hours": {
      "type": "hours", "timezone": "Europe/Berlin",
      "week": {"mon": ["09:00-18:00"], "tue": ["09:00-18:00"], "wed": ["09:00-18:00"],
               "thu": ["09:00-18:00"], "fri": ["09:00-18:00"]},
      "holidays": ["01-01", "05-01", "10-03", "12-25", "12-26"],
      "open": "open", "closed": "closed"
    },
    "open": {"type": "message", "files": ["open.wav"], "next": "main"},
    "closed": {"type": "message", "files": ["closed.wav"], "next": "main"},
    "pin": {
      "type": "input",
      "prompt": {"files": ["enter_pin.wav"], "loop": true},
      "digits": 4, "save_as": "pin", "next": "room",
      "invalid": {"files": ["pin_wrong.wav"]},
      "attempts": 3, "exhausted": "bye",
      "silence": {"s": 30, "next": "bye"}
    },
    "room": {"type": "room", "room": "room-${pin}", "announce": ["joined.wav"]},
    "message": {
      "type": "record",
      "prompt": {"files": ["greeting.wav"]},
      "mailbox": "main", "next": "thanks", "empty": "main", "full": "full"
    },
    "after_hours": {
      "type": "record",
      "prompt": {"files": ["after_hours.wav"]},
      "mailbox": "main", "next": "thanks", "empty": "main", "full": "full"
    },
    "thanks": {"type": "message", "files": ["thanks.wav"], "next": "end"},
    "full": {"type": "message", "files": ["mailbox_full.wav"], "next": "end"},
    "bye": {"type": "message", "files": ["bye.wav"], "next": "end"},
    "end": {"type": "hangup"}
  }
}
```
