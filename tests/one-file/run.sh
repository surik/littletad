#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
# The installation with one Compose file (deploy/one-file/compose.yaml), as
# somebody does it who has nothing else: an empty folder with that file and
# .env, a SIP account added on the page, a call that leaves a message. Then the
# containers are made anew, as for an update: account and message are still there.
# Then speech from text is switched on in .env.
#
#   tests/one-file/run.sh              # build the images and test them
#   SKIP_BUILD=1 tests/one-file/run.sh
# TAD_NODE_IMAGE, TAD_CONTROL_IMAGE, TAD_NOTIFICATION_IMAGE, TAD_PROMPTS_IMAGE, TAD_SPEECH_IMAGE: other images than
# those of deploy/all-in-one/build.sh.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
root="$(cd "$here/../.." && pwd)"
project="tad-one-$$"

if docker compose version >/dev/null 2>&1; then compose=(docker compose); else compose=(docker-compose); fi

# the web server's script in it is that of deploy/all-in-one
python3 - "$root" <<'PY'
import sys
root = sys.argv[1]
script = open(root + "/deploy/all-in-one/caddy.sh").read()
script = script[script.index("set -eu\n"):].replace("$", "$$")
want = "".join("        " + l if l.strip() else l for l in script.splitlines(True))
if want not in open(root + "/deploy/one-file/compose.yaml").read():
    sys.exit("deploy/one-file/compose.yaml: the script of caddy is not that of deploy/all-in-one/caddy.sh")
PY

if [ -z "${SKIP_BUILD:-}" ]; then
  QUIET=1 "$root/deploy/all-in-one/build.sh" >/dev/null
  QUIET=1 "$root/deploy/all-in-one/build.sh" prompts >/dev/null
  QUIET=1 "$root/deploy/all-in-one/build.sh" speech >/dev/null
fi
docker build -q -t tad-tests "$root/tests/sip" >/dev/null
# the published ones have no demo prompts in the node
export TAD_NODE_IMAGE="${TAD_NODE_IMAGE:-tad-node:plain}"
export TAD_CONTROL_IMAGE="${TAD_CONTROL_IMAGE:-tad-control:demo}"
export TAD_NOTIFICATION_IMAGE="${TAD_NOTIFICATION_IMAGE:-tad-notification:demo}"
export TAD_PROMPTS_IMAGE="${TAD_PROMPTS_IMAGE:-tad-prompts:demo}"
export TAD_SPEECH_IMAGE="${TAD_SPEECH_IMAGE:-tad-speech:demo}"

unset PUBLIC_ADDR WEB_PASSWORD WEB_PASSWORD_HASH WEB_USER WEB_DOMAIN PROMPT_LANG MESSAGES_DAYS COMPOSE_PROFILES SPEECH_LANG
dir="$(mktemp -d "${TMPDIR:-/tmp}/tad-one.XXXXXX")"
cp "$root/deploy/one-file/compose.yaml" "$dir/"
cd "$dir"
# only for the test: nothing published on the host, and the caller is on the
# stack's network, where the node is not behind an address of the host
cat > test.yaml <<'YAML'
services:
  node:
    ports: !reset []
    environment: {TAD_PUBLIC_ADDR: ""}
  caddy: {ports: !reset []}
YAML
c() { "${compose[@]}" -p "$project" -f compose.yaml -f test.yaml "$@"; }

cleanup() {
  status=$?
  if [ $status -ne 0 ]; then
    echo "---- log (last 60 lines) ----"
    c logs --tail 60 2>&1 || true
  fi
  c down -v >/dev/null 2>&1 || true
  rm -rf "${dir:?}"
  exit $status
}
trap cleanup EXIT

# without .env it says what is missing
if out="$("${compose[@]}" -p "$project" config 2>&1)"; then echo "started without .env" >&2; exit 1; fi
grep -qE "PUBLIC_ADDR|WEB_PASSWORD" <<<"$out" || { echo "$out" >&2; exit 1; }

password="pa ss\$$-$RANDOM#"          # characters that a shell or Compose may read
printf 'PUBLIC_ADDR=192.0.2.1\nWEB_PASSWORD='"'%s'"'\nPROMPT_LANG=de\n' "$password" > .env

pytest() {
  docker run --rm --network "${project}_default" -e WEB_PASSWORD="$password" \
    -e PYTHONDONTWRITEBYTECODE=1 -v "$root/tests/sip/lib:/tests/lib:ro" -v "$here:/tests/one:ro" -w /tests \
    tad-tests python -m pytest -c /dev/null -p no:cacheprovider --rootdir /tests -q one/test_one_file.py "$@"
}
c up -d >/dev/null
pytest -k nothing "$@"
c down >/dev/null 2>&1
c up -d >/dev/null
pytest -k again "$@"
echo "COMPOSE_PROFILES=speech" >> .env    # the voice is that of PROMPT_LANG
c up -d >/dev/null
pytest -k speech "$@"

c stop -t 10 >/dev/null
bad="$(c ps -a --format '{{.Service}} {{.ExitCode}}' | awk '$2 != 0')"
[ -z "$bad" ] || { echo "stopped with non-zero status: $bad" >&2; exit 1; }
echo "installed from one file, and stopped cleanly"
