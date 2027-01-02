// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The browser gate (`bin/check --web-e2e`, docs/contributing.md). The app is started by a Go test, TestTheAppInABrowser of examples/orders or
// TestTheSignInInABrowser of examples/identity, or one of the others named below, which gives its address in Z0_E2E_URL and runs this: nothing here starts a server.
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { defineConfig, devices } from '@playwright/test'

const screens = /(screens|shell|actions|forms|reach|\/list)\.spec\.ts$/
const rules = /\/(rules|flows|declared|menu)\.spec\.ts$/
const signIn = /(sign-in|account|system)\.spec\.ts$/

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
    // It changes the theme of the app, which every page reads: after the others of its run, which are those of Chromium (each browser has an app of its own).
    { name: 'theme', testMatch: /theme\.spec\.ts$/, dependencies: ['chromium'], use: devices['Desktop Chrome'] },
    { name: 'pictures', testMatch: /\/pictures\.spec\.ts$/, use: devices['Desktop Chrome'] },
    // The example of the README of z0, as it is: TestTheExampleInABrowser of examples/orders.
    { name: 'orders', testMatch: /\/orders\.spec\.ts$/, use: devices['Desktop Chrome'] },
    { name: 'orders-webkit', testMatch: /\/orders\.spec\.ts$/, use: { ...devices['Desktop Safari'], screenshot: 'off' } },
    { name: 'readme-pictures', testMatch: /readme-pictures\.spec\.ts$/, use: devices['Desktop Chrome'] },
    // The sign-in of contrib/identity: another app, TestTheSignInInABrowser of examples/identity. Firefox is run by hand (Z0_WEB_FIREFOX=1).
    { name: 'sign-in', testMatch: signIn, use: devices['Desktop Chrome'] },
    { name: 'sign-in-webkit', testMatch: signIn, use: { ...devices['Desktop Safari'], screenshot: 'off' } },
    { name: 'sign-in-firefox', testMatch: signIn, grep: /the password/, use: devices['Desktop Firefox'] },
    // The rules, the approvals, the flows and the settings, and the menu, the columns and the groups that an application says in Go: TestTheRulesInABrowser of examples/erp.
    { name: 'rules', testMatch: rules, use: devices['Desktop Chrome'] },
    { name: 'rules-webkit', testMatch: rules, use: { ...devices['Desktop Safari'], screenshot: 'off' } },
    { name: 'rules-pictures', testMatch: /(rules|flows|menu)-pictures\.spec\.ts$/, use: devices['Desktop Chrome'] },
    // A page of an application's own: TestTheBoardInABrowser of examples/ui-page.
    { name: 'board', testMatch: /\/board\.spec\.ts$/, use: devices['Desktop Chrome'] },
    { name: 'board-webkit', testMatch: /\/board\.spec\.ts$/, use: { ...devices['Desktop Safari'], screenshot: 'off' } },
    { name: 'board-pictures', testMatch: /board-pictures\.spec\.ts$/, use: devices['Desktop Chrome'] },
    // The first rules of an app, chosen on a page: TestARuleIsChosenInABrowser of contrib/ui.
    { name: 'choose', testMatch: /\/choose\.spec\.ts$/, use: devices['Desktop Chrome'] },
    { name: 'choose-webkit', testMatch: /\/choose\.spec\.ts$/, use: { ...devices['Desktop Safari'], screenshot: 'off' } },
    { name: 'choose-pictures', testMatch: /choose-pictures\.spec\.ts$/, use: devices['Desktop Chrome'] },
    // The lines of a rule and their conditions, changed on its page: TestALineIsChangedInABrowser of contrib/ui.
    { name: 'lines', testMatch: /\/lines\.spec\.ts$/, use: devices['Desktop Chrome'] },
    { name: 'lines-webkit', testMatch: /\/lines\.spec\.ts$/, use: { ...devices['Desktop Safari'], screenshot: 'off' } },
    // A new line made in its cells, and the yes of somebody else, asked for and given: the same test, in a shop of its own.
    { name: 'questions', testMatch: /\/questions\.spec\.ts$/, use: devices['Desktop Chrome'] },
    { name: 'questions-webkit', testMatch: /\/questions\.spec\.ts$/, use: { ...devices['Desktop Safari'], screenshot: 'off' } },
    // What a rule counts and adds up: the same test, in a shop of its own.
    { name: 'counts', testMatch: /\/counts\.spec\.ts$/, use: devices['Desktop Chrome'] },
    { name: 'counts-webkit', testMatch: /\/counts\.spec\.ts$/, use: { ...devices['Desktop Safari'], screenshot: 'off' } },
    { name: 'timed', testMatch: /\/timed\.spec\.ts$/, use: devices['Desktop Chrome'] },
    { name: 'timed-webkit', testMatch: /\/timed\.spec\.ts$/, use: { ...devices['Desktop Safari'], screenshot: 'off' } },
    // What `z0 init` makes, over http://localhost: TestTheFirstMinutesInABrowser of cmd/z0.
    { name: 'first', testMatch: /\/first\.spec\.ts$/, use: devices['Desktop Chrome'] },
    { name: 'first-pictures', testMatch: /first-pictures\.spec\.ts$/, use: { ...devices['Desktop Chrome'], deviceScaleFactor: 2 } },
    // The application of examples/identity after a move to another address: TestThePasskeysAfterAMoveInABrowser. The two names are of no DNS and the browser is
    // told where they are, at the port of https as the names have none; only Chromium can be, and only it has an authenticator to answer with.
    {
      name: 'moved',
      testMatch: /\/moved\.spec\.ts$/,
      use: {
        ...devices['Desktop Chrome'],
        launchOptions: { args: [`--host-resolver-rules=MAP *.test:443 127.0.0.1:${new URL(process.env['Z0_E2E_URL'] ?? 'https://localhost').port}`, '--ignore-certificate-errors'] },
      },
    },
    { name: 'sign-in-pictures', testMatch: /sign-in-pictures\.spec\.ts$/, use: devices['Desktop Chrome'] },
  ],
})
