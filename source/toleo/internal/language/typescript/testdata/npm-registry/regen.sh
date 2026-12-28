#!/bin/sh
# Refreshes the package-lock.json of before/ and after/, produced with
# npm 10.9.9. after/ is what npm makes of the lockfile of before/ once the
# manifests moved. Run by hand: no test and no CI job runs a package manager.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d)
for state in before after; do
  cp -R "$here/$state/packages" "$here/$state/package.json" "$tmp"
  (cd "$tmp" && npm install --package-lock-only --ignore-scripts)
  cp "$tmp/package-lock.json" "$here/$state/package-lock.json"
done
rm -rf "$tmp"
