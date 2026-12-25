// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// scripts/consumer.mjs [--write]: an application outside this workspace installs `@agentum-cloud/z0-ui` and `@agentum-cloud/z0-sdk` from their archives and builds
// a page of its own. Packs both, looks at what is in them, copies examples/ui-page/web into an empty folder of its own, installs there with pnpm, compiles the
// page in strict TypeScript, builds it with the preset and looks at the build. With --write the build goes to examples/ui-page/web/dist, in the place of what was
// built there before, and beside the placeholder that git keeps: `go run .` there serves it, and the browser gate opens it (TestTheBoardInABrowser).
// It asks no registry: the lockfile of the folder is made of this workspace's, so every other package comes from the store that was filled from it.
import { execFileSync, spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { cpSync, mkdtempSync, readFileSync, readdirSync, realpathSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

const web = fileURLToPath(new URL('../', import.meta.url))
const example = join(web, '../../../examples/ui-page/web')
const dir = realpathSync(mkdtempSync(join(tmpdir(), 'z0-ui-consumer-')))
process.on('exit', () => rmSync(dir, { recursive: true, force: true }))

const die = (message) => {
  console.error(`scripts/consumer.mjs: ${message}`)
  process.exit(1)
}
/** Runs a command and gives what it wrote; its words are shown when it fails. */
const run = (cwd, command, ...args) => {
  try {
    return execFileSync(command, args, { cwd, encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'], maxBuffer: 1 << 26 })
  } catch (error) {
    return die(`${command} ${args.join(' ')}\n${error.stdout}${error.stderr}`)
  }
}
const readJSON = (path) => JSON.parse(readFileSync(path, 'utf8'))
const [sdk, ui] = [readJSON(join(web, 'packages/sdk/package.json')), readJSON(join(web, 'package.json'))]

// 1. the archives, and what is in that of the interface
const pack = ({ name, version }) => {
  run(web, 'pnpm', '--filter', name, 'pack', '--pack-destination', join(dir, 'vendor'))
  return `${name.slice(1).replace('/', '-')}-${version}.tgz`
}
const vendor = { [sdk.name]: pack(sdk), [ui.name]: pack(ui) }
const archive = join(dir, 'vendor', vendor[ui.name])
const files = run(dir, 'tar', '-tzf', archive).trim().split('\n')
const known = /^package\/(LICENSE|README\.md|package\.json|THIRD-PARTY-NOTICES\.txt|(index|vite)\.js|(index|theme|theme\.default)\.css|fonts\/(OFL\.txt|inter-[a-z-]+\.woff2)|([\w-]+\/)*[\w-]+\.d\.ts)$/
const other = files.filter((name) => !known.test(name) || /test|fixture/.test(name))
if (other.length > 0) die(`the archive holds what is no part of the package: ${other.join(', ')}`)
for (const name of ['LICENSE', 'THIRD-PARTY-NOTICES.txt', 'fonts/OFL.txt', 'index.d.ts', 'vite.d.ts']) if (!files.includes(`package/${name}`)) die(`the archive has no ${name}`)
const inside = run(dir, 'tar', '-xzOf', archive)
for (const path of [web, 'workspace:', 'sourceMappingURL', '__fixtures__']) if (inside.includes(path)) die(`the archive holds "${path}"`)
const manifest = JSON.parse(run(dir, 'tar', '-xzOf', archive, 'package/package.json'))
if (manifest.dependencies[sdk.name] !== sdk.version || manifest.dependencies.react !== undefined || manifest.peerDependencies.react === undefined) die('the archive has not the SDK at its exact version and React as a peer')

// 2. the application, in a folder of its own
for (const name of readdirSync(example)) if (!['node_modules', 'dist'].includes(name)) cpSync(join(example, name), join(dir, name), { recursive: true })
const app = readJSON(join(dir, 'package.json'))
if (!files.includes('package/README.md') || !run(dir, 'tar', '-xzOf', archive, 'package/README.md').includes(readFileSync(join(dir, 'vite.config.ts'), 'utf8').trim())) die('the README of the package shows another vite.config.ts than the example has')

// 3. its lockfile: the packages of this workspace's, with the two archives in the place of the workspace
const lock = readFileSync(join(web, 'pnpm-lock.yaml'), 'utf8')
const [, head, importers, packages, snapshots] = /^([\s\S]*?)\nimporters:\n([\s\S]*?)\npackages:\n([\s\S]*?)\nsnapshots:\n([\s\S]*)$/.exec(lock) ?? die('pnpm-lock.yaml has another layout than this script reads')
const [ours, theirs] = importers.split('\n  packages/sdk:\n')
/** The version a package has in this workspace, with the peers it was resolved with. */
const versionOf = (name, of = ours) => {
  const found = new RegExp(`^ {6}'?${name}'?:\\n {8}specifier: .*\\n {8}version: (.*)$`, 'm').exec(of)
  return found === null ? die(`${name} is no package of this workspace`) : found[1]
}
const file = (name) => `file:vendor/${vendor[name]}`
const entry = (name, wanted) => {
  if (name === ui.name) return `      '${name}':\n        specifier: ${file(name)}\n        version: ${file(name)}\n`
  const version = versionOf(name)
  if (version.replace(/\(.*$/, '') !== wanted) die(`examples/ui-page/web/package.json names ${name}@${wanted}, and this workspace has ${version}`)
  return `      '${name}':\n        specifier: ${wanted}\n        version: ${version}\n`
}
const kinds = ['dependencies', 'devDependencies'].map((kind) => `    ${kind}:\n${Object.entries(app[kind]).sort(([a], [b]) => (a < b ? -1 : 1)).map(([name, version]) => entry(name, version)).join('')}`)
const archived = ({ name, version }) => `  '${name}@${file(name)}':\n    resolution: {integrity: sha512-${createHash('sha512').update(readFileSync(join(dir, 'vendor', vendor[name]))).digest('base64')}, tarball: ${file(name)}}\n    version: ${version}\n\n`
const resolved = (name, dependencies) => `  '${name}@${file(name)}':\n    dependencies:\n${Object.entries(dependencies).map(([dependency, version]) => `      '${dependency}': ${version}\n`).join('')}\n`
const needs = Object.keys({ ...manifest.dependencies, ...manifest.peerDependencies }).map((name) => [name, name === sdk.name ? file(name) : versionOf(name)])
const overrides = `overrides:\n${[sdk, ui].map(({ name }) => `  '${name}': ${file(name)}\n`).join('')}`
writeFileSync(
  join(dir, 'pnpm-lock.yaml'),
  `${head}\n${overrides}\nimporters:\n\n  .:\n${kinds.join('')}\npackages:\n\n${archived(sdk)}${archived(ui)}${packages.replace(/^\n+/, '')}\nsnapshots:\n\n${resolved(sdk.name, Object.fromEntries(Object.keys(sdk.dependencies).map((name) => [name, versionOf(name, theirs)])))}${resolved(ui.name, Object.fromEntries(needs))}${snapshots.replace(/^\n+/, '')}`,
)
writeFileSync(join(dir, 'pnpm-workspace.yaml'), `${overrides}onlyBuiltDependencies: []\nstrictDepBuilds: true\n`)

// 4. installed, compiled and built there
const store = /^storeDir: *['"]?(.*?)['"]?$/m.exec(readFileSync(join(web, 'node_modules/.modules.yaml'), 'utf8'))?.[1] ?? die('node_modules has no store: run pnpm install --frozen-lockfile')
run(dir, 'pnpm', 'install', '--frozen-lockfile', '--offline', '--store-dir', store.replace(/\/v\d+$/, ''))
const reacts = readdirSync(join(dir, 'node_modules/.pnpm')).filter((name) => name.startsWith('react@'))
if (reacts.length !== 1) die(`the application has ${reacts.length} copies of React: ${reacts.join(', ')}`)
const bin = (name) => join(dir, 'node_modules/.bin', name)
for (const more of [[], ['--module', 'NodeNext', '--moduleResolution', 'NodeNext']]) run(dir, bin('tsc'), '--skipLibCheck', 'false', '--noUncheckedSideEffectImports', ...more)
const developing = spawnSync(bin('vite'), ['build'], { cwd: dir, encoding: 'utf8', env: { ...process.env, NODE_ENV: 'development' } })
if (developing.status === 0 || !developing.stderr.includes('NODE_ENV=production')) die(`the preset makes a build for development, which holds paths of this disk:\n${developing.stdout}${developing.stderr}`)
run(dir, bin('vite'), 'build')

// 5. what ui.Bundle takes
const [built, kept] = [join(dir, 'dist'), join(example, 'dist')]
const made = readdirSync(built).sort()
for (const name of made) if (readFileSync(join(built, name), 'latin1').includes(dir)) die(`${name} of the build holds the path of the folder it was built in`)
if (Object.values(readJSON(join(built, 'manifest.json'))).filter((one) => one.isEntry).length !== 1) die('the build has not one entry')
const notices = readFileSync(join(built, 'THIRD-PARTY-NOTICES.txt'), 'utf8')
for (const name of ['shadcn/ui', 'inter', sdk.name, ui.name, 'react', 'react-dom', 'radix-ui', 'sonner', 'tailwindcss', 'tw-animate-css']) {
  if (!new RegExp(`^Package: ${name === 'radix-ui' ? '@radix-ui/react-dialog' : name}@`, 'm').test(notices)) die(`the build ships ${name} and not its licence`)
}
if (process.argv.includes('--write')) {
  for (const name of readdirSync(kept)) if (name !== 'README.txt') rmSync(join(kept, name), { recursive: true })
  for (const name of made) cpSync(join(built, name), join(kept, name))
}
console.log(`scripts/consumer.mjs: ${Object.values(vendor).join(' and ')} install, compile and build outside the workspace${process.argv.includes('--write') ? ', and the build is in examples/ui-page/web/dist' : ''}`)
