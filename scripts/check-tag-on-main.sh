#!/usr/bin/env bash
# Fails unless the checked-out commit is on origin/main. The release workflow
# runs this before the job that can use the signing key.
set -euo pipefail

git fetch --quiet --no-tags origin +refs/heads/main:refs/remotes/origin/main

commit="$(git rev-parse --verify 'HEAD^{commit}')"
if ! git merge-base --is-ancestor "$commit" refs/remotes/origin/main; then
  printf 'commit %s is not on main; tag a commit on main to release\n' "$commit" >&2
  exit 1
fi

printf 'commit %s is on main\n' "$commit"
