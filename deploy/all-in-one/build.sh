#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
# Build the images of the compose stack: the node image first, then the
# demo node (prompts, base configuration) on top of it, the control plane, and the bot;
# tad-node:plain is the demo node without the prompts (the published image).
#   deploy/all-in-one/build.sh                       # tad-node:demo, tad-node:plain, tad-control:demo, tad-notification:demo
#   NODE_IMAGE=tad-node:asan deploy/all-in-one/build.sh
#   deploy/all-in-one/build.sh speech                # only tad-speech:demo (compose.speech.yaml); no other builds it
#   deploy/all-in-one/build.sh prompts               # only tad-prompts:demo: the prompts by Piper, for deploy/one-file
#   PROMPT_LANG=de deploy/all-in-one/build.sh      # demo prompts: en (default), de, ru
set -euo pipefail
root="$(cd "$(dirname "$0")/../.." && pwd)"
base="${NODE_IMAGE:-tad-node:dev}"
version="$("$root/deploy/version.sh")"
q=""; [ "${QUIET:-}" ] && q="-q"
case "${1:-}" in
  "") ;;
  speech)
    docker build $q --build-arg VERSION="$version" -t tad-speech:demo "$root/apps/tad-speech" >/dev/null
    echo "tad-speech:demo"
    exit 0 ;;
  prompts)
    docker build $q --target tools -t tad-piper:build "$root/apps/tad-speech" >/dev/null
    docker build $q -f "$root/deploy/all-in-one/prompts.Dockerfile" -t tad-prompts:demo "$root" >/dev/null
    echo "tad-prompts:demo"
    exit 0 ;;
  *) echo "usage: $0 [speech|prompts]" >&2; exit 2 ;;
esac
if [ -z "${SKIP_NODE_BUILD:-}" ]; then
  docker build $q --build-arg VERSION="$version" -t "$base" "$root/apps/tad-node" >/dev/null
fi
docker build $q --build-arg NODE_IMAGE="$base" --build-arg PROMPT_LANG="${PROMPT_LANG:-en}" \
  -f "$root/deploy/all-in-one/node.Dockerfile" -t tad-node:demo "$root" >/dev/null
docker build $q --build-arg NODE_IMAGE="$base" --target node \
  -f "$root/deploy/all-in-one/node.Dockerfile" -t tad-node:plain "$root" >/dev/null
docker build $q --build-arg VERSION="$version" -f "$root/deploy/all-in-one/control.Dockerfile" -t tad-control:demo "$root" >/dev/null
docker build $q --build-arg VERSION="$version" -t tad-notification:demo "$root/apps/tad-notification" >/dev/null
echo "tad-node:demo tad-node:plain tad-control:demo tad-notification:demo ($version)"
