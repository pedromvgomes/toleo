#!/bin/sh
# Refreshes the yarn.lock of before/ and after/, produced with
# yarn 1.22.22. Run by hand: no test and no CI job runs a package manager.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
for state in before after; do
  tmp=$(mktemp -d)
  cp -R "$here/$state/." "$tmp"
  rm -f "$tmp/yarn.lock"
  (cd "$tmp" && yarn install --ignore-scripts)
  cp "$tmp/yarn.lock" "$here/$state/yarn.lock"
  rm -rf "$tmp"
done
