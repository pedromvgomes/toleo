#!/bin/sh
# Refreshes the yarn.lock of before/ and after/, produced with
# yarn 1.22.22. after/ is what yarn makes of the lockfile of before/ once the
# manifests moved. Run by hand: no test and no CI job runs a package manager.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d)
for state in before after; do
  cp -R "$here/$state/packages" "$here/$state/package.json" "$tmp"
  (cd "$tmp" && yarn install --ignore-scripts)
  cp "$tmp/yarn.lock" "$here/$state/yarn.lock"
done
rm -rf "$tmp"
