# tad-node specification

What the media node must do, as seen from outside: SIP signalling, RTP
media, files it writes, how it is run. It describes behaviour, not
structure: no file, function or type names of the current code. How a
remote control plane drives the node is in [protocol.md](protocol.md).

Each requirement has an id. **Test** names the acceptance test that checks
it (`tests/sip/…`, `apps/tad-node/tests/unit/…`); *gap* marks requirements without a
test yet.

Terms: the **A leg** is the incoming call; the **B leg** is an outgoing call
the node makes and bridges to the A leg. A **number** is an account the
node answers for (its user part). A **scenario** decides what happens on a
call: a JSON document of blocks ([scenario.md](scenario.md)) that the
node runs, sent with the account by the control plane or given in the
configuration file (`accounts`). The control plane can also drive a call itself with
commands.

## 1. Process

| Id | Requirement | Test |
|---|---|---|
| P1 | The node runs in the foreground as a service: logs to stdout (line-buffered), no log files, no forking. `--foreground` is accepted and changes nothing. | every SIP test |
| P2 | SIGINT and SIGTERM end calls with BYE, unregister accounts and exit with status 0 within 5 s. | `test_process::test_signal_ends_calls_and_exits`, `test_accounts::test_sigterm_unregisters` |
| P3 | `--version` prints the node version and the pjproject version and exits 0. `--help` prints the options and exits 0. An unknown option prints an error and exits non-zero. | `test_process::test_version`, `test_help`, `test_bad_option` |
| P4 | `--check` reads the settings, the configuration file and its scenarios, prints what is wrong, and exits 0 if all is valid, non-zero otherwise; it opens no sockets. | `test_process::test_check_valid`, `test_check_invalid` (no network) |
| P5 | `--config=FILE` reads a local configuration file (development and tests, section 1.1). Without it the node starts with no accounts and waits for `node.configure` from the control plane; without both it refuses to start. | all SIP tests; `test_accounts` (no file); `test_process::test_no_config_and_no_control_plane` |
| P6 | The node survives the whole SIP test suite without crashing, also under ASan/UBSan. | `tests/sip/run.sh` (checks the container is still running) |
| P7 | `--analyze=FILE` checks one scenario, prints its blocks, the start and problems (errors name the place, unreachable blocks are warned about), exits 0 if it is valid. | `test_process::test_analyze`, `test_analyze_bad_scenario` |
| P8 | Settings from the environment (section 1.2) override the file. An invalid value stops the start with a message naming the setting. | `test_process::test_environment_overrides_and_rtp_ports`, `test_invalid_environment_stops_the_start`, `test_invalid_config_stops_the_start` |

### 1.1 Configuration file

A JSON object, read with cJSON, up to 1 MiB; it is the node's own file, not
what the control plane sends. Unknown fields are errors that name the field.
All keys are optional, and `node`, `codecs` and `dtmf_methods` may be left
out; for what is not given the default applies.

| Key | Default | Meaning |
|---|---|---|
| `node.id`, `node.control_url` | `node`, none | node id and control plane URL (`ws://`); the token is only in the environment |
| `node.log_level` | 3 | 0–6, for stdout |
| `node.log_format` | `text` | `text` or `json` |
| `node.max_calls` | 10 | concurrent calls; above the build limit (`TAD_MAX_CALLS`, default 256) it is lowered to it with a warning |
| `node.threads` | 1 | SIP worker threads |
| `node.bind` | 0.0.0.0 | address for SIP and RTP sockets |
| `node.port` | 5060 | SIP port (UDP and TCP) |
| `node.transport` | udp | `udp`, `tcp` or `udp+tcp`; anything else is an error |
| `node.public_addr` | — | address written into Contact, Via and SDP (behind NAT, in Docker); default: the bound address as pjsua sees it. Whatever it is, a UDP request is answered to the address and port it came from, also without `rport` in its Via |
| `node.vad` | false | `true` or `false` |
| `node.recordings_dir` | `./` | directory for recordings |
| `node.sounds_dir` | `/var/lib/littletad/sounds` | your own sound files (M6) |
| `node.files` | `shared` | `remote`: no directories shared with the control plane (protocol.md, 3.5) |
| `node.cache_dir` | `/var/lib/littletad/cache` | with `remote`: the sounds it loaded |
| `node.max_room_members` | 10 | maximum members of one conference room |
| `node.rtcp_timeout_s` | 30 | media watchdog, seconds (M7) |
| `node.rtp_ports` | `4000-` | RTP/RTCP port range `"MIN-MAX"` or `"MIN-"` (M9) |
| `node.timers` | 500, 4000, 5000 | SIP timers `t1`, `t2`, `t4` in ms |
| `codecs` | none on | codec names, best first (`PCMA/8000`, `PCMU/8000`, `G722/16000`, `GSM/8000`, `iLBC/8000`); the others are off |
| `dtmf_methods` | `rfc4733`, `info` | DTMF methods of accounts without their own (D1–D4) |
| `accounts` | none | accounts in the format of `node.configure` (protocol.md 3.1, with `country_code` and `lines`, 3.1 here); `scenario` is a file name or a scenario document; `driver` `control_plane`: the control plane drives the calls (`scenario` is the fallback); a file account may have `password`, `auth_user`, `registrar`; at most 32; `account` and `user` are unique |

