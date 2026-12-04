#!/bin/sh
# Refreshes the package-lock.json of before/ and after/, produced with
# npm 11.20.0. Run by hand: no test and no CI job runs a package manager.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
for state in before after; do
  tmp=$(mktemp -d)
  cp -R "$here/$state/." "$tmp"
  rm -f "$tmp/package-lock.json"
  (cd "$tmp" && npm install --package-lock-only --ignore-scripts)
  cp "$tmp/package-lock.json" "$here/$state/package-lock.json"
  rm -rf "$tmp"
done
