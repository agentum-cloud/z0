// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The browser gate (`bin/check --web-e2e`, docs/contributing.md). The app is started by a Go test, TestTheAppInABrowser of examples/orders, which gives
// its address in Z0_E2E_URL and runs this: nothing here starts a server.
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { defineConfig, devices } from '@playwright/test'

const screens = /(screens|shell)\.spec\.ts$/

export default defineConfig({
  testDir: 'e2e',
  outputDir: join(tmpdir(), 'z0-ui-e2e'),
  fullyParallel: true,
  forbidOnly: true,
  workers: 4,
  timeout: 60_000,
  expect: { timeout: 10_000 },
  reporter: 'list',
  use: {
    baseURL: process.env['Z0_E2E_URL'] ?? 'https://localhost',
    ignoreHTTPSErrors: true, // the certificate is the one of Go's httptest
    contextOptions: { reducedMotion: 'reduce' }, // the page honours it (index.css), so nothing is measured half way
    locale: 'en-GB',
    timezoneId: 'UTC',
    screenshot: 'only-on-failure',
  },
  projects: [
    { name: 'chromium', testMatch: screens, use: devices['Desktop Chrome'] },
    // (Playwright takes a picture in WebKit with a <style> of its own, which the policy of the page blocks: a second fault, not the page's)
    { name: 'webkit', testMatch: screens, use: { ...devices['Desktop Safari'], screenshot: 'off' } },
    // It changes the theme of the app, which every page reads: after the others.
    { name: 'theme', testMatch: /theme\.spec\.ts$/, dependencies: ['chromium', 'webkit'], use: devices['Desktop Chrome'] },
    { name: 'pictures', testMatch: /pictures\.spec\.ts$/, use: devices['Desktop Chrome'] },
  ],
})