A file that cannot be read, is not valid JSON, or has an invalid value
stops the start with a message.

### 1.2 Environment

| Variable | Default | Meaning |
|---|---|---|
| `TAD_CONTROL_URL`, `TAD_NODE_ID`, `TAD_NODE_TOKEN` | —, `node`, — | control plane connection (protocol.md, 2.1) |
| `TAD_CONTROL_CA` | the system's CAs | PEM file with the CAs to trust for `wss://`, in place of the system's |
| `TAD_SIP_PORT` | file or 5060 | SIP port |
| `TAD_SIP_TRANSPORT` | file or `udp` | `udp`, `tcp`, `udp+tcp` |
| `TAD_BIND_ADDR` | file or 0.0.0.0 | bind address |
| `TAD_PUBLIC_ADDR` | file or none | address for Contact, Via and SDP |
| `TAD_RTP_PORTS` | file or `4000-` | RTP range `MIN-MAX`; MIN even, at least 2 ports per call (RTP and RTCP) |
| `TAD_MAX_CALLS` | file or 10 | concurrent calls, capped like `node.max_calls` |
| `TAD_RECORDINGS_DIR` | file or `./` | recordings |
| `TAD_SOUNDS_DIR` | file or `/var/lib/littletad/sounds` | your own sound files |
| `TAD_FILES`, `TAD_CACHE_DIR` | file or `shared`, `/var/lib/littletad/cache` | see `node.files`, `node.cache_dir` |
| `TAD_LOG_LEVEL` | file or 3 | 0–6 |
| `TAD_LOG_FORMAT` | file or `text` | `text` or `json` |
| `TAD_REG_RETRY_S` | `10,60` | registration retries (S12): seconds to the first retry after a failure, then between retries; `N` alone for both |

The control plane can lower the call limit later (`node.configure`
`max_calls`), never raise it above the start value.

## 2. SIP signalling

