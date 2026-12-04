#!/bin/sh
# Refreshes the pnpm-lock.yaml of before/ and after/, produced with
# pnpm 12.21.0. Run by hand: no test and no CI job runs a package manager.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
for state in before after; do
  tmp=$(mktemp -d)
  cp -R "$here/$state/." "$tmp"
  rm -f "$tmp/pnpm-lock.yaml"
  (cd "$tmp" && pnpm install --lockfile-only --ignore-scripts)
  cp "$tmp/pnpm-lock.yaml" "$here/$state/pnpm-lock.yaml"
  rm -rf "$tmp"
done
