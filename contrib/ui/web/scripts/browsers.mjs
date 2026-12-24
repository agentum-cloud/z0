// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// scripts/browsers.mjs <browser>...: exits 0 when these browsers of the pinned Playwright (chromium, webkit) are installed on this machine, else 1 with the
// command that installs them. `bin/check --web-e2e` asks it before it starts an app.
import { existsSync } from 'node:fs'
import * as playwright from '@playwright/test'

const missing = process.argv.slice(2).filter((name) => !existsSync(playwright[name].executablePath()))
if (missing.length > 0) {
  console.log(`no ${missing.join(' and no ')} here: run pnpm exec playwright install ${missing.join(' ')} in contrib/ui/web`)
  process.exit(1)
}
