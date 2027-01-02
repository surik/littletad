#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
# Build the images and run the compose stack on this machine with your own
# SIP accounts from deploy/all-in-one/local/accounts.json (ignored by git;
# see accounts.example.json next to this script).
#
#   deploy/all-in-one/run-local.sh            # build, start, wait for the nodes
#   SKIP_BUILD=1 deploy/all-in-one/run-local.sh
#   PUBLIC_ADDR=192.168.1.20 deploy/all-in-one/run-local.sh
#   SOUNDS=image deploy/all-in-one/run-local.sh   # the espeak-ng prompts of the image
#   PROMPT_LANG=ru deploy/all-in-one/run-local.sh # prompts in en (default), de or ru
#   SPEECH=1 deploy/all-in-one/run-local.sh       # sounds from text on the page (Piper)
#   deploy/all-in-one/run-local.sh logs       # follow the log
#   deploy/all-in-one/run-local.sh stop
#
# The project is called tad-local; it publishes SIP 5060 and RTP 4000-4049/udp (node
# speedport) and the status page on
# http://localhost:8080. A file local/web.env (WEB_PASSWORD=…, see README.md
# "Web page") puts the page behind a password. A file local/compose.yaml
# changes the stack itself, to add a node for example (README.md, "Your own accounts").
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
root="$(cd "$here/../.." && pwd)"
local_dir="$here/local"
project="${PROJECT:-tad-local}"

if ! command -v docker >/dev/null 2>&1 && [ -x /Applications/OrbStack.app/Contents/MacOS/xbin/docker ]; then
  export PATH="/Applications/OrbStack.app/Contents/MacOS/xbin:$PATH"
fi
command -v docker >/dev/null 2>&1 || { echo "docker not found (OrbStack, Docker Desktop or colima)" >&2; exit 1; }
if docker compose version >/dev/null 2>&1; then
  compose=(docker compose)
elif command -v docker-compose >/dev/null 2>&1; then
  compose=(docker-compose)
else
  echo "docker compose not found" >&2; exit 1
fi

files=(-f "$here/compose.yaml" -f "$here/compose.local.yaml")
if [ -n "${SPEECH:-}" ]; then files+=(-f "$here/compose.speech.yaml"); fi
if [ -f "$local_dir/compose.yaml" ]; then files+=(-f "$local_dir/compose.yaml"); fi
c() { "${compose[@]}" -p "$project" "${files[@]}" "$@"; }

case "${1:-start}" in
  logs) exec "${compose[@]}" -p "$project" "${files[@]}" logs -f ;;
  stop) c down --remove-orphans >/dev/null 2>&1 || true; echo "stopped"; exit 0 ;;
  start) ;;
  *) echo "usage: $0 [start|logs|stop]" >&2; exit 2 ;;
esac

if [ ! -f "$local_dir/accounts.json" ]; then
  echo "missing $local_dir/accounts.json" >&2
  echo "copy $here/accounts.example.json there and fill in your SIP accounts" >&2
  exit 1
fi

# messages callers leave, and your own sound files (compose.local.yaml)
mkdir -p "$local_dir/recordings" "$local_dir/sounds"

# The demo scenarios next to it, where the status page can edit them
# (accounts.json names them "menu.json" and so on); a copy there is kept.
for sc in menu conf meeting support office voicemail; do
  [ -f "$local_dir/$sc.json" ] || cp "$here/../../demo/$sc.json" "$local_dir/$sc.json"
done

# The address phones and the provider reach this machine at: the one of
# the interface with the default route.
addr="${PUBLIC_ADDR:-}"
if [ -z "$addr" ]; then
  if command -v ipconfig >/dev/null 2>&1; then          # macOS
    iface="$(route -n get default 2>/dev/null | awk '/interface:/ {print $2}')"
    addr="$(ipconfig getifaddr "${iface:-en0}" 2>/dev/null || true)"
  else                                                  # Linux
    addr="$(ip route get 1.1.1.1 2>/dev/null | awk '{for (i=1;i<NF;i++) if ($i=="src") print $(i+1)}')"
  fi
fi
[ -n "$addr" ] || { echo "cannot find this machine's address: set PUBLIC_ADDR" >&2; exit 1; }
export PUBLIC_ADDR="$addr"
# local/ belongs to you alone: on Linux the control plane has to run as you
# (on a Mac the file sharing takes care of it)
if [ "$(uname)" = Linux ]; then export TAD_UID="${TAD_UID:-$(id -u)}"; fi
export TAD_LOG_FORMAT="${TAD_LOG_FORMAT:-text}"

if [ -z "${SKIP_BUILD:-}" ]; then
  echo "==> building the images"
  QUIET=1 "$here/build.sh" >/dev/null
  if [ -n "${SPEECH:-}" ]; then
    echo "==> building the speech image (the first time it builds Piper, a few minutes)"
    QUIET=1 "$here/build.sh" speech >/dev/null
  fi
fi
prompts="image (espeak-ng)"
# every service but these is a node
nodes="$(c config --services | grep -vxE 'control|caddy|notification|speech|voices' | sort)"
[ -n "$nodes" ] || { echo "no nodes in the stack" >&2; exit 1; }

# On a Mac the prompts made with `say` (demo/make-sounds.sh) sound better
# than the espeak-ng ones in the image: make them once and mount them.
extra="$(mktemp "${TMPDIR:-/tmp}/tad-sounds.XXXXXX")"
trap 'rm -f "$extra"' EXIT
if [ "${SOUNDS:-}" != image ] && command -v say >/dev/null 2>&1; then
  if [ ! -f "$root/demo/sounds/menu.wav" ] \
     || [ "$root/demo/make-sounds.sh" -nt "$root/demo/sounds/.lang" ] \
     || [ "$(cat "$root/demo/sounds/.lang" 2>/dev/null)" != "${PROMPT_LANG:-en}" ]; then
    "$root/demo/make-sounds.sh" >/dev/null
  fi
  {
    echo "services:"
    for n in $nodes; do
      printf '  %s:\n    volumes: ["%s:/usr/share/littletad/sounds:ro"]\n' "$n" "$root/demo/sounds"
    done
  } > "$extra"
  files+=(-f "$extra")
  prompts="demo/sounds (say, ${PROMPT_LANG:-en})"
fi

web="open, no password"
if [ -f "$local_dir/web.env" ]; then
  set -a; . "$local_dir/web.env"; set +a
  web="password from local/web.env"
fi

# the mail server for messages (README.md, "Mail")
if [ -f "$local_dir/mail.env" ]; then
  set -a; . "$local_dir/mail.env"; set +a
fi

if [ -n "${SPEECH:-}" ]; then echo "==> the first start loads the voices, 60 MB each"; fi
echo "==> starting $project, nodes: $(echo $nodes), public address $addr, prompts: $prompts"
c up -d --remove-orphans >/dev/null

# wait for the nodes: configured by the control plane
for _ in $(seq 80); do
  if [ "$(c logs 2>&1 | grep -c "configured:")" -ge "$(echo "$nodes" | wc -l)" ]; then break; fi
  if c ps -a --status exited --format '{{.Service}}' 2>/dev/null | grep -qvx voices; then
    echo "a container stopped:" >&2; c logs --tail 30 >&2; exit 1
  fi
  sleep 0.5
done
sleep 2
c logs 2>&1 | grep -E "account .*(added|registered|failed|registration)|configured:|error" || true
echo
echo "status page: http://localhost:${WEB_PORT:-8080} ($web)"
echo "messages:    $local_dir/recordings"
echo "log:         $0 logs"
echo "stop:        $0 stop"
