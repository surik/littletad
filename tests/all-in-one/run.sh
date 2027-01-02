#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
# Smoke test of the compose stack (deploy/all-in-one): start it, call the demo
# numbers of both nodes from a test container (the SIP client of tests/sip/lib)
# on the stack's network, check the status page behind Caddy and its password,
# and stop it: every container must exit 0.
#
#   tests/all-in-one/run.sh            # build the images and test them
#   SKIP_NODE_BUILD=1 tests/all-in-one/run.sh   # reuse tad-node:dev
#   SKIP_BUILD=1 tests/all-in-one/run.sh
#   SPEECH=1 tests/all-in-one/run.sh   # with the speech server, and its test
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
root="$(cd "$here/../.." && pwd)"
dir="$root/deploy/all-in-one"
project="tad-aio-$$"

if docker compose version >/dev/null 2>&1; then compose=(docker compose); else compose=(docker-compose); fi
files=(-f "$dir/compose.yaml" -f "$dir/compose.test.yaml")
if [ -n "${SPEECH:-}" ]; then files+=(-f "$dir/compose.speech.yaml"); fi
c() { "${compose[@]}" -p "$project" "${files[@]}" "$@"; }

# the accounts file and its scenarios, for the control plane (another user) to change
export AIO_DATA="$(mktemp -d "${TMPDIR:-/tmp}/tad-aio.XXXXXX")"
cp "$here/accounts.json" "$root"/demo/{menu,conf,meeting,support,office,voicemail}.json "$AIO_DATA/"
chmod 0777 "$AIO_DATA"
chmod 0666 "$AIO_DATA"/*.json

cleanup() {
  status=$?
  if [ $status -ne 0 ]; then
    echo "---- stack log (last 60 lines) ----"
    c logs --tail 60 2>&1 || true
  fi
  c down -v >/dev/null 2>&1 || true
  rm -rf "${AIO_DATA:?}"
  exit $status
}
trap cleanup EXIT

if [ -z "${SKIP_BUILD:-}" ]; then
  QUIET=1 "$dir/build.sh" >/dev/null
  if [ -n "${SPEECH:-}" ]; then QUIET=1 "$dir/build.sh" speech >/dev/null; fi
fi
docker build -q -t tad-tests "$root/tests/sip" >/dev/null
export WEB_PASSWORD="aio-$$-$RANDOM"
export TAD_LOG_FORMAT=json
c up -d >/dev/null
for _ in $(seq 50); do
  [ "$(c logs 2>&1 | grep -c "configured:")" -ge 2 ] && break
  sleep 0.2
done

docker run --rm --network "${project}_default" -e TAD_HOST=caddy -e WEB_PASSWORD="$WEB_PASSWORD" \
  -e SPEECH="${SPEECH:-}" -e PYTHONDONTWRITEBYTECODE=1 \
  -e PYTEST_ADDOPTS="-p no:cacheprovider" \
  -v "$root/tests/sip/lib:/tests/lib:ro" -v "$here:/tests/aio:ro" -w /tests \
  tad-tests python -m pytest -c /dev/null --rootdir /tests -q aio "$@"

# the control plane restarts in the middle of calls
out="$(mktemp)"
docker run --rm --network "${project}_default" -e TAD_HOST=caddy -e WEB_PASSWORD="$WEB_PASSWORD" \
  -e PYTHONDONTWRITEBYTECODE=1 -e PYTHONPATH=/tests \
  -v "$root/tests/sip/lib:/tests/lib:ro" -v "$here:/tests/aio:ro" -w /tests \
  tad-tests python -m pytest -c /dev/null -p no:cacheprovider --rootdir /tests -q -s \
  aio/control_restart.py >"$out" 2>&1 &
pid=$!
for _ in $(seq 100); do
  grep -q "calls are up" "$out" && break
  sleep 0.2
done
c stop control >/dev/null 2>&1
sleep 2
c start control >/dev/null 2>&1
if ! wait "$pid"; then cat "$out"; rm -f "$out"; exit 1; fi
tail -1 "$out"
rm -f "$out"

# every line of the nodes, the control plane and Caddy is a JSON object
# that says which of them wrote it
c logs --no-log-prefix --no-color 2>&1 | python3 -c '
import json, sys
apps = set()
def is_object(line):
    try:
        o = json.loads(line)
    except ValueError:
        return False
    if not isinstance(o, dict) or o.get("app") not in ("node", "control", "caddy", "notification", "speech"):
        return False
    apps.add(o["app"])
    return True
bad = [l for l in sys.stdin if l.strip() and not is_object(l)]
for l in bad[:5]:
    print("not a JSON log line:", l.rstrip()[:200], file=sys.stderr)
if len(apps) < 4:
    print("log lines from", sorted(apps), "only", file=sys.stderr)
sys.exit(1 if bad or len(apps) < 4 else 0)'
echo "stack log lines are JSON, from node, control, notification and caddy"

start=$(date +%s)
c stop -t 10 >/dev/null
took=$(( $(date +%s) - start ))
bad="$(c ps -a --format '{{.Service}} {{.ExitCode}}' | awk '$2 != 0')"
if [ -n "$bad" ] || [ "$took" -gt 12 ]; then
  echo "the stack stopped with non-zero status after ${took}s: $bad" >&2
  exit 1
fi
echo "stack stopped cleanly (${took}s)"
