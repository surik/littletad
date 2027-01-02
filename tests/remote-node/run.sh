#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
# A node on another machine (docs/remote-node.md): the compose stack is the
# server, and a node that shares no volume with it, and no network but the
# one where Caddy listens, connects with wss:// and a token. Then another one
# that is added on the page, with the files the page gives for it.
#
#   tests/remote-node/run.sh              # build the images and test them
#   SKIP_BUILD=1 tests/remote-node/run.sh # TAD_NODE_IMAGE, TAD_CONTROL_IMAGE, TAD_NOTIFICATION_IMAGE
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
root="$(cd "$here/../.." && pwd)"
dir="$root/deploy/all-in-one"
project="tad-rn-$$"
world="$project-world"          # what stands for the internet
home="$project-home"            # the node elsewhere
cottage="$project-cottage"      # and the one added on the page

if docker compose version >/dev/null 2>&1; then compose=(docker compose); else compose=(docker-compose); fi
c() { "${compose[@]}" -p "$project" -f "$dir/compose.yaml" -f "$here/compose.yaml" "$@"; }

# as on that machine: nothing but its folder
n() { (cd "$work/cottage" && "${compose[@]}" -p "$cottage" -f compose.yaml -f test.yaml "$@"); }

work="$(mktemp -d "${TMPDIR:-/tmp}/tad-rn.XXXXXX")"
cleanup() {
  status=$?
  if [ $status -ne 0 ]; then
    echo "---- the node (last 30 lines) ----"; docker logs --tail 30 "$home" 2>&1 || true
    echo "---- the added node (last 30 lines) ----"; n logs --tail 30 2>&1 || true
    echo "---- the stack (last 60 lines) ----"; c logs --tail 60 2>&1 || true
  fi
  docker rm -f "$home" >/dev/null 2>&1 || true
  n down -v >/dev/null 2>&1 || true
  c down -v >/dev/null 2>&1 || true
  docker network rm "$world" >/dev/null 2>&1 || true
  rm -rf "${work:?}"
  exit $status
}
trap cleanup EXIT

if [ -z "${SKIP_BUILD:-}" ]; then QUIET=1 "$dir/build.sh" >/dev/null; fi
docker build -q -t tad-tests "$root/tests/sip" >/dev/null
node_image="${TAD_NODE_IMAGE:-tad-node:demo}"

token() { python3 -c 'import secrets; print(secrets.token_hex(32))'; }
here_token="$(token)" home_token="$(token)"
# .internal: Caddy signs with a CA of its own instead of asking Let's Encrypt
export WEB_DOMAIN=pbx.internal WEB_NODES=1 WEB_PASSWORD="rn-$$-$RANDOM" WORLD="$world" \
  NODE_TOKENS="speedport=$here_token,home=$home_token" NODE_TOKEN="$here_token" TAD_LOG_FORMAT=json

# passwords in the clear are refused
if out="$(docker run --rm -e WEB_NODES=1 -v "$dir/caddy.sh:/caddy.sh:ro" --entrypoint /bin/sh caddy:2 /caddy.sh 2>&1)" \
   || ! grep -q "needs HTTPS" <<<"$out"; then
  echo "caddy.sh took WEB_NODES without WEB_DOMAIN: $out" >&2; exit 1
fi

mkdir "$work/config" "$work/cottage"
cp "$here/accounts.json" "$root/demo/menu.json" "$work/config/"
chmod -R a+rwX "$work/config" "$work/cottage"
export CONFIG="$work/config"
docker network create "$world" >/dev/null
c up -d >/dev/null
for _ in $(seq 50); do
  c exec -T caddy cat /data/caddy/pki/authorities/local/root.crt > "$work/ca.pem" 2>/dev/null && break
  sleep 0.2
done
chmod a+rx "$work"; chmod a+r "$work/ca.pem"

docker run -d --name "$home" --network "$world" --network-alias home \
  -v "$work/ca.pem:/ca.pem:ro" -e TAD_CONTROL_CA=/ca.pem \
  -e TAD_CONTROL_URL=wss://pbx.internal/v1/node -e TAD_NODE_ID=home -e TAD_NODE_TOKEN="$home_token" \
  -e TAD_FILES=remote \
  "$node_image" >/dev/null

pytest() {
  docker run --rm --network "$world" -e WEB_PASSWORD="$WEB_PASSWORD" -e HOME_TOKEN="$home_token" \
    -e PYTHONDONTWRITEBYTECODE=1 -v "$work/ca.pem:/ca.pem:ro" -v "${project}_sounds:/sounds" \
    -v "$work/cottage:/cottage" \
    -v "$root/tests/sip/lib:/tests/lib:ro" -v "$here:/tests/rn:ro" -w /tests \
    tad-tests python -m pytest -c /dev/null -p no:cacheprovider --rootdir /tests -q "$@"
}
pytest rn/test_remote_node.py "$@"

# a node added on the page, started with the two files it gives; only the CA and
# the network are the test's, and the prompts, which take long to make
cat > "$work/cottage/test.yaml" <<YAML
services:
  node:
    ports: !reset []
    environment: {TAD_CONTROL_CA: /ca.pem, TAD_PUBLIC_ADDR: ""}
    volumes: ["$work/ca.pem:/ca.pem:ro"]
    networks: {world: {aliases: [cottage]}}
networks:
  world: {external: true, name: "$world"}
YAML
export TAD_NODE_IMAGE="$node_image" TAD_PROMPTS_IMAGE="${TAD_PROMPTS_IMAGE:-busybox:1}"
unset NODE_TOKEN                # that of the stack, which would win over .env
pytest rn/from_page.py -k add
n up -d >/dev/null 2>&1
pytest rn/from_page.py -k "works or renew"
n up -d >/dev/null 2>&1         # .env has the new token now
pytest rn/from_page.py -k "again or delete"

# a token is in no log
tokens="$here_token|$home_token|$(cat "$work/cottage/tokens" | paste -sd '|' -)"
if { c logs 2>&1; docker logs "$home" 2>&1; n logs 2>&1; } | grep -qE "$tokens"; then
  echo "a token is in the log" >&2; exit 1
fi
