#!/bin/sh
# Copyright 2026 Agentum Cloud, LLC
# SPDX-License-Identifier: Apache-2.0

# scripts/repro.sh: the build is reproducible. Builds the app twice into two empty temporary folders and compares them byte for byte.
# Exits 1 and names the files that differ when the two builds are not the same. Run from contrib/ui/web (pnpm run repro).
set -eu
cd "$(dirname "$0")/.."
a=$(mktemp -d) b=$(mktemp -d)
trap 'rm -rf "$a" "$b"' EXIT
pnpm exec vite build --outDir "$a" --emptyOutDir >/dev/null
pnpm exec vite build --outDir "$b" --emptyOutDir >/dev/null
[ -n "$(ls -A "$a")" ] || { echo "scripts/repro.sh: the build wrote nothing"; exit 1; }
diff -r "$a" "$b" || { echo "scripts/repro.sh: two builds of the same sources differ"; exit 1; }
echo "scripts/repro.sh: two builds are identical ($(find "$a" -type f | wc -l | tr -d ' ') files)"
