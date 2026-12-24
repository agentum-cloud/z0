#!/bin/sh
# Copyright 2026 Agentum Cloud, LLC
# SPDX-License-Identifier: Apache-2.0

# scripts/repro.sh: the build is reproducible. Builds the app twice into two empty temporary folders and compares them byte for byte. The
# second build runs from a copy of the package in another folder and in another time zone, so that a path or a local time that leaks into
# the output makes the two differ. Exits 1 and names the files that differ when the two builds are not the same. Run from contrib/ui/web
# (pnpm run repro).
set -eu
cd "$(dirname "$0")/.."
# under $TMPDIR by a template (a bare `mktemp -d` ignores it on macOS): the copy that pnpm runs in must be on the volume of node_modules, or
# pnpm looks for its packages in another store
tmp=${TMPDIR:-/tmp}
a=$(mktemp -d "$tmp/repro.XXXXXX") b=$(mktemp -d "$tmp/repro.XXXXXX") c=$(mktemp -d "$tmp/repro.XXXXXX")
trap 'rm -rf "$a" "$b" "$c"' EXIT
here=$PWD
pnpm exec vite build --outDir "$a" --emptyOutDir >/dev/null
node scripts/notices.mjs "$a"
cp -R index.html package.json pnpm-lock.yaml pnpm-workspace.yaml tsconfig.json vite.config.ts src packages "$c/"
# the copy has the installed packages of this folder, and the SDK of the copy: a link to the whole of node_modules would build this folder's
mkdir -p "$c/node_modules/@agentum-cloud"
find "$PWD/node_modules" -mindepth 1 -maxdepth 1 ! -name @agentum-cloud -exec ln -s {} "$c/node_modules/" \;
ln -s ../../packages/sdk "$c/node_modules/@agentum-cloud/z0-sdk"
# pnpm picks its store by the volume of the folder it runs in: the copy's must be the store node_modules was installed from
store=$(sed -n 's/^storeDir: *//p' node_modules/.modules.yaml | tr -d "'\"")
[ "$(cd "$c" && pnpm store path)" = "$store" ] || { echo "scripts/repro.sh: TMPDIR ($tmp) is not on the volume of node_modules: pnpm would look for the packages in another store; set TMPDIR to a folder on that volume"; exit 1; }
# (the copy is not the folder pnpm installed, so its check of the installed dependencies is off here: the first build has run it)
(cd "$c" && TZ=Pacific/Auckland pnpm_config_verify_deps_before_run=false pnpm exec vite build --outDir "$b" --emptyOutDir >/dev/null && node "$here/scripts/notices.mjs" "$b")
[ -n "$(ls -A "$a")" ] || { echo "scripts/repro.sh: the build wrote nothing"; exit 1; }
diff -r "$a" "$b" || { echo "scripts/repro.sh: two builds of the same sources differ"; exit 1; }
diff -r "$a" ../dist || { echo "scripts/repro.sh: the committed contrib/ui/dist is not the build of the sources: run pnpm run build and commit it"; exit 1; }
node scripts/source-hash.mjs --check
# the hash of the sources, tried on a copy: a CRLF checkout hashes the same, a symbolic link is refused, an .env file and the workspace file count
w=$(mktemp -d "$tmp/repro.XXXXXX")
trap 'rm -rf "$a" "$b" "$c" "$w"' EXIT
cp -R index.html package.json pnpm-lock.yaml pnpm-workspace.yaml tsconfig.json vite.config.ts src packages "$w/"
base=$(node scripts/source-hash.mjs --print --root="$w")
[ "$base" = "$(cat ../dist.hash)" ] || { echo "scripts/repro.sh: the hash of a copy of the sources is not dist.hash"; exit 1; }
echo "X=1" >"$w/.env.production"
[ "$(node scripts/source-hash.mjs --print --root="$w")" != "$base" ] || { echo "scripts/repro.sh: an .env.production file does not change the hash"; exit 1; }
rm "$w/.env.production"
echo "# x" >>"$w/pnpm-workspace.yaml"
[ "$(node scripts/source-hash.mjs --print --root="$w")" != "$base" ] || { echo "scripts/repro.sh: pnpm-workspace.yaml does not change the hash"; exit 1; }
cp pnpm-workspace.yaml "$w/"
echo "// x" >>"$w/packages/sdk/src/index.ts"
[ "$(node scripts/source-hash.mjs --print --root="$w")" != "$base" ] || { echo "scripts/repro.sh: a source of packages/sdk does not change the hash"; exit 1; }
cp packages/sdk/src/index.ts "$w/packages/sdk/src/"
find "$w" -type f ! -name '*.woff2' -exec perl -pi -e 's/\n/\r\n/' {} + # (a font is binary: git does not convert it either)
[ "$(node scripts/source-hash.mjs --print --root="$w")" = "$base" ] || { echo "scripts/repro.sh: a CRLF checkout of the sources hashes differently"; exit 1; }
ln -s "$PWD/index.html" "$w/src/link.ts"
if node scripts/source-hash.mjs --print --root="$w" >/dev/null 2>&1; then echo "scripts/repro.sh: a symbolic link under src was hashed"; exit 1; fi
echo "scripts/repro.sh: two builds are identical and are the committed dist ($(find "$a" -type f | wc -l | tr -d ' ') files)"
