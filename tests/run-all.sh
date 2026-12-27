#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
# Everything, in Docker: unit tests (run inside the image builds; the
# control plane's Go tests run inside its image build) and the SIP suite
# against the release and ASan+UBSan images, with the node scenarios, the control
# plane, and the control plane down; then the compose stack and the installation with one file.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
version="$("$root/deploy/version.sh")"

echo "==> release image (+ unit tests)"
docker build -q --build-arg VERSION="$version" -t tad-node:dev "$root/apps/tad-node" >/dev/null
echo "==> sanitizer image (+ unit tests under ASan/UBSan)"
docker build -q --build-arg SANITIZE=ON --build-arg VERSION="$version" -t tad-node:asan "$root/apps/tad-node" >/dev/null

echo "==> SIP tests, release"
SKIP_BUILD=1 IMAGE=tad-node:dev "$root/tests/sip/run.sh" -q
echo "==> SIP tests, ASan/UBSan"
SKIP_BUILD=1 IMAGE=tad-node:asan "$root/tests/sip/run.sh" -q
echo "==> SIP tests, control plane (ASan/UBSan node)"
SKIP_BUILD=1 IMAGE=tad-node:asan MODE=remote "$root/tests/sip/run.sh" -q
echo "==> SIP tests, control plane down (fallback to scenarios)"
SKIP_BUILD=1 IMAGE=tad-node:dev MODE=remote-down "$root/tests/sip/run.sh" -q
echo "==> compose stack (control plane, two nodes, Caddy)"
SKIP_NODE_BUILD=1 "$root/tests/all-in-one/run.sh" -q
echo "==> installation with one Compose file"
"$root/deploy/all-in-one/build.sh" prompts >/dev/null
SKIP_BUILD=1 "$root/tests/one-file/run.sh" -q
echo "==> all tests passed"
