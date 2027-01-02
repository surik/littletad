<p align="center"><img src="docs/brand/banner.svg" alt="LittleTAD: a little phone system you can run yourself" width="720"></p>

# LittleTAD

**LittleTAD** (Little Telephone Answering Device, **TAD** for short) is a
self-hosted, modular VoIP system for home and small office use.

It turns a SIP account or trunk into useful phone services: an answering
machine with voicemail, IVR menus and audio conferences. It consists of
independent services in C and Go, talks to compatible SIP providers, and runs
over public networks without traditional telephone infrastructure.

*A little phone system you can run yourself.*

> Status: early. The latest release is 0.5.1, and the formats of the
> configuration and of scenarios may still change. `tad-node` runs calls by
> scenarios ([apps/tad-node](apps/tad-node/README.md)); `tad-control` (the control plane,
> [apps/tad-control](apps/tad-control/README.md)) talks to nodes over WebSocket
> ([docs/protocol.md](docs/protocol.md)), sends them their SIP accounts with
> their scenarios, follows the calls, and can drive calls step by step.
> Messages callers leave are played, downloaded and deleted in the control panel,
> and can be mailed, or sent to Telegram (`tad-notification`, [apps/tad-notification](apps/tad-notification/README.md)).

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/status-dark.webp">
  <img src="docs/images/status-light.webp" alt="The control panel, with tabs for calls, rooms, messages, accounts, scenarios, sounds and nodes: a conference room with three callers, a call leaving a message, one in the menu, and the calls that ended recently">
</picture>

*The control panel, with made-up numbers.*

**Documentation**: [the control panel, tab by tab](docs/control-panel.md) ·
[the parts and where the data is](docs/components.md) · [everything else](docs/README.md)

## Repository

```
apps/tad-node/           media node (C): SIP, RTP, scenarios, rooms; its README has build, run, configuration
apps/tad-control/        control plane (Go): gives the nodes their accounts and scenarios, has the control panel (a web page)
apps/tad-notification/   messages in Telegram (Go)
apps/tad-speech/         optional (Go, with Piper): makes sound files from text, for the control panel
docs/                    control panel, parts, protocol, scenario format, specification, mockups, brand (docs/brand)
deploy/                  how it is run: one file to install it, and a compose stack to develop it
tests/                   tests that run the built images: SIP/RTP suite, compose stack, installation
.github/                 CI: the same checks on every push
demo/                    answering machine, IVR menu and PIN conferences to try by hand
```

Every service is called `tad-<name>` and lives under `apps/`; a new service
follows the same rule. Each app builds on its own (`apps/tad-node`: CMake, `apps/tad-control`, `apps/tad-notification` and `apps/tad-speech`: Go) and
keeps its unit tests next to its code. Documentation shared by the apps is
in `docs/`; an app's README covers only building and running it.

## Quick start: an answering machine for your home number

You need a machine at home that is always on (Linux, or a Mac), Docker
with Compose, and a router with telephony that lets SIP phones register.
Nothing is cloned or built.

1. In an empty folder get the one file:

   ```bash
   curl -fsSLO https://github.com/surik/littletad/releases/latest/download/compose.yaml
   ```

   Next to it make a file `.env` with this machine's address in your network
   and a password for the page:

   ```bash
   PUBLIC_ADDR=YOUR_ADDRESS
   WEB_PASSWORD='choose one'
   ```

   The address is what this prints, for example `192.168.2.20`:
   `ipconfig getifaddr en0` on a Mac, `hostname -I` on Linux (the first one).
   With a wrong one the account may register, but calls have no sound.

   `PROMPT_LANG=de` or `ru` there makes the voice prompts German or Russian.
   The machine should keep its address: set that in the router.

2. Start it:

   ```bash
   docker compose up -d
   ```

3. In the router's telephony settings add an IP phone, and let it take calls
   to your number. That gives you a user name and a password.

4. Open http://localhost:8080 (from another computer: the machine's address
   instead of `localhost`), user `admin`. Under Accounts press "Add account…"
   and enter what the router gave you:

   | | Speedport | FRITZ!Box (not tested yet) |
   |---|---|---|
   | Choose | Speedport | Other provider |
   | Number or user name | Internal number: the phone's, e.g. `**71` | SIP user name: the one you chose |
   | Login | User name: e.g. `nutzer-1`, each phone has its own | leave it empty |
   | Server | Router address: e.g. `192.168.2.1` | Server: `192.168.178.1`, Domain: `fritz.box` |

   The account should become **registered**. Call your number: after 5 seconds
   the machine answers, and your message is on the page.

If it does not work:

- **The page says that the registration failed.** 401 or 403: the user name or
  the password is not the router's. 404: the router has no phone with this
  internal number; its settings show the right one, and it can change when you
  add the phone anew. 408: nobody answers at the `registrar` address. Correct the account: Accounts, "Edit…".
- **Registered, but the machine never answers.** The router has to give calls
  to your number to the new phone, and has to reach this machine: check
  `PUBLIC_ADDR`, and let UDP ports 5060 and 4000–4049 through
  the machine's firewall. A phone or another answering machine that takes the
  call within 5 seconds is faster.
