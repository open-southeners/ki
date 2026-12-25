#!/usr/bin/env bash
# Regenerate testdata/*.json from testdata/*.yaml using real `docker compose config`.
# Needs Docker Compose v2+ (parses only; never talks to the daemon).
# Pass fixture names to regenerate only those.
# The throwaway project dir is replaced by the literal @ROOT@ placeholder, and its
# parent by @ROOT@/.., so tests can substitute any real root at run time.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
[ $# -gt 0 ] || set -- $(cd "$here" && ls *.yaml | sed 's/\.yaml$//')
for name in "$@"; do
  y="$here/$name.yaml"
  work=$(mktemp -d)
  mkdir "$work/proj"
  cp "$y" "$work/proj/compose.yaml"
  touch "$work/proj/app.env"
  work=$(cd "$work" && pwd -P)
  PWD="$work/proj" docker compose -f "$work/proj/compose.yaml" config --format json --no-env-resolution \
    | sed -e "s#$work/proj#@ROOT@#g" -e "s#$work#@ROOT@/..#g" > "$here/$name.json"
  rm -rf "$work"
done
