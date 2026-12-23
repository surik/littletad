#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
# SIP integration tests: start tad-node in a container and run the
# pytest suite against it from a second container on the same network.
#
#   tests/sip/run.sh                 # build the image and run everything
#   tests/sip/run.sh -k dtmf         # extra arguments go to pytest
#   SKIP_BUILD=1 tests/sip/run.sh    # reuse $IMAGE
#   IMAGE=tad-node:asan tests/sip/run.sh
#   SERVER_LOG=/tmp/ms.log tests/sip/run.sh   # keep the full server log
#
# MODE picks who drives the calls:
#   local        accounts and scenarios from the node's config (default)
#   remote       accounts and their scenarios sent by the control plane in
#                apps/tad-control/ (Go, docs/protocol.md); the node runs the calls
#                and reports them: fails if a call fell back, or if the
#                control plane saw no call end
#   remote-down  numbers set to be driven by a control plane that is not
#                running: every call must fall back to its scenario
#
# The test container gets the Docker socket: tests of the process itself
# (signals, options, environment, accounts from a fake control plane)
# start their own node containers on the test network (lib/nodes.py).
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
root="$(cd "$here/../.." && pwd)"
image="${IMAGE:-tad-node:dev}"
mode="${MODE:-local}"
id="$$"
net="tad-test-$id"
server="tad-node-$id"
control="tad-control-$id"
work="$(mktemp -d)"

case "$mode" in
  local|remote|remote-down) ;;
  *) echo "MODE must be local, remote or remote-down" >&2; exit 2 ;;
esac

cleanup() {
  status=$?
  if [ $status -ne 0 ] && docker ps -a --format '{{.Names}}' | grep -qx "$server"; then
    echo "---- tad-node log (last 80 lines) ----"
    docker logs "$server" 2>&1 | tail -80
  fi
  if [ $status -ne 0 ] && docker ps -a --format '{{.Names}}' | grep -qx "$control"; then
    echo "---- control plane log (last 40 lines) ----"
    docker logs "$control" 2>&1 | tail -40
  fi
  if [ -n "${SERVER_LOG:-}" ]; then
    docker logs "$server" > "$SERVER_LOG" 2>&1 || true
  fi
  docker rm -f "$server" "$control" >/dev/null 2>&1 || true
  # nodes the tests started and did not remove (interrupted run)
  docker ps -aq --filter "network=$net" | xargs docker rm -f >/dev/null 2>&1 || true
  docker network rm "$net" >/dev/null 2>&1 || true
  # the tests write there as root, which on Linux only root can delete
  docker run --rm -v "$work:/work" tad-tests find /work -mindepth 1 -delete >/dev/null 2>&1 || true
  rm -rf "$work" || true
  exit $status
}
trap cleanup EXIT

if [ -z "${SKIP_BUILD:-}" ]; then
  docker build -q --build-arg VERSION="$("$root/deploy/version.sh")" -t "$image" "$root/apps/tad-node" >/dev/null
fi
docker build -q -t tad-tests "$here" >/dev/null
if [ "$mode" = remote ]; then
  docker build -q -t tad-control "$root/apps/tad-control" >/dev/null
fi

# server config and scenarios (from server_setup.py) and generated prompts
docker run --rm --user "$(id -u):$(id -g)" -v "$work:/out" -v "$here:/tests:ro" -e PYTHONDONTWRITEBYTECODE=1 \
  tad-tests sh -c "python /tests/gen_server.py /out $mode && python /tests/gen_sounds.py /out"
chmod -R a+rX "$work"

docker network create "$net" >/dev/null
remote_env=""
if [ "$mode" != local ]; then
  remote_env="-e TAD_CONTROL_URL=ws://control:8080/v1/node -e TAD_NODE_ID=test-node"
fi
if [ "$mode" = remote ]; then
  docker run -d --name "$control" --network "$net" --network-alias control \
    -e TAD_LOG_FORMAT=json -v "$work:/etc/tad-control:ro" tad-control >/dev/null
  # listening before the node starts, so its first connection succeeds
  for _ in $(seq 50); do
    docker logs "$control" 2>&1 | grep '"msg":"listening"' >/dev/null && break
    sleep 0.2
  done
fi
# shellcheck disable=SC2086 # word splitting of the env options is intended
docker run -d --name "$server" --network "$net" --network-alias tad-node \
  -v "$work:/etc/littletad:ro" $remote_env ${SERVER_ENV:-} "$image" >/dev/null
if [ "$mode" = remote ]; then
  for _ in $(seq 150); do        # up to 30 s: reconnects back off
    docker logs "$server" 2>&1 | grep "control plane ready" >/dev/null && break
    sleep 0.2
  done
  docker logs "$server" 2>&1 | grep "control plane ready" >/dev/null \
    || { echo "the node did not connect to the control plane" >&2; exit 1; }
  # and has taken the accounts of node.configure (the last one listed)
  for _ in $(seq 50); do
    docker logs "$server" 2>&1 | grep "account bridgebusy added" >/dev/null && break
    sleep 0.2
  done
else
  sleep 1
fi

docker run --rm --network "$net" --network-alias tester -e TAD_HOST=tad-node \
  -v "$here:/tests:ro" -v "$root/demo:/demo:ro" -e PYTHONDONTWRITEBYTECODE=1 -e PYTEST_ADDOPTS="-p no:cacheprovider" \
  -v /var/run/docker.sock:/var/run/docker.sock -v "$work:/work" \
  -e TAD_IMAGE="$image" -e TAD_NETWORK="$net" -e TAD_WORK_HOST="$work" -e MODE="$mode" \
  tad-tests python -m pytest "$@"

# the server must still be alive after the whole suite
if [ "$(docker inspect -f '{{.State.Running}}' "$server")" != "true" ]; then
  echo "tad-node exited during the tests" >&2
  exit 1
fi

# who drove the calls
fallbacks=$(docker logs "$server" 2>&1 | grep -c "falling back" || true)
case "$mode" in
  remote)
    if [ "$fallbacks" -ne 0 ]; then
      echo "$fallbacks call(s) fell back to the scenarios in remote mode" >&2
      docker logs "$server" 2>&1 | grep "falling back" | head -5 >&2
      exit 1
    fi
    followed=$(docker logs "$control" 2>&1 | grep '"msg":"call ended"' | grep -c '"driver":"node"' || true)
    if [ "$followed" -eq 0 ]; then
      echo "the control plane saw no call the node ran" >&2
      exit 1
    fi
    echo "the control plane followed $followed call(s) the node ran" ;;
  remote-down)
    if [ "$fallbacks" -eq 0 ]; then
      echo "no call fell back to the scenarios with the control plane down" >&2
      exit 1
    fi
    echo "$fallbacks call(s) fell back to the scenarios, as expected" ;;
esac
