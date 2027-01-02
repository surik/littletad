# tad-node

The LittleTAD media node: SIP, RTP, IVR menus and audio conferences, in C on top of
[pjsip / pjsua](https://github.com/pjsip/pjproject). It registers SIP accounts
and runs each call by a scenario, by itself or driven by the control plane
([docs/protocol.md](../../docs/protocol.md)).

## Build

Requirements: a C compiler, CMake ≥ 3.28, git, patch. Optional: OpenSSL (TLS/SRTP),
libopus (Opus codec). pjproject is built from the submodule, with the fixes
in `patches/` (applied in the build directory: the submodule stays as
released).

```bash
git submodule update --init      # in the repository root
cd apps/tad-node
cmake -S . -B build -DCMAKE_BUILD_TYPE=Release
cmake --build build --target tad-node -j
./build/tad-node --version
```

macOS (Homebrew): `brew install cmake opus openssl` (curl comes with macOS).
Debian/Ubuntu: `apt install build-essential cmake patch libssl-dev libcurl4-openssl-dev libopus-dev uuid-dev`.

### Docker

```bash
docker build -t tad-node apps/tad-node      # from the repository root
docker run --rm --network host tad-node
```

On macOS use [OrbStack](https://orbstack.dev) or colima. If `docker build`
fails with `docker-credential-desktop: executable file not found`, remove the
leftover `"credsStore": "desktop"` line from `~/.docker/config.json`.

Mount your own config and scenarios over `/etc/littletad`. Host networking
is the simplest option for SIP + RTP; with port mapping, publish 5060/udp and
the RTP port range (`TAD_RTP_PORTS`, from 4000/udp by default) and set
`TAD_PUBLIC_ADDR` to the address phones and providers reach.

## Run

```bash
cd examples
../build/tad-node --config=node.json           # local accounts and scenarios
TAD_CONTROL_URL=ws://control:8080/v1/node ../build/tad-node   # accounts from the control plane
```

The node runs in the foreground (Docker, systemd), logs to stdout, and
stops on SIGINT/SIGTERM: calls get a BYE, accounts are unregistered, exit
status 0 within 5 s.

| Option | Meaning |
|---|---|
| `--config=FILE` | JSON configuration file (settings, accounts, scenarios); without it the node waits for `node.configure` from the control plane |
| `--foreground` | optional: the node always runs in the foreground |
| `--check` | check the settings, FILE and its scenarios, print what is wrong, exit 0 if valid; opens no sockets |
| `--analyze=FILE` | check one scenario, print its blocks and problems |
| `--version` | print the server and pjproject versions |
| `--help` | print the options |

## Tests

```bash
ctest --test-dir build           # unit tests, after a local build
```

Unit tests (`tests/unit`, ctest): scenario parser and checks, digit masks,
variables, numbers and lines, allowed sources, time zones, JSON log lines,
in-band DTMF detector, WebSocket framing and handshake, RTP that
comes while the media is being started. They also run inside `docker build`. Tests that run the node over SIP, alone or with
the control plane, are in the repository root: [tests/](../../tests).
`cmake -DTAD_SANITIZE=ON` (or `docker build --build-arg SANITIZE=ON`)
builds with AddressSanitizer and UndefinedBehaviorSanitizer.

## Configuration

Settings come from built-in defaults, then the configuration file, then
the environment ([docs/SPEC.md](../../docs/SPEC.md), 1.1 and 1.2). An invalid
value stops the start with a message naming it; `--check` reports it
without starting.

See [examples/node.json](examples/node.json). The file is one JSON object;
unknown fields are errors, naming the field. It has the same accounts as
`node.configure` ([docs/protocol.md](../../docs/protocol.md), 3.1), plus a
`node` section for what only the start can set:

| Key | Meaning |
|---|---|
| `node.id`, `node.control_url` | this node's id and the control plane's `ws://` or `wss://` URL (the token is only `TAD_NODE_TOKEN`) |
| `node.control_ca` | see `TAD_CONTROL_CA` below |
| `node.log_level` (0–6), `node.log_format` (`text` \| `json`) | logging |
| `node.max_calls` | concurrent calls, capped by the build option `TAD_MAX_CALLS` (default 256) |
| `node.threads` | SIP worker threads, 0: the main thread polls |
| `node.bind`, `node.port`, `node.transport` (`udp` \| `tcp` \| `udp+tcp`), `node.public_addr` | sockets; `public_addr` is written into Contact, Via and SDP (behind NAT or Docker port mapping) |
| `node.vad`, `node.recordings_dir`, `node.sounds_dir` (your sound files), `node.files` and `node.cache_dir` (see `TAD_FILES` below), `node.max_room_members` (max conference members), `node.rtcp_timeout_s` (hang up when neither RTP nor RTCP arrived for that long, 0 disables), `node.rtp_ports` (`"MIN-MAX"` or `"MIN-"`, MIN even) | media |
| `node.timers` | SIP `t1`, `t2`, `t4` in ms |
| `codecs` | names as in `node.configure`, best first: `PCMA/8000`, `PCMU/8000`, `G722/16000`, `GSM/8000`, `iLBC/8000`; the others are off |
| `dtmf_methods` | default for accounts without their own: any of `rfc4733`, `info`, `inband` (default `rfc4733`, `info`) |
| `accounts` | as in `node.configure`; `scenario` is a file name (read and checked at start) or a scenario document; `driver` `control_plane` hands the calls to the control plane, with `scenario` as the fallback |

These settings are the node's own: the control plane does not send them,
and a change takes a restart (drain the node first).

### Environment

| Variable | Overrides | Meaning |
|---|---|---|
| `TAD_SIP_PORT` | `node.port` | SIP port (default 5060) |
| `TAD_SIP_TRANSPORT` | `node.transport` | `udp`, `tcp`, `udp+tcp` |
| `TAD_BIND_ADDR` | `node.bind` | address for SIP and RTP sockets |
| `TAD_PUBLIC_ADDR` | `node.public_addr` | address for Contact, Via and SDP |
| `TAD_RTP_PORTS` | `node.rtp_ports` | `MIN-MAX` or `MIN-`; MIN even, at least 2 ports per call |
| `TAD_MAX_CALLS` | `node.max_calls` | concurrent calls |
| `TAD_RECORDINGS_DIR` | `node.recordings_dir` | recordings |
| `TAD_SOUNDS_DIR` | `node.sounds_dir` | your sound files (default `/var/lib/littletad/sounds`) |
| `TAD_FILES`, `TAD_CACHE_DIR` | `node.files`, `node.cache_dir` | a node that shares no directories with the control plane, see below |
| `TAD_LOG_LEVEL` | `node.log_level` | 0–6 |
| `TAD_LOG_FORMAT` | `node.log_format` | `text` (default): pjlib's lines; `json`: one object per line, `{"time","level","app":"node","src","call","msg"}`, as the control plane writes them |
| `TAD_REG_RETRY_S` | | registration retries after a failure: `FIRST,NEXT` seconds (default `10,60`) |
| `TAD_CONTROL_URL`, `TAD_NODE_ID` | `node.control_url`, `node.id` | control plane connection, see below |
| `TAD_CONTROL_CA` | `node.control_ca` | the CAs to trust for `wss://`, see below |
| `TAD_NODE_TOKEN` | | the connection's token (never in the file) |

An incoming INVITE goes to the account that answers the number it names
(the user part of the Request-URI, else of To): one of the account's `lines`
(numbers, prefixes, a catch-all), or, without `lines`, its `user`, compared
without regard to case ([docs/SPEC.md](../../docs/SPEC.md), 3.1). If there is
none it is rejected with 404. Over the call limit it gets 486, while draining 503.

An account takes calls from anywhere unless it has `allow_from`: a list of
`"registrar"` (the address its registrar answers from), IPv4 addresses and
networks, such as `["registrar", "192.0.2.0/24"]`. Calls from elsewhere get
403, and the log names their address. A node that the internet can reach
should have it, or a firewall that does the same.

### Remote control

A control plane ([docs/protocol.md](../../docs/protocol.md)) sends the node its
SIP accounts (`node.configure`: added, changed and removed at runtime,
registered with digest authentication), each with the scenario of its
calls. The node runs the calls and reports them (`call.incoming`, the
blocks they go through, digits, rooms, `call.ended` with the CDR); they
go on when the control plane is away. An account without a scenario is
driven by the control plane step by step with commands, as are accounts
of the config file with `"driver": "control_plane"`; if it is not connected or
does not act within 2 s, such a call runs the account's scenario, or gets
503 without one. The control plane can also lower the call limit, pick
codecs and DTMF methods, and drain the node. The node connects to it when
these are set in the environment:

| Variable | Meaning |
|---|---|
| `TAD_CONTROL_URL` | `ws://host:port/path` of the control plane, in a network you trust; `wss://host/path` with TLS |
| `TAD_CONTROL_CA` | with `wss://`: a PEM file with the CAs to trust, in place of the system's. The server's certificate and the name in it are always checked |
| `TAD_NODE_ID` | this node's id (default `node`) |
| `TAD_FILES` | `remote` for a node on another machine: it loads your sounds from the control plane into `TAD_CACHE_DIR` (default `/var/lib/littletad/cache`), and sends messages and recordings of rooms there, after which it deletes them (protocol.md 3.5); `shared`, the default, when both see the same directories |
| `TAD_NODE_TOKEN` | its token; a must where the control plane is reached through a proxy |

The prototype control plane is in [apps/tad-control](../tad-control/README.md).


## Scenarios

What the node does on a call by itself is a scenario: a JSON document of
blocks (answer, message, menu, input, tone, room, dial, record, transfer,
wait, hangup, hours) and where each goes next.
The format is in [docs/scenario.md](../../docs/scenario.md); the demo
menu is [demo/menu.json](../../demo/menu.json). A conference by PIN:

```json
{"format": 1, "start": "pin", "blocks": {
  "pin": {"type": "input", "prompt": {"files": ["enter_pin.wav"], "loop": true},
          "digits": 4, "save_as": "pin", "next": "room"},
  "room": {"type": "room", "room": "room-${pin}"}}}
```

`tad-node --analyze=FILE` checks a scenario and lists its blocks;
errors name the place (`blocks.pin.next: no block "rom"`). Sound files are
looked up in the sounds directory (`node.sounds_dir`, by default
`/var/lib/littletad/sounds`), with `TAD_FILES=remote` then among those loaded
from the control plane, then among those that came with the package
(`/usr/share/littletad/sounds`), then relative to the working directory. INVITE headers have no fixed meaning; a
scenario can use any of them as `${header.NAME}`.

## Architecture

```
pjsua callbacks ──► session.c ──events──► controller ──► media.c ──► pjsua
 (node.c)           legs, watchdog,       (engine.c, remote.c) primitives
                    DTMF, CDR times
```

* `node.c` sets up pjsua from the settings (`settings.c`: defaults, JSON
  file, environment), routes incoming calls to accounts (`accounts.c`:
  accounts of the file and of the control plane, registrations), enforces
  the call limit and drain, hands pjsua's callbacks to `session.c`, and stops
  gracefully on a signal. `main.c` has `main()` and the options.

* `session.c` owns a call (`src/include/session.h`): its A leg (incoming)
  and optional B leg (outgoing, bridged), each with its own state machine
  and CDR times, media setup, the media watchdog, DTMF from all three
  methods. Sessions live in their own pools and are found by call id,
  UUID or serial through hash tables. It reports what happens as events
  (`TAD_EV_INCOMING`, `ANSWERED`, `DTMF`, `PLAY_DONE`, `DIAL_ENDED`, …) to
  the call's controller. `headers.c` reads SIP headers by name.
* `room.c` (`src/include/room.h`) holds the rooms: members with roles
  (speaker, listener) and mute, who hears whom, announcements into a
  room, the recording of its mix, and closing it.
* `media.c` (`src/include/media.h`) holds the primitives a controller uses:
  answer, hang up, transfer, dial a B leg, play files and tones, record.
* `engine.c` is the controller that runs scenarios (`scenario.c` parses and
  checks them).
* `remote.c` is the controller that forwards events to a control plane and
  runs its commands ([docs/protocol.md](../../docs/protocol.md)), over the
  WebSocket client in `ws.c`.

## Layout

```
src/              sources (C99)
src/main.c        main(): options
src/node.c        pjsua setup, callbacks, call limit, drain, shutdown
src/log.c         JSON log lines
src/settings.c    defaults, JSON configuration file, environment
src/accjson.c     one account as JSON: node.configure and the file
src/accounts.c    accounts (file and control plane), registrations
src/route.c       numbers of incoming calls: which line answers
src/sources.c     where an account takes calls from (allow_from)
src/session.c     call sessions: legs, state machines, watchdog, DTMF
src/headers.c     SIP header values by name
src/voicemail.c   messages callers leave: recording, the note next to it, full mailboxes
src/room.c        rooms: members, roles, mute, announcements, mix recording
src/invite.c      calls the node makes into a room (room.invite)
src/dtmf.c        in-band DTMF detector (Goertzel) and its pjmedia port
src/media.c       media API (src/include/media.h)
src/scenario.c    scenarios: parsing and checking (docs/scenario.md)
src/tz.c          time zones from tzdata for the hours block
src/engine.c      scenario engine
src/remote.c      remote controller (control plane protocol)
src/ws.c          WebSocket client on pjlib
src/version.c     the version, compiled last
examples/         sample config and scenario
tests/unit/       unit tests (ctest)
patches/          fixes to pjproject, applied by CMakeLists.txt
third_party/pjproject   pjsip, git submodule pinned to a release tag
third_party/cjson       cJSON, git submodule pinned to a release tag
```
