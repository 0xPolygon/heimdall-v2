#!/usr/bin/env bash
# Go's test cache keys the files a test opens on size and mtime, and a fresh
# checkout stamps every file with the checkout time, so no cached test result
# that reads testdata survives into the next run. Pin every mtime to a fixed
# date, then give the files changed since the cache's commit (first argument)
# the current time, so the tests that read them still rerun.
#
# A fixed date alone is not enough: a same-size edit would then hit the cache.
set -euo pipefail

find . -path ./.git -prune -o -exec touch -h -d '2000-01-01T00:00:00Z' {} +

base=${1:-}
if [ -z "$base" ]; then
  exit 0
fi

if ! git cat-file -e "${base}^{commit}" 2>/dev/null &&
  ! git fetch --no-tags --quiet --depth=1 origin "$base"; then
  echo "cache commit $base is not reachable, marking every file as changed"
  find . -path ./.git -prune -o -exec touch -h {} +
  exit 0
fi

# Parent directories too: a test that stats a directory sees its mtime.
changed=0
while IFS= read -r -d '' f; do
  if [ -e "$f" ]; then
    touch -h "$f"
    changed=$((changed + 1))
  fi
  dir=$(dirname "$f")
  if [ -d "$dir" ]; then
    touch -h "$dir"
  fi
done < <(git diff -z --name-only --no-renames "$base" HEAD)
echo "marked $changed files changed since $base"
