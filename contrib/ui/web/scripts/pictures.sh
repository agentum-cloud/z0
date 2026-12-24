#!/bin/sh
# Copyright 2026 Agentum Cloud, LLC
# SPDX-License-Identifier: Apache-2.0

# scripts/pictures.sh <folder>: takes the pictures of the screens (e2e/pictures.spec.ts), at 390, 768 and 1440 pixels, light and dark, into the folder.
# The app is the one of the browser gate, so it needs the same things: PostgreSQL (docker compose up -d) and the browsers of Playwright
# (docs/contributing.md). A look at them is a person's: nothing compares them.
set -eu
[ $# = 1 ] || { echo "usage: scripts/pictures.sh <folder>"; exit 2; }
mkdir -p "$1"
folder=$(cd "$1" && pwd)
cd "$(dirname "$0")/../../../../examples/orders"
Z0_WEB_E2E=1 Z0_UI_PICTURES="$folder" exec go test -count=1 -timeout 20m -run '^TestTheAppInABrowser$' .
