// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// scripts/licenses.mjs: reads `pnpm licenses list --prod --json` on stdin and exits 1, naming each package, when one ships under a licence
// that is not on the list (the same list as bin/licenses for Go). Run it as `pnpm run licenses`.
import { readFileSync } from 'node:fs'

const ALLOWED = new Set(['MIT', 'ISC', 'Apache-2.0', 'BSD-2-Clause', 'BSD-3-Clause', '0BSD'])

const byLicense = JSON.parse(readFileSync(0, 'utf8'))
const refused = Object.entries(byLicense)
  .filter(([license]) => !ALLOWED.has(license))
  .flatMap(([license, packages]) => packages.map((p) => `${p.name} ${p.versions.join(',')}: ${license}`))

if (refused.length > 0) {
  console.error(`scripts/licenses.mjs: ${refused.length} production package(s) under a licence off the list:\n  ${refused.join('\n  ')}`)
  process.exit(1)
}
console.log(`scripts/licenses.mjs: ${Object.values(byLicense).flat().length} production packages, all under ${[...ALLOWED].join(', ')}`)
