#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
# Run the demo server natively on this Mac, in the foreground (Ctrl-C stops).
# Builds tad-node and generates the prompts on first run.
#
#   demo/run.sh            calls run menu.json, conf.json, meeting.json, office.json and voicemail.json
#   demo/run.sh --remote   the accounts and their scenarios come from the
#                          control plane in apps/tad-control/ (accounts.json, needs
#                          Go), which follows every call; status page on
#                          http://localhost:8080
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
root="$(cd "$here/.." && pwd)"
bin="$root/apps/tad-node/build/tad-node"
remote=""
case "${1:-}" in
  --remote) remote=1 ;;
  "") ;;
  *) echo "usage: $0 [--remote]" >&2; exit 2 ;;
esac

if [ ! -x "$bin" ]; then
  cmake -S "$root/apps/tad-node" -B "$root/apps/tad-node/build" -DCMAKE_BUILD_TYPE=RelWithDebInfo
  cmake --build "$root/apps/tad-node/build" -j
fi
# the prompts, remade when PROMPT_LANG (en, de, ru) or their texts change
if [ ! -f "$here/sounds/menu.wav" ] || [ "$here/make-sounds.sh" -nt "$here/sounds/.lang" ] || [ "$(cat "$here/sounds/.lang" 2>/dev/null)" != "${PROMPT_LANG:-en}" ]; then
  "$here/make-sounds.sh"
fi

ip="$(ipconfig getifaddr en0 2>/dev/null || ipconfig getifaddr en1 2>/dev/null || echo 127.0.0.1)"
cat <<INFO

  IVR menu:            sip:menu@$ip
  Conference by PIN:   sip:conf@$ip
  Meeting for three:   sip:meeting@$ip (PIN 1234)
  Office with hours:   sip:office@$ip
  Answering machine:   sip:voicemail@$ip
  Bot in room 1234:    python3 demo/bot.py --host $ip --pin 1234

INFO
cd "$here"
mkdir -p recordings
if [ -z "$remote" ]; then
  exec "$bin" --foreground --config=node.json
fi

# The control plane runs in the background and stops with the server.
command -v go >/dev/null || { echo "--remote needs Go (brew install go)" >&2; exit 1; }
work="$(mktemp -d)"
(cd "$root/apps/tad-control" && go build -ldflags "-X main.version=$("$root/deploy/version.sh")" -o "$work/control" ./cmd/tad-control)
"$work/control" -listen 127.0.0.1:8080 -accounts "$here/accounts.json" \
  -recordings "$here/recordings" \
  > "$work/control.log" 2>&1 &
control_pid=$!
trap 'kill $control_pid 2>/dev/null; wait $control_pid 2>/dev/null; rm -rf "$work"' EXIT INT TERM
# the same node settings, the accounts come from the control plane
python3 -c 'import json, sys; d = json.load(open(sys.argv[1])); d.pop("accounts", None); json.dump(d, open(sys.argv[2], "w"))' node.json "$work/node.json"
echo "  control plane:       http://localhost:8080 (log: $work/control.log)"
echo "  Support (hold music):  sip:support@$ip"
echo
TAD_CONTROL_URL=ws://127.0.0.1:8080/v1/node TAD_NODE_ID=demo \
  TAD_RECORDINGS_DIR="$here/recordings/demo" \
  "$bin" --foreground --config="$work/node.json"