- **It answers, but there is silence.** Usually the same address, or the ports
  4000–4049. On a Mac with OrbStack it can be OrbStack: 2.3.2 sends the sound from
  another port than the announced one, and a Speedport then plays nothing
  ([orbstack/orbstack#2879](https://github.com/orbstack/orbstack/issues/2879)).
  2.2.5 works.
- **It answers, but there is no message.** Under Calls the page says so if only
  silence was heard: speak after the beep, and not muted.
- `docker compose logs -f` shows what happens during a call.

Then make it yours. Click the scenario's name on the page: it opens as the
steps of a call, and "Edit" on the first one says how long your phones ring
before it answers (at most 60 s). In the
account's "Edit…" you choose another scenario, once you have added one (below;
[docs/scenario.md](docs/scenario.md) is the format). For your own greeting go to "Sounds" on
the page: `greeting.wav`, "Use your own…", then record it or choose a file. The
browser records on `localhost` or over HTTPS only; from another computer
upload a file.

- **Update**: `docker compose pull`, then `docker compose up -d`. Accounts,
  scenarios, sounds and messages are in Docker volumes and stay; so they do
  after `docker compose down`, but `down -v` deletes them all.
- **More SIP accounts**: "Add account…" on the page, with what a Speedport, easybell or
  another provider gives you.
- **Another scenario**: "New scenario…" under Scenarios adds a ready-made one (a
  conference with a PIN, opening hours, a menu) or your own file; "Edit…"
  changes its steps. Then choose it in an account.
- **Messages by mail**, with the recording: "Mail settings…" under
  Messages on the page. Gmail, GMX and iCloud need only your login there.
- **Messages in Telegram**, as voice messages: "Telegram…" under Messages. You make a bot
  of your own at @BotFather and enter its token; no port has to be open. Or only as a notice,
  without number and recording
  ([how it works](deploy/all-in-one/README.md#telegram)).
- **Conference rooms**: "New room…" under Rooms gives a room a name and a PIN;
  one number does for all of them, if its scenario has a "Conference room" step.
  "Copy invitation…" has what the others need. With a PIN of the host, the
  others can wait with music until the host is there, and the room can end when
  the host leaves. A room can be recorded: everybody is told before they join,
  and the recordings are under Rooms. Ask what the law where you live wants
  besides. Behind a router, enter your real
  number in the account first ("Number people call").
- **Calls out** ("Call a number…" on a room) are off until `dial_allow` (Nodes, "Config")
  allows numbers; every call costs what your provider
  charges ([apps/tad-control](apps/tad-control/README.md)).
- **SIP providers and trunks** work without a router in between:
  [accounts.example.json](deploy/all-in-one/accounts.example.json) has one,
  [deploy/all-in-one](deploy/all-in-one/README.md) explains the fields.
- **Sounds from text**, without your own voice: `COMPOSE_PROFILES=speech` in `.env`, then
  `docker compose up -d`. "From text" is then under "New sound…" on the page. It
  loads a voice of 60 MB and speaks on your machine.
- **On a server, with the phone part at home**: with `WEB_DOMAIN` and `WEB_NODES=1`,
  "Add node…" under Nodes gives you the two files for the machine next to your router
  ([how it works](deploy/all-in-one/README.md#a-node-on-another-machine)).
- **HTTPS**, days a message is kept and other settings: at the top of
  `compose.yaml`.

## From a clone of the repository

For trying changes, a greeting made from text on your machine
([Piper](deploy/all-in-one/README.md#speech-from-text)), several nodes, or your
settings as files. The first build compiles pjproject and takes some minutes.

```bash
git clone --recursive https://github.com/surik/littletad.git
cd littletad
mkdir -p deploy/all-in-one/local
(umask 077; cp deploy/all-in-one/accounts.example.json deploy/all-in-one/local/accounts.json)
# enter your SIP accounts there, then
deploy/all-in-one/run-local.sh
```

[deploy/all-in-one](deploy/all-in-one/README.md#your-own-accounts) has the rest.
A file `deploy/all-in-one/local/web.env` with `WEB_PASSWORD='…'` gives the page a
password. Without one everybody in your network can listen to the messages, and
accounts and scenarios cannot be changed on the page.

## Try it without a phone line

A docker compose stack runs the control plane, a node (configured by the
control plane) and a web server, each in its own container, with a demo
answering machine, menu and PIN conference ([deploy/all-in-one](deploy/all-in-one/README.md)):

```bash
deploy/all-in-one/build.sh
PUBLIC_ADDR=192.168.1.20 docker compose -f deploy/all-in-one/compose.yaml up
```

`PUBLIC_ADDR` is this machine's address in your network (`ipconfig getifaddr en0`
on a Mac, `hostname -I` on Linux). Then call `sip:menu@` and that address with
a softphone; the other numbers are in the README there.

## Demo

[demo/](demo/README.md) runs the server natively on a Mac with an answering
machine, an IVR menu and conferences by PIN, for trying it with a softphone: `demo/run.sh`.

## Tests

```bash
tests/run-all.sh                 # everything below, in Docker
tests/sip/run.sh                 # SIP/RTP integration tests
tests/sip/run.sh -k dtmf         # a subset (pytest -k)
IMAGE=tad-node:asan SKIP_BUILD=1 tests/sip/run.sh   # against the ASan build
MODE=remote tests/sip/run.sh     # the same suite, accounts and scenarios from apps/tad-control/
MODE=remote-down tests/sip/run.sh   # control plane down: scenarios take over
(cd apps/tad-control && go test ./...)   # control plane unit tests
(cd apps/tad-node && ctest --test-dir build)   # node unit tests, after a local build
```

* **Unit tests** live with their code: `apps/tad-node/tests/unit` (ctest) and
  `*_test.go` in `apps/tad-control`. They also run inside the image builds.
  Everything here in `tests/` runs built images.
* **CI**: [.github/workflows/ci.yml](.github/workflows/ci.yml) runs the same
  on GitHub, the suites side by side, and then publishes the images
  ([deploy/all-in-one](deploy/all-in-one/README.md#published-images)).
  Changes to documentation alone (`docs/`, `*.md`) do not start it.
* **SIP tests** (`tests/sip`, pytest): the server runs in a container,
  set up by `tests/sip/server_setup.py` (what each number does, rendered
  into the server's config and scenarios); a small Python SIP/RTP client calls it
  and checks: account matching, answer/hangup, CANCEL, prompt playback, DTMF via
  RFC 4733, SIP INFO and in-band tones, digit masks, `dtmf_methods`, barge-in,
  conference mixing and isolation, conferences by PIN, bridging a second
  leg (`dial`, playing to the callee, busy fallback), scenario blocks
  (input up to a key, attempts, silence, full rooms, variables),
  rooms, recordings, the answering machine, `max_calls`, the media watchdog.
  `test_process` and `test_accounts` start nodes of their own through the
  Docker socket: options, signals, environment, RTP ports, and accounts
  from a fake control plane registering at a test registrar (digest auth,
  retries, runtime changes, drain, heartbeat).
* **Load** (`tests/load/run.sh`, not part of the above): how many calls a node
  carries, with the results in [docs/capacity.md](docs/capacity.md).
* **Sanitizers**: `docker build --build-arg SANITIZE=ON apps/tad-node` (or
  `cmake -DTAD_SANITIZE=ON`) builds with AddressSanitizer and
  UndefinedBehaviorSanitizer; any finding stops the server and fails the run.

## How it is made

I used to write this kind of software by hand. With AI it is much easier now:
I decide what LittleTAD does and how it is built, and test it on real phone
lines, while Claude writes most of the code, the tests and the documentation.
The commits say so. Every change runs through the tests in CI, with real SIP
calls. If something is wrong, that is my responsibility: please open an issue.

## Contributing

Bug reports and patches are welcome: [CONTRIBUTING.md](CONTRIBUTING.md).
Commits are signed off (`git commit -s`).

## License

Copyright (C) 2026 Yury Gargay.

LittleTAD is free software under the
[GNU General Public License, version 3 or (at your option) any later version](LICENSE)
(`GPL-3.0-or-later`). Every source file carries an
`SPDX-License-Identifier` line. Running LittleTAD as a service for others
does not by itself oblige you to publish anything; handing out the code or
a built image does, under the terms of the GPL.

What is there to be copied is under [MIT-0](LICENSES/MIT-0.txt) instead: use
and change it as you like, without naming anyone. That is

- the Compose files in `deploy/`, with `caddy.sh`;
- the hold music `demo/hold.wav`, with the script that makes it;
- the example configurations and scenarios: the JSON files in `demo/`,
  `deploy/all-in-one/`, `apps/tad-node/examples/` and
  `apps/tad-control/internal/config/ready/`;
- the examples in the documentation.

The logo and other brand files in [docs/brand](docs/brand/BRAND.md) are not
under the GPL: they are
[CC BY-NC-ND 4.0](docs/brand/LICENSE), and the project name is for
referring to the project, not for other products.

## Third-party code

| Component | Where | License | Notes |
|---|---|---|---|
| pjproject 2.18 | `apps/tad-node/third_party/pjproject` (git submodule), with the fixes in `apps/tad-node/patches` | GPLv2 or later, or a commercial license from Teluu | Links into the node binary, so the node as distributed is under the GPL ("or later" lets it be GPLv3, like the rest of the repository). A closed binary would need the commercial license. |
| cJSON 1.7.19 | `apps/tad-node/third_party/cjson` (git submodule) | MIT | JSON on the control channel and in `node.json`. |
| libcurl 8 | the system's library (Debian's package in the image) | curl license (like MIT) | The node's connection to the control plane, with TLS. |
| gorilla/websocket 1.5.3 | `apps/tad-control/go.mod` | BSD-2-Clause | Control plane only, not part of the node. |
| pytest | test container only | MIT | Not part of the server. |
| websockets | test container only | BSD-3-Clause | Fake control plane in the SIP tests. Not part of the server. |

Third-party code is added only under MIT (or licenses like it, as curl's), BSD,
Apache-2.0 or public domain, and only with a row in this table. Libraries under GPL with a paid
alternative license (for example mongoose) are not used.
