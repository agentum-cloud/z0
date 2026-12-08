// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// scripts/source-hash.mjs: writes ../dist.hash, the hash of everything the build reads (src, index.html, vite.config.ts, tsconfig.json,
// package.json and the lockfile), so that the Go module can tell, with no Node, that the committed `dist/` is the build of these sources
// (contrib/ui/dist_test.go computes the same hash). `pnpm run build` writes it after the build; `--check` only compares and exits 1.
// The hash is the SHA-256 of one line per file, in the order of the paths: `<path relative to web, with />` NUL `<SHA-256 of the file in
// hex>` newline. A file or folder whose name starts with a dot is not read.
import { createHash } from 'node:crypto'
import { readFileSync, readdirSync, writeFileSync } from 'node:fs'

const root = new URL('../', import.meta.url)
const target = new URL('../../dist.hash', import.meta.url)

const files = ['index.html', 'package.json', 'pnpm-lock.yaml', 'tsconfig.json', 'vite.config.ts']
for (const entry of readdirSync(new URL('src', root), { recursive: true, withFileTypes: true })) {
  const path = `${entry.parentPath.slice(root.pathname.length)}/${entry.name}`
  if (entry.isFile() && !path.split('/').some((part) => part.startsWith('.'))) files.push(path)
}
files.sort()

const hash = createHash('sha256')
for (const file of files) {
  hash.update(`${file}\0${createHash('sha256').update(readFileSync(new URL(file, root))).digest('hex')}\n`)
}
const sum = `${hash.digest('hex')}\n`

if (process.argv.includes('--check')) {
  if (readFileSync(target, 'utf8') !== sum) {
    console.error('scripts/source-hash.mjs: contrib/ui/dist.hash is not the hash of the sources: run pnpm run build and commit dist and dist.hash')
    process.exit(1)
  }
} else {
  writeFileSync(target, sum)
}
