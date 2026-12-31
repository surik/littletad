#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
# How many calls one node carries: a node pinned to one processor core, and
# next to it a program that calls it and checks the sound of every call.
# Not part of the tests: the numbers depend on the machine.
#
#   tests/load/run.sh                                   # the table of docs/capacity.md
#   tests/load/run.sh play -calls 100 -codec G722       # one measurement
#
# The first argument is the number to call: play (listens to a recording),
# record (leaves a message), room (a room; -room N callers in each, -talk N of
# them speak). IMAGE: the node; NODE_CPUS, LOAD_CPUS: cores ("0", "1-3").
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
root="$(cd "$here/../.." && pwd)"
image="${IMAGE:-tad-node:dev}"
id="$$"
net="tad-load-$id"
server="tad-load-node-$id"
work="$(mktemp -d)"
cores="$(docker info --format '{{.NCPU}}')"

cleanup() {
  status=$?
  docker rm -f "$server" "$server-idle" >/dev/null 2>&1 || true
  docker network rm "$net" >/dev/null 2>&1 || true
  rm -rf "$work"
  exit $status
}
trap cleanup EXIT

if [ -z "${SKIP_BUILD:-}" ]; then
  docker build -q --build-arg VERSION="$("$root/deploy/version.sh")" -t "$image" "$root/apps/tad-node" >/dev/null
fi
arch="$(docker version --format '{{.Server.Arch}}')"
(cd "$here" && CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -o "$work/load" .)

python3 - "$work" <<'PY'
import json, random, struct, sys, wave
out = sys.argv[1]
random.seed(1)
with wave.open(out + "/speech.wav", "wb") as w:        # 10 s of noise
    w.setnchannels(1); w.setsampwidth(2); w.setframerate(16000)
    w.writeframes(b"".join(struct.pack("<h", random.randint(-4000, 4000)) for _ in range(160000)))
play = {"files": ["speech.wav"], "loop": True}
end = {"type": "hangup"}
scenarios = {
    "play": {"main": {"type": "message", **play}},
    "record": {"main": {"type": "record", "mailbox": "load",
                        "max_s": 300, "next": "end"}, "end": end},
    "room": {"main": {"type": "room", "room": "${header.X-Room}"}},
}
for name, blocks in scenarios.items():
    json.dump({"format": 1, "start": "main", "blocks": blocks}, open(f"{out}/{name}.json", "w"))
json.dump({
    "node": {"log_level": 3, "max_calls": 256, "max_room_members": 256, "recordings_dir": "/tmp/rec"},
    "codecs": ["G722/16000", "PCMA/8000", "PCMU/8000"],
    "accounts": [{"account": n, "user": n, "domain": "127.0.0.1", "scenario": n + ".json"} for n in scenarios],
}, open(out + "/node.json", "w"))
PY
chmod -R a+rX "$work"
docker network create "$net" >/dev/null

# The yardstick: keeps the node's core busy with what the node leaves of it
# and says how fast it is (see main.go).
docker run -d --name "$server-idle" --network "$net" --network-alias yardstick --cpuset-cpus "${NODE_CPUS:-0}" \
  --cpu-shares 2 -v "$work/load:/load:ro" --entrypoint /load debian:trixie-slim -spin >/dev/null

# a node of its own for every measurement: load NUMBER [options]
load() {
  docker rm -f "$server" >/dev/null 2>&1 || true
  docker run -d --name "$server" --network "$net" --network-alias tad-node --cpuset-cpus "${NODE_CPUS:-0}" \
    -v "$work:/etc/littletad:ro" "$image" >/dev/null
  sleep 1
  docker run --rm --network "$net" --pid "container:$server" --cpuset-cpus "${LOAD_CPUS:-1-$((cores - 1))}" \
    -v "$work/load:/load:ro" --entrypoint /load debian:trixie-slim -user "$@"
  if [ "$(docker inspect -f '{{.State.Running}}' "$server")" != true ]; then
    echo "the node is gone:" >&2; docker logs "$server" 2>&1 | tail -20 >&2; exit 1
  fi
}

if [ $# -gt 0 ]; then
  load "$@"
  [ -z "${SHOW_LOG:-}" ] || docker logs "$server" 2>&1 | tail -"$SHOW_LOG"
  exit 0
fi

load play -calls 50
load play -calls 250
load play -calls 250 -codec G722
load record -calls 250
load room -calls 250 -room 5
load room -calls 10 -room 10
load room -calls 50 -room 50
load room -calls 100 -room 100
load room -calls 250 -room 250 -talk 3
load room -calls 250 -room 250
