<!--
Copyright 2026 Agentum Cloud, LLC
SPDX-License-Identifier: Apache-2.0
-->

# `@agentum-cloud/z0-ui` web package

This page is for who changes the package. Who uses it reads [library.md](library.md), its page on npm.

The browser side of the app UI: a React and Vite app built on shadcn/ui and Tailwind v4, talking to z0 only through `@agentum-cloud/z0-sdk`.
That client is a package of its own in [packages/sdk](packages/sdk/README.md), with no React and no DOM, in this folder's pnpm workspace: one
install, one lockfile, and the commands below cover both.
Read [CONVENTIONS.md](CONVENTIONS.md) before writing a screen: it says where each concern lives and what the gate refuses.

## Run it

Install once from the lockfile, never with a plain `pnpm install`:

```sh
pnpm install --frozen-lockfile
```

| Command | What it does |
|---|---|
| `pnpm run web` | the static checks and the tests: tsc, oxlint, ESLint, dependency-cruiser, knip, jscpd, Vitest |
| `pnpm run repro` | builds twice (the second time from a copy of the package in another folder and time zone) and compares byte for byte |
| `pnpm run licenses` | every production dependency is under an allowed licence |
| `pnpm run build` | production build into `../dist` (what the Go module embeds) |
| `pnpm run test` | Vitest alone (`pnpm --filter @agentum-cloud/z0-sdk run test`: the SDK's tests alone) |
| `pnpm run types` | the types of the SDK's test fixtures, from the recorded OpenAPI document |
| `sh scripts/pictures.sh <folder>` | takes a picture of each screen of a real app into the folder: 390, 768 and 1440 pixels, light and dark; with `identity` after the folder, of each page of the sign-in, with `ui-page`, of a page of an application's own |
| `pnpm run consumer` | packs this package and the SDK, installs the archives in an empty folder outside the workspace (from the store, by the lockfile), compiles and builds `examples/ui-page` there, and looks at the build; with `--write` it goes to `examples/ui-page/web/dist`, which git does not keep |
| `pnpm run headless` | packs the SDK, installs the archive in a folder outside the workspace (from the registry) and runs the program of its README there, in Node alone |

From the repository root, `bin/check --web` runs `web`, `repro` and `licenses` in that order (see `docs/contributing.md`). CI runs `headless` beside it.
`bin/check --web-e2e` runs the browser tests of `e2e/` against a real app.

## The package of the interface

An application with pages of its own installs `@agentum-cloud/z0-ui`. `src/index.ts` is its public face, each name a promise, and `src/vite.ts` the preset of its build; `src/main.tsx`, the
entry of the bundle that contrib/ui embeds, starts the same interface with no page. `pnpm pack` runs `scripts/library.mjs`, which writes `lib/`, the folder that is packed: one module, its
declarations, the stylesheet as Tailwind reads it, the font, and a `package.json` with nothing of how it is made. React, Vite and Tailwind are peers, so an application has one of each; the
SDK is a dependency at the exact version, which is that of the z0 release both ship with.

## The SDK's package and its fixtures

`@agentum-cloud/z0-ui` reads the sources of the SDK (`exports` of its `package.json`). The archive holds `lib/`, which `pnpm pack` builds with `tsc` and removes
again. The SDK's version is that of the z0 release it ships with. The code blocks of its README are the program that `pnpm run headless`
compiles and runs, with the assertions of `packages/sdk/headless/check.ts`.

The tests run on documents recorded from a running service, in `packages/sdk/src/__fixtures__`. `Z0_UI_FIXTURES=1` writes them again:

| File | Written by |
|---|---|
| `openapi.json`, `exchanges.json` | the orders example: `go test -run TestTheUIFixtures` in `examples/orders` |
| `members.json`, a resource that declares every member | `go test -run TestTheMembersOfFieldsAndControlsArePinned` in the root module |
| `api.d.ts`, for the tests only: the SDK exports no types of an app | `pnpm run types`, from `openapi.json` |

After the server's schema changes, record them again and run `pnpm run types`. The Go test of the example fails while a document or an exchange
differs from what the app answers, `pnpm run test` fails while `api.d.ts` differs from `openapi.json`, and `members.test.ts` fails when a field or a
control carries a member the SDK does not list.

## The page the Go handler writes

`dist/` is flat and served as `/app-assets/<name>`. On every request the handler writes: the nonce over `__Z0_NONCE__`, the language over
`__Z0_LANG__` in `<html lang>` (from the locale of the request; no language is written in the bundle), the colour mode the person chose over
`__Z0_MODE__` and what the browser is to draw for it over `__Z0_SCHEME__`, the links of the icon, the font and `/app/theme.css` (the stored theme) at the end of the head, and the page config into the
`<script id="z0-ui">` element (`src/config.ts` reads and checks it).

## Layers

`@agentum-cloud/z0-sdk` (network, hypermedia, drafts, problems) < logic < components < views < pages. A layer imports itself and the layers before it, and
nothing imports pages. `src/config.ts` reads the page config once. dependency-cruiser enforces the layers (`.dependency-cruiser.cjs`).

## The `z0` ESLint rules

`eslint-rules/` is a small local ESLint plugin with eight rules (no `<style>` element, no `dangerouslySetInnerHTML`, no raw network call
outside the SDK, no colour literal, no web storage, no `Promise<Response>` outside the SDK, a masked field needs a handled `undefined`,
an `eslint-disable` needs a written reason).
Each rule has a Vitest file of valid and invalid cases next to it; `eslint-rules/fixtures/` holds the type fixtures of the two typed rules.
A new rule is seen failing on a deliberate violation before it is trusted.
