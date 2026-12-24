#!/bin/sh
# Copyright 2026 Agentum Cloud, LLC
# SPDX-License-Identifier: Apache-2.0

# scripts/headless.sh: an app outside this workspace installs `@agentum-cloud/z0-sdk` from its archive and runs, with no React and no DOM. Packs the SDK, makes
# a folder of its own, installs the archive from a lockfile, takes the program out of packages/sdk/README.md (each `ts` block and the `tsconfig.json`,
# into the file its first line names), compiles it with the types of Node alone, runs packages/sdk/headless/check.ts and removes the folder. It asks the registry
# for the few packages it installs. Run from contrib/ui/web (pnpm run headless).
set -eu
cd "$(dirname "$0")/.."
sdk=$PWD/packages/sdk
dir=$(mktemp -d "${TMPDIR:-/tmp}/headless.XXXXXX")
trap 'rm -rf "$dir"' EXIT
die() { echo "scripts/headless.sh: $1"; exit 1; }
# tsc and pnpm write their errors on stdout: shown when the command fails, else kept quiet
quiet() { "$@" >"$dir/log" 2>&1 || { cat "$dir/log"; exit 1; }; }

quiet pnpm --filter @agentum-cloud/z0-sdk pack --pack-destination "$dir/vendor"
tarball=$(cd "$dir/vendor" && echo *.tgz)
grep -qxF "pnpm add $(node -p "require('$sdk/package.json').name")" "$sdk/README.md" || die "the README installs another package"
other=$(tar -tzf "$dir/vendor/$tarball" | grep -vE '^package/(LICENSE|README\.md|package\.json|lib/[a-z]+\.(js|d\.ts))$' || true)
[ -z "$other" ] || die "the archive holds more than the built files, the manifest, the README and the licence: $other"
tar -tzf "$dir/vendor/$tarball" | grep -qx package/LICENSE || die "the archive has no licence"
if tar -xzOf "$dir/vendor/$tarball" package/package.json | grep -E 'workspace:|link:|\.\./|src/'; then die "the manifest names a path of this workspace"; fi

awk '/^```(ts|jsonc)$/ { on = 1; next } /^```$/ { on = 0 } on && /^\/\/ [a-z]+\.(ts|json)$/ { file = dir "/" $2 } on { print > file }' dir="$dir" "$sdk/README.md"
cp "$sdk/headless/check.ts" "$sdk/src/__fixtures__/api.d.ts" "$sdk/src/__fixtures__/exchanges.json" "$dir/"
# the same compiler and types of Node as here, and the same settings of the supply chain
version() { node -p "require('./package.json').devDependencies['$1']"; }
cat >"$dir/package.json" <<EOF
{
  "private": true,
  "type": "module",
  "packageManager": "$(node -p "require('./package.json').packageManager")",
  "dependencies": { "@agentum-cloud/z0-sdk": "file:vendor/$tarball" },
  "devDependencies": { "@types/node": "$(version @types/node)", "typescript": "$(version typescript)" }
}
EOF
grep -E '^(minimumReleaseAge|onlyBuiltDependencies|strictDepBuilds|engineStrict):' pnpm-workspace.yaml >"$dir/pnpm-workspace.yaml"

cd "$dir"
quiet pnpm install --lockfile-only --no-frozen-lockfile --prefer-offline
pnpm install --frozen-lockfile --prefer-offline
if find node_modules/.pnpm -maxdepth 1 | grep -E '/(@types\+)?(react|react-dom|jsdom)@'; then die "React or a DOM came with the SDK"; fi
node_modules/.bin/tsc --skipLibCheck false --outDir out
node out/check.js
echo "scripts/headless.sh: $tarball installs, compiles and runs outside the workspace"
