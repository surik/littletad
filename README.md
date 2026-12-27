<p align="center"><img src="docs/brand/banner.svg" alt="LittleTAD: a little phone system you can run yourself" width="720"></p>

# LittleTAD

**LittleTAD** (Little Telephone Answering Device, **TAD** for short) is a
self-hosted, modular VoIP system for home and small office use.

It turns a SIP account or trunk into useful phone services: an answering
machine with voicemail, IVR menus and audio conferences. It consists of
independent services in C and Go, talks to compatible SIP providers, and runs
over public networks without traditional telephone infrastructure.

*A little phone system you can run yourself.*

> Status: early. The latest release is 0.3.0, and the formats of the
> configuration and of scenarios may still change. `tad-node` runs calls by
> scenarios ([apps/tad-node](apps/tad-node/README.md)); `tad-control` (a prototype,
> [apps/tad-control](apps/tad-control/README.md)) talks to nodes over WebSocket
> ([docs/protocol.md](docs/protocol.md)), sends them their SIP accounts with
> their scenarios, follows the calls, and can drive calls step by step.
> Messages callers leave are played, downloaded and deleted on the status page,
> and can be mailed.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/status-dark.webp">
  <img src="docs/images/status-light.webp" alt="The status page, with tabs for calls, messages, accounts, sounds and nodes: a conference room with three callers, a call leaving a message, one in the menu, and the calls that ended recently">
</picture>

*The status page, with made-up numbers.*

## Repository

```
apps/tad-node/     media node (C): SIP, RTP, scenarios, rooms; its README has build, run, configuration
apps/tad-control/  control plane prototype (Go): accounts with scenarios to nodes, status page
apps/tad-speech/   optional (Go, with Piper): sounds from text for the page
docs/              protocol, scenario format, specification, mockups, brand (docs/brand)
deploy/            how it is run: a compose stack (control plane, nodes, web server)
tests/             tests that run the built images: SIP/RTP suite, compose stack
.github/           CI: the same checks on every push
demo/              answering machine, IVR menu and PIN conferences to try by hand
```

Every service is called `tad-<name>` and lives under `apps/`; a new service
follows the same rule. Each app builds on its own (`apps/tad-node`: CMake, `apps/tad-control` and `apps/tad-speech`: Go) and
keeps its unit tests next to its code. Documentation shared by the apps is
in `docs/`; an app's README covers only building and running it.

## Quick start: an answering machine for your home number

You need a machine at home that is always on (Linux, or a Mac), git, Docker
with Compose, and a router with telephony that lets SIP phones register.

1. Clone the repository with its submodules:

   ```bash
   git clone --recursive https://github.com/surik/littletad.git
   cd littletad
   ```

2. In the router's telephony settings add an IP phone. That gives a user
   name and a password; let the phone take calls to your number.

   | | Speedport | FRITZ!Box (not tested yet) |
   |---|---|---|
   | `user` | the phone's internal number, e.g. `**71` | the user name you chose |
   | `auth_user` | `nutzer-1@speedport.ip` (each phone has its own) | the same user name |
   | `domain` | `speedport.ip` | `fritz.box` |
   | `registrar` | `sip:` and the router's address, e.g. `sip:192.168.2.1` | `sip:192.168.178.1` |

3. Make a folder for your settings (git ignores it) and a file in it that
   only you can read:

   ```bash
   mkdir -p deploy/all-in-one/local
   touch deploy/all-in-one/local/accounts.json
   chmod 600 deploy/all-in-one/local/accounts.json
   ```

   Open the file in an editor and put this in, with the values from step 2:

   ```json
   {
     "nodes": {
       "speedport": {"accounts": [
         {"account": "home", "user": "**71", "auth_user": "nutzer-1@speedport.ip",
          "password": "PASSWORD", "domain": "speedport.ip",
          "registrar": "sip:192.168.2.1", "expires_s": 600,
          "scenario": "voicemail.json"}
       ]}
     }
   }
   ```

   `speedport` is the name of the stack's first node, whatever your router is.

4. Start it. The first build compiles pjproject and takes some minutes.

   ```bash
   deploy/all-in-one/run-local.sh
   ```

   `PROMPT_LANG=de` or `ru` in front makes the prompts German or Russian. If
   the address it prints is not the one the router reaches this machine at,
   set it: `PUBLIC_ADDR=192.168.2.20`.

   With the images of the release nothing has to be compiled:

   ```bash
   export TAD_NODE_IMAGE=ghcr.io/surik/tad-node:0.3 TAD_CONTROL_IMAGE=ghcr.io/surik/tad-control:0.3
   SKIP_BUILD=1 deploy/all-in-one/run-local.sh
   ```

   They come without voice prompts. A Mac makes them by itself; on Linux do
   it once before the start (it needs `espeak-ng` and `sox`):
   `demo/make-sounds.sh deploy/all-in-one/local/sounds`.

