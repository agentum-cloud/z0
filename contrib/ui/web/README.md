<!--
Copyright 2026 Agentum Cloud, LLC
SPDX-License-Identifier: Apache-2.0
-->

# `@z0/ui` web package

The browser side of the app UI: a React and Vite app built on shadcn/ui and Tailwind v4, talking to z0 only through `src/sdk`.
Read [CONVENTIONS.md](CONVENTIONS.md) before writing a screen: it says where each concern lives and what the gate refuses.

## Run it

Install once from the lockfile, never with a plain `pnpm install`:

```sh
pnpm install --frozen-lockfile
```

| Command | What it does |
|---|---|
| `pnpm run web` | the whole static gate: tsc, oxlint, ESLint, dependency-cruiser, knip, jscpd, Vitest |
| `pnpm run repro` | builds twice into temporary folders and compares byte for byte |
| `pnpm run licenses` | every production dependency is under an allowed licence |
| `pnpm run build` | production build into `../dist` (what the Go module embeds) |
| `pnpm run test` | Vitest alone |

From the repository root, `bin/check --web` runs the three gate commands above in that order (see `docs/contributing.md`).

## Layers

`src/sdk` (network, hypermedia, drafts, problems) < logic < components < pages. A layer imports itself and the layers before it, and
nothing imports pages. `src/config.ts` reads the page config once. dependency-cruiser enforces the layers (`.dependency-cruiser.cjs`).

## The `z0` ESLint rules

`eslint-rules/` is a small local ESLint plugin with seven rules (no inline style, no `dangerouslySetInnerHTML`, no raw network call
outside the SDK, no colour literal, no web storage, no `Promise<Response>` outside the SDK, a masked field needs a handled `undefined`).
Each rule has a Vitest file of valid and invalid cases next to it; `eslint-rules/fixtures/` holds the type fixtures of the two typed rules.
A new rule is seen failing on a deliberate violation before it is trusted.
