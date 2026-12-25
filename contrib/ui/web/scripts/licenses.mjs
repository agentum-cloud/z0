// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// scripts/licenses.mjs: reads `pnpm licenses list --prod --json` on stdin and exits 1, naming each package, when one ships under a licence
// that is not on the list (the same list as bin/licenses for Go). It fails closed: a list that is empty, unreadable or shorter than the
// direct dependencies of package.json is a failure, never a pass. Run it as `pnpm run licenses`.
import { readFileSync } from 'node:fs'

const ALLOWED = new Set(['MIT', 'ISC', 'Apache-2.0', 'BSD-2-Clause', 'BSD-3-Clause', '0BSD'])

function fail(message) {
  console.error(`scripts/licenses.mjs: ${message}`)
  process.exit(1)
}

const isPackage = (p) => typeof p?.name === 'string' && Array.isArray(p.versions)
const direct = Object.keys(JSON.parse(readFileSync(new URL('../package.json', import.meta.url), 'utf8')).dependencies ?? {}).length

let byLicense
try {
  byLicense = JSON.parse(readFileSync(0, 'utf8'))
} catch {
  fail('the list of production packages is not JSON')
}
if (typeof byLicense !== 'object' || byLicense === null || Array.isArray(byLicense)) fail('the list of production packages is not an object by licence')
if (!Object.values(byLicense).every((packages) => Array.isArray(packages) && packages.every(isPackage))) fail('a licence does not hold a list of packages')

const count = Object.values(byLicense).flat().length
if (count < direct) fail(`read ${count} production packages, fewer than the ${direct} direct dependencies: the list is not complete`)

const refused = Object.entries(byLicense)
  .filter(([license]) => !ALLOWED.has(license))
  .flatMap(([license, packages]) => packages.map((p) => `${p.name} ${p.versions.join(',')}: ${license}`))

if (refused.length > 0) fail(`${refused.length} production package(s) under a licence off the list:\n  ${refused.join('\n  ')}`)
console.log(`scripts/licenses.mjs: ${count} production packages, all under ${[...ALLOWED].join(', ')}`)