| Id | Requirement | Test |
|---|---|---|
| S1 | Listens on a configured address and port, UDP and/or TCP (default 5060). In a call that came over TCP, what the node sends (BYE, REFER, re-INVITE) goes over the caller's connection, also when the account itself uses UDP; if that is closed, to the caller's Contact. | all SIP tests (UDP), `test_scenario::test_calls_over_tcp` |
| S2 | OPTIONS gets 200 with `Server` or `User-Agent` containing `tad-node`. | `test_basic::test_options` |
| S3 | An INVITE is routed to a line of an account by the number it names (3.1): the Request-URI user part, else the To user part. An account without `lines` is one line, for its `user`, compared without regard to case; no partial matches and no default account unless a line says `any`. This holds for accounts from the file and from `node.configure` alike. | `test_basic`, all; `test_accounts::test_accounts_change_at_runtime`; `test_lines` |
| S4 | An INVITE for a number no line answers gets 404. | `test_basic::test_unknown_user_is_rejected`; `test_lines::test_without_a_country_code_numbers_are_compared_as_written` |
| S5 | The answer SDP uses codecs in the configured order of preference; with PCMA first, a PCMA offer is answered with `PCMA/8000`. | `test_basic::test_ringback_answer_and_scripted_hangup` |
| S6 | 180 Ringing and 183 Session Progress (with early media) can be sent before answering. | `test_basic::test_ringback_answer_and_scripted_hangup` (180) |
| S7 | The node can hang up an answered call (BYE) and reject an unanswered one with a given status. | `test_basic::test_ringback_answer_and_scripted_hangup` |
| S8 | A BYE from the caller ends the call and everything attached to it (B leg, playback, room membership, recording). | `test_bridge::test_bridge_caller_hangs_up` |
| S9 | A CANCEL before answer ends the call cleanly. | `test_basic::test_cancel_before_answer` |
| S10 | REFER: the node can transfer the A leg; the REFER's `Refer-To` carries the target URI. | `test_dtmf` (every menu branch is a REFER) |
| S11 | At most `max_calls` calls at once; one more INVITE gets 486; a hung-up call frees its slot at once. | `test_limits::test_max_calls` |
| S12 | An account with a registrar registers there (digest authentication with its user and password), refreshes before expiry, and after a failure retries after 10 s, then every 60 s (`TAD_REG_RETRY_S`). Each change of registration state is reported (`account.registration`). | `test_accounts::test_registration_digest_retry_and_refresh`, `test_failed_registration_is_reported_with_its_code` |
| S13 | Accounts are added, changed and removed at runtime by `node.configure`; a change re-registers the account; a removed account is unregistered. Calls in progress, on that account or others, are not dropped. | `test_accounts::test_accounts_change_at_runtime` |
| S14 | Drain (`node.drain`): new INVITEs get 503, calls in progress go on, `node.drained` is sent when the last one ends (at once if there are none). | `test_accounts::test_drain_and_heartbeat`, `test_drain_without_calls` |
| S15 | When a transfer (REFER) is accepted and the far end reports success (NOTIFY with 2xx), the node hangs up the transferred leg. | `test_dtmf` (menu branches) |
| S16 | Each incoming call gets an id (UUIDv7) when the INVITE arrives; the control plane sees it in every event of the call; ids are never reused. | `test_session`, `test_driver` (every `call.*` event) |
| S17 | Each leg goes `new → early → active → ending → gone`; the times it got there (wall clock, ms) make the CDR in `call.ended`: when the call was created, answered and ended, and for the B leg its URI, start, answer, end and last status. | `test_session::test_call_ids_and_cdr` |
| S18 | What a media thread reports (end of a file, an in-band digit) is handed to the SIP thread with the call's id; when the call has ended meanwhile it is dropped, never delivered to another call. Ports leave the conference bridge asynchronously, so they are released through their reference count, never freed while the bridge may still use them. | `test_conference` (members leave mid-prompt), `test_dtmf` |
| S19 | An account from the control plane with a scenario is run by the node (`driver` `node`): the control plane gets `call.incoming` with `driver`, `call.block` for every block entered, the other call events but the scenario's own `call.play_done`, and `call.ended` with its CDR; it may hang the call up or mute it, other commands are refused. Without a scenario the control plane drives the call with commands (`driver` `control_plane`). DTMF methods can be set per account. | `test_driver`, `MODE=remote tests/sip/run.sh` (every number), `test_dtmf::test_dtmf_mode_filters_methods` (remote mode) |
| S20 | `dial_allow` also limits the `dial` and `transfer` blocks of scenarios from the control plane: a refused `dial` takes its `failed` target, a refused `transfer` hangs up. | `test_driver::test_dial_allow_limits_scenarios` |
| S21 | Scenario sound files stay inside: no name with `..` (also after `${header.X}` is filled in), no absolute name in scenarios from the control plane. | `test_driver::test_scenario_file_names_stay_inside` |
| S22 | The compose stack (`deploy/all-in-one`) runs the control plane and a node in their own containers, and more nodes if added; the nodes start without accounts and get their own from the control plane; the demo numbers of each answer, and `docker compose stop` stops every container with status 0. | `tests/all-in-one/run.sh` |
| S23 | `allow_from` of an account limits where its calls may come from, by the address the INVITE arrives from: the address its registrar answers from (`registrar`), IPv4 addresses and networks; others get 403. By default calls are taken from anywhere. It does not replace a firewall: a UDP sender can forge its address. | `test_sources`; `tests/unit/test_sources.c` |
| S24 | The control plane goes away and comes back: node-driven calls, conferences and what a driven call was playing go on; a call waiting for a decision falls back at once, new ones without waiting. After the reconnect `hello` has the live calls and every kept `call.ended` follows, also of calls that fell back. A dead network is noticed after three heartbeats; an address that never answers does not delay the node's stop. | `test_control_loss.py`, `node_test.go::TestCallsSurviveAReconnect`, `tests/all-in-one/control_restart.py` |
| S25 | SIP accounts can be added, changed and deleted on the page: they register at once, and what a node refuses is not saved. Only if the page has a password; a SIP password is never shown and does not follow to another server. | `tests/all-in-one`: `test_account_from_the_page`; `account_test.go`, `main_test.go::TestAccounts` |
| S26 | Mail about messages can be set up, tried and turned off on the page and works at once, without the messages from before. Only if the page has a password; the mail password is never shown and does not follow to another server. What the environment sets is shown and can be tried, not changed. | `mail/service_test.go`, `main_test.go::TestMailSettings`; `tests/all-in-one`: `test_mail_set_by_the_deployment` |
| S27 | Scenarios can be added on the page, ready-made (answering machine, conference with a PIN, opening hours, menu) or from a file, edited, downloaded, and deleted while no account has them; a file name is never taken over. Nobody gets a new one before an account is set to it, and the node takes every ready-made one. Only if the page has a password. | `config/scenarios_test.go`, `main_test.go::TestScenarioAction`, `TestScenariosTab`; `tests/all-in-one`: `test_scenario_from_the_page` |
| S28 | A scenario starts a short pause after the answer (`pause_ms` of the `answer` block, 500 ms by default), so that callers from a mobile phone hear the first word; a key pressed in the pause ends it, and before a `room` there is none. | `test_scenario::test_pause_before_the_first_sound`, `test_key_in_the_pause_is_not_lost` |

