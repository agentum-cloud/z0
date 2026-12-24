// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// scripts/notices.mjs [<folder>]: writes THIRD-PARTY-NOTICES.txt into the folder of a build (../../dist by default): the name, version and
// licence of each production package of the lockfile (`pnpm licenses list --prod`, from the current folder) and the text of its licence and
// notice files, because the minifier drops the notices that sit in the code and the bundle ships that code. The licences allowed (MIT, ISC,
// ...) require the notice in every copy. It fails, naming the package, when a package has no licence file: a notice must never be skipped.
// The file is a pure function of the lockfile's packages (no path, no date), sorted by name and version, with LF line ends.
import { execFileSync } from 'node:child_process'
import { readFileSync, readdirSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const out = join(resolve(process.argv[2] ?? fileURLToPath(new URL('../../dist', import.meta.url))), 'THIRD-PARTY-NOTICES.txt')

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

const isNotice = (name) => /^(licen[cs]e|copying|notice)([.-]|$)/i.test(name)
const lf = (text) => text.replaceAll('\r\n', '\n').trim()

const MIT = `MIT License

Copyright (c) HOLDER

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.`

// withoutFile is the notice of a package that ships no licence file: the standard text of the MIT licence it declares, held by the author its
// package.json names. Any other licence without a file is a failure, never a skipped notice.
const withoutFile = (p) => {
  const pkg = JSON.parse(readFileSync(join(p.dir, 'package.json'), 'utf8'))
  const author = (typeof pkg.author === 'string' ? pkg.author : (pkg.author?.name ?? '')).replace(/\s*[<(].*$/, '').trim()
  if (p.license !== 'MIT' || author === '') fail(`${p.name}@${p.version} (${p.license}) has no licence file and no author the standard text could name: add its notice to this script`)
  return `(The package ships no licence file: this is the standard text of the licence its package.json declares, held by the author it names.)\n\n${MIT.replace('HOLDER', author)}`
}

const rule = (c) => `${c.repeat(80)}\n`
let text =
  'THIRD-PARTY NOTICES\n\n' +
  'The web app of the z0 app interface (contrib/ui) ships the code of the packages below, each under its own licence, the text of which follows its\n' +
  'name. This file is written by scripts/notices.mjs from the production dependencies of pnpm-lock.yaml and the parts copied into src.\n\n'
// What the bundle ships that is a copy in src, not a package of the lockfile: the shadcn parts and the font.
const copies = [
  { name: 'shadcn/ui@new-york-v4', license: 'MIT', homepage: 'https://ui.shadcn.com', file: 'src/components/ui/LICENSE.txt' },
  { name: 'inter@5.3.0', license: 'OFL-1.1', homepage: 'https://rsms.me/inter/', file: 'src/fonts/OFL.txt' },
]
for (const c of copies) text += `${rule('=')}Package: ${c.name}\nLicense: ${c.license}\nHomepage: ${c.homepage}\n${rule('-')}${lf(readFileSync(c.file, 'utf8'))}\n\n`
for (const p of packages) {
  const files = readdirSync(p.dir, { withFileTypes: true })
    .filter((e) => e.isFile() && isNotice(e.name))
    .map((e) => e.name)
    .sort()
  text += `${rule('=')}Package: ${p.name}@${p.version}\nLicense: ${p.license}\n${p.homepage ? `Homepage: ${p.homepage}\n` : ''}`
  if (files.length === 0) text += `${rule('-')}${withoutFile(p)}\n`
  for (const file of files) text += `${rule('-')}${lf(readFileSync(join(p.dir, file), 'utf8'))}\n`
  text += '\n'
}
writeFileSync(out, text)
