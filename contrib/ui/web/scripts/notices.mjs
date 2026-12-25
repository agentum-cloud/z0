// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// scripts/notices.mjs [<folder>]: writes THIRD-PARTY-NOTICES.txt into the folder of a build (../../dist by default): the name, version and
// licence of each production package of the lockfile (`pnpm licenses list --prod`, from the current folder) and the text of its licence and
// notice files (src/notices.ts). It fails, naming the package, when a package has no licence file: a notice must never be skipped.
// The file is a pure function of the lockfile's packages (no path, no date), sorted by name and version, with LF line ends.
import { execFileSync } from 'node:child_process'
import { writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { NOTICES, noticeOf, noticesOfCopies, textsOf } from '../src/notices.ts'

const out = join(resolve(process.argv[2] ?? fileURLToPath(new URL('../../dist', import.meta.url))), NOTICES)

const fail = (message) => {
  console.error(`scripts/notices.mjs: ${message}`)
  process.exit(1)
}

const byLicense = JSON.parse(execFileSync('pnpm', ['licenses', 'list', '--prod', '--json'], { encoding: 'utf8', maxBuffer: 1 << 26 }))
const packages = Object.values(byLicense)
  .flat()
  .flatMap((p) => p.versions.map((version, i) => ({ name: p.name, version, license: p.license, homepage: p.homepage ?? '', dir: p.paths[i] })))
  .sort((a, b) => (a.name === b.name ? (a.version < b.version ? -1 : 1) : a.name < b.name ? -1 : 1))
if (packages.length === 0) fail('pnpm licenses lists no production package')

let text =
  'THIRD-PARTY NOTICES\n\n' +
  'The web app of the z0 app interface (contrib/ui) ships the code of the packages below, each under its own licence, the text of which follows its\n' +
  'name. This file is written by scripts/notices.mjs from the production dependencies of pnpm-lock.yaml and the parts copied into src.\n\n' +
  noticesOfCopies('src')
for (const { name, version, license, homepage, dir } of packages) {
  const texts = textsOf(dir, license)
  if (texts.length === 0) fail(`${name}@${version} (${license}) has no licence file and no author the standard text could name: add its notice to this script`)
  text += noticeOf({ name: `${name}@${version}`, license, homepage }, texts)
}
writeFileSync(out, text)
