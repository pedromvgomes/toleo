#!/bin/sh
# Refreshes the yarn.lock of before/, after/ and promoted/, produced with
# yarn 4.9.2. Run by hand: no test and no CI job runs a package manager.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
for state in before after promoted; do
  tmp=$(mktemp -d)
  cp -R "$here/$state/." "$tmp"
  rm -f "$tmp/yarn.lock"
  (cd "$tmp" && yarn set version 4.9.2 && yarn install --mode=update-lockfile)
  cp "$tmp/yarn.lock" "$here/$state/yarn.lock"
  rm -rf "$tmp"
done
