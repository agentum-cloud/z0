#!/bin/sh
# Copyright 2026 Agentum Cloud, LLC
# SPDX-License-Identifier: Apache-2.0

# scripts/pictures.sh <folder> [identity | erp | flows]: takes the pictures of the screens (e2e/pictures.spec.ts), at 390, 768 and 1440 pixels, light and dark, into
# the folder; with identity, those of the pages of the sign-in (e2e/sign-in-pictures.spec.ts), at 320, 390 and 1440; with erp, those of the rules and the
# approvals (e2e/rules-pictures.spec.ts), and with flows those of the flows, the runs and the settings of the same app (e2e/flows-pictures.spec.ts).
# The app is the one of the browser gate, so it needs the same things: PostgreSQL (docker compose up -d) and the browsers of Playwright
# (docs/contributing.md). A look at them is a person's: nothing compares them.
set -eu
case "$#:${2:-}" in
1:) app=orders test=TestTheAppInABrowser ;;
2:identity) app=identity test=TestTheSignInInABrowser ;;
2:erp) app=erp test=TestTheRulesInABrowser only=rules-pictures ;;
2:flows) app=erp test=TestTheRulesInABrowser only=flows-pictures ;;
*) echo "usage: scripts/pictures.sh <folder> [identity | erp | flows]"; exit 2 ;;
esac
mkdir -p "$1"
folder=$(cd "$1" && pwd)
cd "$(dirname "$0")/../../../../examples/$app"
Z0_WEB_E2E=${only:-1} Z0_UI_PICTURES="$folder" exec go test -count=1 -timeout 20m -run "^$test\$" .