### 3.1 Lines and numbers

An account is a SIP identity (it registers, or the provider sends calls to
it). Its `lines` say which numbers it answers and what runs on each:

```json
{"account": "trunk", "user": "K0000000T1", "domain": "voip.easybell.de",
 "country_code": "49",
 "lines": [
   {"line": "main",  "numbers": ["+49 30 1111111"], "scenario": "main.json"},
   {"line": "sales", "prefixes": ["030 22"],         "scenario": "sales.json"},
   {"line": "rest",  "any": true,                    "driver": "control_plane"}]}
```

| # | Rule | Test |
|---|---|---|
| N1 | A line answers the `numbers` it lists exactly, the numbers that begin with one of its `prefixes` (the rest is the call's `ext`), and, with `any`, every number no other line has. At least one is required; a line has its own `scenario` and `driver`, as an account without lines has (an account with `lines` has no `scenario` of its own). | `test_lines::test_numbers_prefixes_and_catch_all` |
| N2 | A number, a prefix and what the INVITE names are made canonical before they are compared: spaces and `- / . ( )` are dropped, `00…` becomes `+…`, `+…` stays; with the account's `country_code` (`49`) also `0…` becomes `+49…` and digits that begin with it and are at least 6 longer become `+…` (some providers send E.164 without the `+`). What is not a number (`**71`, `menu`, a login) is compared as it is, without regard to case. Without `country_code` nothing else is guessed. | `test_lines`; `tests/unit/test_route.c` |
| N3 | A line is found among all the accounts of the node. Of the lines that fit, a number beats a prefix, the longest prefix beats a shorter one, and a prefix beats `any`; the Request-URI is tried together with To, and wins an equal match. The account of the line also answers pjsua's own account choice for the INVITE. | `test_lines::test_the_other_account_answers_its_own_number` |
| N4 | The same number (as made canonical), the same prefix, or two `any` in different lines or accounts is a configuration error that names the accounts: the file stops the start, `node.configure` is refused as a whole (`bad_request`). | `test_lines::test_bad_lines_stop_the_start` |
| N5 | `call.incoming` tells `called` and `caller` (canonical), and with lines `line` and `ext`; `from`, `to` and `request_uri` stay as they came. | `test_accounts` |

## 3. Media

| Id | Requirement | Test |
|---|---|---|
| M1 | Play a WAV file to the A leg, once or in a loop; the audio is audible on the RTP stream. | `test_basic::test_prompt_is_played` |
| M2 | Play a list of files one after another; report when a non-looping playback ends by itself. | `test_driver::test_control_plane_drives_with_commands` (the end, with its tag); a list of several files: *gap* |
| M3 | Play files to the B leg. | `test_bridge::test_bridge` |
| M4 | Stop a playback at once; a new playback on the same leg replaces the current one. | `test_dtmf::test_keypress_stops_prompt` |
| M5 | Tones: ringback (425 Hz, 1 s on, 4 s off), busy, congestion, and arbitrary dual-frequency tones with on/off cadence, once or looping. | `test_basic::test_ringback_answer_and_scripted_hangup` (ringback before answer) |
| M6 | A file name is looked up in the sounds directory, then among the sounds that came with the package (`/usr/share/littletad/sounds`), then in the working directory, so a file of your own replaces a stock one of the same name; paths that climb out (`..`), and absolute ones from the control plane, are refused. | `test_driver::test_scenario_file_names_stay_inside`, `test_voicemail::test_own_sound_file_replaces_the_stock_one` |
| M7 | Media watchdog: an answered call that receives neither RTP nor RTCP for `rtcp_timeout` seconds is hung up, not earlier than `rtcp_timeout − 1` s; 0 disables. | `test_limits::test_call_without_media_is_dropped` |
| M8 | A call that keeps sending RTP is never dropped by the watchdog. | `test_limits::test_call_with_media_is_kept` |
| M9 | RTP and RTCP use ports from the configured range only, so several nodes can share a host; the SDP carries `public-addr` when it is set. | `test_process::test_environment_overrides_and_rtp_ports` |

## 4. DTMF

| Id | Requirement | Test |
|---|---|---|
| D1 | Digits are received via RFC 4733 telephone events, SIP INFO (`application/dtmf-relay`) and in-band tones. | `test_dtmf::test_digit_methods` |
| D2 | Each number accepts only its configured methods; digits by other methods are ignored. | `test_dtmf::test_dtmf_mode_filters_methods` |
| D3 | Every digit is reported once, whatever the method (no duplicates when a phone sends RFC 4733 and in-band together). | *gap* |
| D4 | In-band detection: 16 DTMF digits at 8 and 16 kHz; a key lasting 40 ms is detected, 20 ms is not; one press is one digit (a 10 ms dropout does not split it); rejects single tones, noise, speech and music (no false digits on the prompts of the test suite); accepts twist up to 8 dB and levels down to about −32 dBFS, refuses 12 dB twist and quieter tones, and a key buried in loud noise. | `apps/tad-node/tests/unit/test_dtmf.c`, `test_dtmf::test_digit_methods[inband]` |

## 5. Scenarios (digit collection)

What the scenario engine of the node must do. The control plane follows
node-driven calls through their events (S19).

| Id | Requirement | Test |
|---|---|---|
| L1 | Digit masks: exact digits; `?` is any one digit; `%` is any digits up to the end of input (also none); input that matches no mask goes to an "invalid" branch, with a limited number of attempts; so does input an `input` block does not list in `accept` (a PIN). | `test_dtmf::test_digit_masks`, `test_scenario::test_invalid_input_and_attempts`, `test_demo::test_meeting_wrong_pin`, `apps/tad-node/tests/unit/test_scenario.c` |
| L2 | Digits are matched when the caller pauses: 2.5 s after the last digit if a longer input could still match a mask, 0.5 s otherwise. Masks are tried in order; the first match wins. | `test_dtmf::test_digit_masks`, `test_conference::test_conference_by_pin` |
| L3 | Barge-in: the first digit stops the prompt at once, while further digits are still collected silently. | `test_dtmf::test_keypress_stops_prompt` |
| L4 | Collected digits, the caller, the number and INVITE headers can be used in arguments (e.g. the room id of a PIN conference); input can also end with a key. | `test_conference::test_conference_by_pin`, `test_scenario::test_variables_from_the_call`, `test_input_until_key` |
| L5 | Timers: do something after N seconds (e.g. hang up 2 s after answering), or after N seconds without a key. | `test_basic::test_ringback_answer_and_scripted_hangup`, `test_scenario::test_silence` |
| L6 | The scenario format is checked before use; errors name the place (`blocks.pin.next`), unknown fields are errors. Scenarios also come from the control plane with an account (`node.configure`) and are checked there, all or nothing. | `apps/tad-node/tests/unit/test_scenario.c`, `test_process::test_check_invalid`, `test_driver::test_driver_is_checked`, `test_accounts::test_fallback_to_the_scenario_of_the_account` |

## 6. B leg

| Id | Requirement | Test |
|---|---|---|
| B1 | Call a URI as the B leg; its `From` shows the A leg's caller. | `test_bridge::test_bridge` |
| B2 | When the B leg answers, both legs hear each other. An answer with several codecs is taken as it is (its first codec), without an UPDATE or re-INVITE to settle on one: home routers end the call at that. | `test_bridge::test_bridge`, `test_bridge_answer_with_several_codecs` |
| B3 | The B leg hangs up → the A leg is hung up. | `test_bridge::test_bridge` |
| B4 | The A leg hangs up → the B leg is hung up. | `test_bridge::test_bridge_caller_hangs_up` |
| B5 | The B leg fails (busy, no answer, error) → the A leg stays up and the scenario goes on with its failure branch. | `test_bridge::test_bridge_busy_runs_second_command` |
| B6 | The B leg can be dropped without ending the A leg. | `test_session::test_b_leg_dropped_without_the_call` |
| B7 | Destinations are checked against an allow-list; others are refused without sending an INVITE. | `test_session::test_dial_allow`, `test_driver::test_dial_allow_limits_scenarios` |
| B8 | Extra headers can be set on the outgoing INVITE. | *gap* |

## 7. Conferences

| Id | Requirement | Test |
|---|---|---|
| C1 | Calls joined to the same room hear each other and not themselves. | `test_conference::test_members_hear_each_other_and_nobody_else` |
| C2 | Rooms are isolated: nothing of one room is heard in another. | same, and `test_conference::test_conference_by_pin` |
| C3 | A silent room is silent (no noise, no leftover prompt). | same |
| C4 | A room exists while it has members and is destroyed when the last one leaves (or it is closed); `call.left` of the last member comes before its `call.ended`, then `room.closed`. A room can be closed with its members hung up or only taken out. | `test_rooms::test_join_leave_limit_and_close`, `test_rooms::test_close_with_and_without_hangup` |
| C5 | A room has a member limit, set by the first join (`max_participants`, default `node.max_room_members`); a join over the limit is refused (`busy`; a scenario that joins a full room before answering rejects the call with 486). | `test_rooms::test_join_leave_limit_and_close`, `test_scenario::test_full_room_rejects_before_answer` |
| C6 | Joining a room stops the member's prompt. | `test_conference::test_conference_by_pin` |
| C7 | Members can be muted and unmuted, and can join as listeners: they hear the room and are not heard, by members or recordings. | `test_rooms::test_muted_members_and_listeners` |
| C8 | Announcements can be played into a room: every member hears them, recordings include them, the end is reported with a tag. | `test_rooms::test_announcement_and_recording_of_the_mix` |
| C9 | The room id can come from an INVITE header, through the scenario (`"room": "${header.X-Room}"`). | `test_conference::test_members_hear_each_other_and_nobody_else` |
| C10 | The node can call somebody and put them into an existing room when they answer; they are a member like any other. Destinations are checked against the allow-list, and the call limit, the room's limit and draining apply. | `test_invite::test_who_answers_joins_the_room`, `test_refusals` |
| C11 | Such a call is given up when it is not answered in time, is taken back, or the room closes meanwhile (CANCEL); it does not outlive its room. A busy or declined call leaves the room as it is. | `test_invite::test_busy_no_answer_and_taken_back`, `test_ringing_stops_when_the_room_closes`, `test_taken_out_of_a_closed_room_is_hung_up` |
| C12 | One number for many rooms: the caller types a PIN and is in its room, as a speaker or only listening. The control plane sets up the rooms, their PINs and limits (`node.configure`); no PIN may begin with another. Wrong PINs are limited in number, and a PIN is not logged. A change is for those who join later. | `test_room_pins`, `apps/tad-node/tests/unit/test_scenario.c` |
| C13 | A room can have a host, with a PIN of their own, who gets in even when it is full. The PIN can be typed in the room, too, where the others do not hear it. Until a host is there the others can be kept waiting, with music and without hearing each other. The room can be closed some time after the last host left, unless one comes back. | `test_room_pins` |
| C14 | A room can be recorded every time, from when two can talk. Everybody is told before they join, and who was not told is not recorded: turned on during a conversation, it begins with the next one. | `test_room_recording` |

## 8. Recording and streams

| Id | Requirement | Test |
|---|---|---|
| R1 | Record a call (what it hears and says, mixed) to a WAV file in the recordings directory; report file, duration and size when it stops. The file is written as `<name>.part.wav` and renamed when complete. | `test_rooms::test_announcement_and_recording_of_the_mix` |
| R2 | Record a room mix: every member that is heard, and announcements. | `test_rooms::test_announcement_and_recording_of_the_mix` |
| R3 | A recording stops when its call ends or its room closes, and the file is complete and playable. | `test_rooms::test_announcement_and_recording_of_the_mix` (call ends) |
| R4 | Audio streams to a WebSocket in the Twilio Media Streams format, per call or per room member, with audio back, `mark` and `clear` (protocol.md 6). | *gap* (not implemented) |

### 8.1 Answering machine

| Id | Requirement | Test |
|---|---|---|
| V1 | The `record` block plays a greeting and a beep, then records the caller alone; the message ends by silence, a key or its length limit, and the scenario goes on. | `test_voicemail::test_greeting_beep_message`, `test_key_and_time_limit_end_the_message` |
| V2 | Hanging up, or the node stopping, ends the message and keeps it. | `test_voicemail::test_hanging_up_keeps_the_message`, `test_a_stopping_node_keeps_the_message` |
| V3 | A call in which nobody spoke leaves nothing behind but the reason in `call.ended`, which the page shows; a single short word is a message. | `test_voicemail::test_nobody_spoke`, `test_one_short_word_is_a_message_and_a_click_is_not` |
| V4 | A full mailbox takes no more messages: the scenario goes on at `full`. | `test_voicemail::test_full_mailbox` |
| V5 | A message is a complete WAV file with a JSON note next to it (caller, called number, time, length), and `recording.done` for the control plane. | `test_voicemail::test_greeting_beep_message` |
| V6 | A sound file saved on the control plane's page is what the next call hears, on every node that shares the sounds directory, without a restart; deleting it brings back the one that came with the node. The page changes nothing in a directory it cannot write. | `all-in-one::test_own_greeting_from_the_page`, `TestSounds`, `sounds.TestReadOnly` |
| V7 | With the speech server, which is optional, the page makes a sound from text in one of its voices; it is saved like a recording, and calls do not need the server. The text goes nowhere else: the server has no way out of its network. Without it the page does not offer this. | `all-in-one::test_sound_from_text` (`SPEECH=1`), `test_no_speech_server`, `TestSpeech`, `speech.TestSpeak` |
| V8 | A node with `TAD_FILES=remote` sends its messages and the recordings of rooms to the control plane, the oldest first, and deletes them only when they have arrived; without a connection, and through a restart, they wait. A full mailbox counts those at the control plane. | `test_files` |
| V9 | Such a node loads the owner's sounds from there; a call never waits for one, and hears the old one until the new one is complete. | `test_files` |

## 9. Gaps to close

Requirements still without a test: M2 for a list of several files, D3
(no duplicate digits when a phone sends RFC 4733 and in-band together), B8
(headers on the outgoing INVITE, not implemented: protocol.md 9) and R4
(media streams, with the voice agents, later).

Tests that start their own nodes (`test_process`, `test_accounts`) use the
Docker socket that `tests/sip/run.sh` passes to the test container; they
run once per image, with `MODE=local`.
