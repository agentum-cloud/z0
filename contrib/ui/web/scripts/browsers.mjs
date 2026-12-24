// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// scripts/browsers.mjs: exits 0 when the browsers of the pinned Playwright are installed on this machine, else 1 with the command that installs them.
// `bin/check --web-e2e` asks it before it starts an app.
import { existsSync } from 'node:fs'
import { chromium, webkit } from '@playwright/test'

const missing = [chromium, webkit].filter((browser) => !existsSync(browser.executablePath())).map((browser) => browser.name())
if (missing.length > 0) {
  console.log(`no ${missing.join(' and no ')} here: run pnpm exec playwright install chromium webkit in contrib/ui/web`)
  process.exit(1)
}
