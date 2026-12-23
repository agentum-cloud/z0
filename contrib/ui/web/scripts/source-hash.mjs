// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// scripts/source-hash.mjs: writes ../dist.sums (the SHA-256 of each file of dist, below) and ../dist.hash, the hash of everything the build reads (src, index.html, vite.config.ts, tsconfig.json,
// package.json, the lockfile, pnpm-workspace.yaml, any .env* file, and package.json, tsconfig.json and src of packages/sdk), so that the Go module can tell, with no Node, that the committed `dist/` is
// the build of these sources (contrib/ui/dist_test.go computes the same hash). `pnpm run build` writes it after the build; `--check` only
// compares and exits 1; `--print --root=<web folder>` prints the hash of another folder (scripts/repro.sh tries it on copies).
// The hash is the SHA-256 of one line per file, in the order of the paths: `<path relative to web, with />` NUL `<SHA-256 of the file in
// hex>` newline. A file with no NUL byte is read with its line ends as LF, so a checkout that wrote CRLF hashes the same. A file or folder
// under a src whose name starts with a dot is not read; a symbolic link under a src, or one of the other files, is refused (the Go side
// would read through it and this side would not).
import { createHash } from 'node:crypto'
import { lstatSync, readFileSync, readdirSync, writeFileSync } from 'node:fs'
import { resolve, sep } from 'node:path'
import { fileURLToPath } from 'node:url'

const flag = (name) => process.argv.find((a) => a.startsWith(`--${name}=`))?.slice(name.length + 3)
const root = resolve(flag('root') ?? fileURLToPath(new URL('../', import.meta.url)))
const target = resolve(root, '../dist.hash')

const die = (message) => {
  console.error(`scripts/source-hash.mjs: ${message}`)
  process.exit(1)
}

const files = ['index.html', 'package.json', 'packages/sdk/package.json', 'packages/sdk/tsconfig.json', 'pnpm-lock.yaml', 'pnpm-workspace.yaml', 'tsconfig.json', 'vite.config.ts']
for (const entry of readdirSync(root, { withFileTypes: true })) {
  if (entry.name.startsWith('.env') && !entry.isDirectory()) files.push(entry.name) // vite reads .env, .env.production ... into the build
}
for (const entry of ['src', 'packages/sdk/src'].flatMap((dir) => readdirSync(resolve(root, dir), { recursive: true, withFileTypes: true }))) {
  const path = `${entry.parentPath.slice(root.length + 1).split(sep).join('/')}/${entry.name}`
  if (path.split('/').some((part) => part.startsWith('.'))) continue
  if (entry.isSymbolicLink()) die(`${path} is a symbolic link: the build and the Go test would not read it alike`)
  if (entry.isFile()) files.push(path)
}
files.sort()

const hash = createHash('sha256')
for (const file of files) {
  if (lstatSync(resolve(root, file)).isSymbolicLink()) die(`${file} is a symbolic link: the build and the Go test would not read it alike`)
  let bytes = readFileSync(resolve(root, file))
  if (!bytes.includes(0)) bytes = Buffer.from(bytes.toString('latin1').replaceAll('\r\n', '\n'), 'latin1')
  hash.update(`${file}\0${createHash('sha256').update(bytes).digest('hex')}\n`)
}
const sum = `${hash.digest('hex')}\n`

// dist.sums: the SHA-256 of each file of dist, `<hex>  <path>` newline, in the order of the paths; a name that starts with . or _ is left out, as
// go:embed leaves it out. The Go test hashes the files it embeds and compares, so a dist that was edited by hand, or built from packages that
// are not the lockfile's, fails the Go gate even where nobody ran this script.
const dist = resolve(root, '../dist')
const distSums = () =>
  readdirSync(dist, { recursive: true, withFileTypes: true })
    .filter((e) => e.isFile())
    .map((e) => `${e.parentPath.slice(dist.length + 1).split(sep).join('/')}/${e.name}`.replace(/^\//, ''))
    .filter((path) => !path.split('/').some((part) => part.startsWith('.') || part.startsWith('_')))
    .sort()
    .map((path) => `${createHash('sha256').update(readFileSync(resolve(dist, path))).digest('hex')}  ${path}\n`)
    .join('')
const sumsFile = resolve(root, '../dist.sums')

if (process.argv.includes('--print')) {
  process.stdout.write(sum)
} else if (process.argv.includes('--check')) {
  if (readFileSync(target, 'utf8') !== sum) die('contrib/ui/dist.hash is not the hash of the sources: run pnpm run build and commit dist and dist.hash')
  if (readFileSync(sumsFile, 'utf8') !== distSums()) die('contrib/ui/dist.sums is not the hash of the files of dist: run pnpm run build and commit dist and dist.sums')
} else {
  writeFileSync(target, sum)
  writeFileSync(sumsFile, distSums())
}
