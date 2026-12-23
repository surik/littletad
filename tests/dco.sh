#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
# Every commit of a range is signed off by its author (CONTRIBUTING.md).
#
#   tests/dco.sh origin/main..HEAD
#
# Merge commits are left out. Exit status: 0, 1 when a sign-off is missing,
# 2 on usage errors.
set -euo pipefail
[ $# -eq 1 ] || { echo "usage: $0 BASE..HEAD" >&2; exit 2; }
commits="$(git rev-list --no-merges --reverse "$1")" || exit 2
bad=0
for c in $commits; do
  author="$(git log -1 --format=%ae "$c" | tr '[:upper:]' '[:lower:]')"
  signed="$(git log -1 --format='%(trailers:key=Signed-off-by,valueonly)' "$c" | tr '[:upper:]' '[:lower:]')"
  if ! grep -qF "<$author>" <<<"$signed"; then
    echo "not signed off by its author: $(git log -1 --format='%h %s (%an)' "$c")"
    bad=1
  fi
done
if [ "$bad" = 1 ]; then
  echo "Sign your commits: git rebase --signoff ${1%%..*}, then push again (CONTRIBUTING.md)."
  exit 1
fi
echo "all commits are signed off"
