#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
# The version of this checkout, from git: 1.2.3 on the tag v1.2.3,
# 1.2.3-5-gabc1234 five commits later, abc1234 without any tag, "-dirty" at
# the end with changes not committed, "dev" without git. TAD_VERSION in the
# environment replaces it.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
version="${TAD_VERSION:-}"
# only a repository of its own: not one this folder happens to lie in
if [ -z "$version" ] && [ -e "$root/.git" ]; then
  version="$(git -C "$root" describe --tags --match 'v[0-9]*' --always --dirty 2>/dev/null || true)"
fi
version="${version:-dev}"
echo "${version#v}"