5. Open http://localhost:8080 (from another computer: the machine's address
   instead of `localhost`): the account should be **registered**. Call your
   number: after 5 seconds the machine answers, and your message is on the page.

If it does not work:

- **The page says that the registration failed.** 401 or 403: the user name or
  the password is not the router's. 408: nobody answers at the `registrar`
  address. Correct the account on the page (Accounts, "Edit…"; the page needs
  a password for that, see below), or `accounts.json`: that file is read at
  the start, so `deploy/all-in-one/run-local.sh stop` first,
  then `SKIP_BUILD=1 deploy/all-in-one/run-local.sh`.
- **Registered, but the machine never answers.** The router has to give calls
  to your number to the new phone, and has to reach this machine: compare the
  address the script printed, and let UDP ports 5060 and 4000–4049 through
  the machine's firewall. A phone or another answering machine that takes the
  call within 5 seconds is faster.
- **It answers, but there is silence.** Usually the same address, or the ports
  4000–4049.
- `deploy/all-in-one/run-local.sh logs` shows what happens during a call,
  `deploy/all-in-one/run-local.sh stop` stops everything.

Then make it yours. Click the scenario's name on the page: `ring_s` in the
`answer` block is how long your phones ring first (at most 60 s). In the
account's "Edit…" you choose another scenario: `menu` answers with a menu
instead ([docs/scenario.md](docs/scenario.md)). For your own greeting go to "Sounds" on
the page: `greeting.wav`, "Use your own…", then record it or choose a file. The
browser records on `localhost` or over HTTPS only; from another computer
upload a file. Your sounds are WAV files in `deploy/all-in-one/local/sounds/`,
the messages in `deploy/all-in-one/local/recordings/`.

- **A password for the page**: a file `deploy/all-in-one/local/web.env` with
  `WEB_PASSWORD='…'` (then start again; the user is `admin`). Without it
  everybody in your network can listen to the messages, and SIP accounts
  cannot be changed on the page. Never put the page on the internet without one.
- **A greeting without your own voice**: start with
  `SPEECH=1 deploy/all-in-one/run-local.sh`, and the page makes sounds from text,
  in English, German or Russian, on your machine
  ([more](deploy/all-in-one/README.md#speech-from-text)).
- **More SIP accounts**: "Add account…" on the page, with what a Speedport, easybell or
  another provider gives you.
- **Another scenario**: "New scenario…" under Scenarios adds a ready-made one (a
  conference with your PIN, opening hours, a menu) or your own file, if the page
  has a password; then choose it in an account.
- **Messages by mail**, with the recording: "Mail settings…" under Messages on the page,
  if it has a password. Gmail, GMX and iCloud need only your login there.
- **Calls out** ("Call in…" on a room) are off until `dial_allow` in
  `accounts.json` allows numbers; every call costs what your provider
  charges ([apps/tad-control](apps/tad-control/README.md)).
- **SIP providers and trunks** work without a router in between:
  [accounts.example.json](deploy/all-in-one/accounts.example.json) has one,
  [deploy/all-in-one](deploy/all-in-one/README.md) explains the fields.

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
* **Sanitizers**: `docker build --build-arg SANITIZE=ON apps/tad-node` (or
  `cmake -DTAD_SANITIZE=ON`) builds with AddressSanitizer and
  UndefinedBehaviorSanitizer; any finding stops the server and fails the run.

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

The logo and other brand files in [docs/brand](docs/brand/BRAND.md) are not
under the GPL: they are
[CC BY-NC-ND 4.0](docs/brand/LICENSE), and the project name is for
referring to the project, not for other products.

## Third-party code

| Component | Where | License | Notes |
|---|---|---|---|
| pjproject 2.18 | `apps/tad-node/third_party/pjproject` (git submodule), with the fixes in `apps/tad-node/patches` | GPLv2 or later, or a commercial license from Teluu | Links into the node binary, so the node as distributed is under the GPL ("or later" lets it be GPLv3, like the rest of the repository). A closed binary would need the commercial license. |
| cJSON 1.7.19 | `apps/tad-node/third_party/cjson` (git submodule) | MIT | JSON on the control channel and in `node.json`. |
| gorilla/websocket 1.5.3 | `apps/tad-control/go.mod` | BSD-2-Clause | Control plane only, not part of the node. |
| pytest | test container only | MIT | Not part of the server. |
| websockets | test container only | BSD-3-Clause | Fake control plane in the SIP tests. Not part of the server. |

Third-party code is added only under MIT, BSD, Apache-2.0 or public
domain, and only with a row in this table. Libraries under GPL with a paid
alternative license (for example mongoose) are not used.
