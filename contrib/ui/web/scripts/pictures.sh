#!/bin/sh
# Copyright 2026 Agentum Cloud, LLC
# SPDX-License-Identifier: Apache-2.0

# scripts/pictures.sh <folder> [identity | erp | flows | menu | ui-page | choose | first | readme]: takes the pictures of the screens (e2e/pictures.spec.ts), at 390, 768 and 1440 pixels, light and dark, into
# the folder; with identity, those of the pages of the sign-in (e2e/sign-in-pictures.spec.ts), at 320, 390 and 1440; with erp, those of the rules and the
# approvals (e2e/rules-pictures.spec.ts), and with flows those of the flows, the runs and the settings of the same app (e2e/flows-pictures.spec.ts), and with menu its menu alone (e2e/menu-pictures.spec.ts); with
# first, those of the first day with what z0 init makes (e2e/first-pictures.spec.ts), at 390 and 1440; with
# choose, those of the first rules of an app, which its owner chooses (e2e/choose-pictures.spec.ts), at 390 and 1440; with
# ui-page, those of a page of an application's own (e2e/board-pictures.spec.ts); with readme, those of docs/screens, which the README and docs/ui.md show, of examples/orders
# (e2e/readme-pictures.spec.ts) and of the board of examples/ui-page, whose page has to be built (pnpm run consumer --write): `sh scripts/pictures.sh ../../../docs/screens readme`
# makes them anew. They are lossless WebP where cwebp is installed, and else PNG.
# The app is the one of the browser gate, so it needs the same things: PostgreSQL (docker compose up -d) and the browsers of Playwright
# (docs/contributing.md). A look at them is a person's: nothing compares them.
set -eu
usage() { echo "usage: scripts/pictures.sh <folder> [identity | erp | flows | menu | ui-page | choose | first | readme]"; exit 2; }
[ $# = 1 ] || [ $# = 2 ] || usage
only=1
case "${2:-}" in
"") app=orders test=TestTheAppInABrowser ;;
identity) app=identity test=TestTheSignInInABrowser ;;
erp) app=erp test=TestTheRulesInABrowser only=rules-pictures ;;
flows) app=erp test=TestTheRulesInABrowser only=flows-pictures ;;
menu) app=erp test=TestTheRulesInABrowser only=menu-pictures ;;
ui-page) app=ui-page test=TestTheBoardInABrowser only='(light|dark)$' ;; # (not the one of the README)
choose) app=../contrib/ui test=TestARuleIsChosenInABrowser ;;
first) app=../cmd/z0 test=TestTheFirstMinutesInABrowser ;;
readme) app=orders test=TestTheExampleInABrowser only=readme: ;;
*) usage ;;
esac
mkdir -p "$1"
folder=$(cd "$1" && pwd)
cd "$(dirname "$0")/../../../../examples"
# take <example> <test>: the pictures of the app that the test starts
take() { (cd "$1" && Z0_WEB_E2E=$only Z0_UI_PICTURES="$folder" go test -count=1 -timeout 20m -run "^$2\$" .); }
take $app $test
[ "${2:-}" = readme ] || exit 0
take ui-page TestTheBoardInABrowser
command -v cwebp >/dev/null || { echo "no cwebp: the pictures stay PNG, and the documents name them .webp"; exit 0; }
for picture in order-alice order-bob rule-asked board; do
	for scheme in light dark; do
		cwebp -quiet -lossless -z 9 "$folder/$picture-$scheme.png" -o "$folder/$picture-$scheme.webp"
		rm "$folder/$picture-$scheme.png"
	done
done
