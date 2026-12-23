<!--
Copyright 2026 Agentum Cloud, LLC
SPDX-License-Identifier: Apache-2.0
-->

# `@z0/ui` web package

The browser side of the app UI: a React and Vite app built on shadcn/ui and Tailwind v4, talking to z0 only through `@z0/sdk`.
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
| `pnpm run test` | Vitest alone (`pnpm --filter @z0/sdk run test`: the SDK's tests alone) |
| `pnpm run types` | the types of the SDK's test fixtures, from the recorded OpenAPI document |

From the repository root, `bin/check --web` runs `web`, `repro` and `licenses` in that order (see `docs/contributing.md`).

## The page the Go handler writes

`dist/` is flat and served as `/app-assets/<name>`. On every request the handler writes: the nonce over `__Z0_NONCE__`, the language over
`__Z0_LANG__` in `<html lang>` (from the locale of the request; no language is written in the bundle), and the page config into the
`<script id="z0-ui">` element (`src/config.ts` reads and checks it).

## Layers

`@z0/sdk` (network, hypermedia, drafts, problems) < logic < components < pages. A layer imports itself and the layers before it, and
nothing imports pages. `src/config.ts` reads the page config once. dependency-cruiser enforces the layers (`.dependency-cruiser.cjs`).

## The `z0` ESLint rules

`eslint-rules/` is a small local ESLint plugin with eight rules (no inline style, no `dangerouslySetInnerHTML`, no raw network call
outside the SDK, no colour literal, no web storage, no `Promise<Response>` outside the SDK, a masked field needs a handled `undefined`,
an `eslint-disable` needs a written reason).
Each rule has a Vitest file of valid and invalid cases next to it; `eslint-rules/fixtures/` holds the type fixtures of the two typed rules.
A new rule is seen failing on a deliberate violation before it is trusted.
