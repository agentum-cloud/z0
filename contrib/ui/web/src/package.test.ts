// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'

const read = (name: string): string => readFileSync(new URL(`../${name}`, import.meta.url), 'utf8')
const manifest = (name: string) => JSON.parse(read(name)) as { version?: string; dependencies?: Record<string, string>; devDependencies?: Record<string, string> }

// The supply chain (CONVENTIONS.md, Process): what a tool can check about the way packages come in is checked here.
describe('the packages', () => {
  it('are pinned to an exact version, but the SDK, which is the one of this workspace', () => {
    const loose = [manifest('package.json'), manifest('packages/sdk/package.json')]
      .flatMap(({ dependencies, devDependencies }) => [...Object.entries(dependencies ?? {}), ...Object.entries(devDependencies ?? {})])
      .filter(([, version]) => !/^\d+\.\d+\.\d+$/.test(version))
      .map(([name, version]) => `${name}@${version}`)
    expect(loose).toEqual(['@agentum-cloud/z0-sdk@workspace:*'])
  })

  it('has the SDK at the version of the newest release of the CHANGELOG: npm gets it from the tag, and a tag does not move', () => {
    const { version } = manifest('packages/sdk/package.json')
    expect(/^## v(\S+)/m.exec(read('../../../CHANGELOG.md'))?.[1]).toBe(version)
  })

  it('has the interface at the version of the SDK, and React as a peer alone: an application has one', () => {
    const ui = JSON.parse(read('package.json')) as { version?: string; dependencies: object; peerDependencies: object }
    expect(ui.version).toBe(manifest('packages/sdk/package.json').version)
    expect(Object.keys(ui.dependencies)).not.toContain('react')
    expect(Object.keys(ui.peerDependencies)).toEqual(expect.arrayContaining(['react', 'react-dom', 'vite', 'tailwindcss']))
  })

  it('are named by the example at a release that is not behind them: its own build takes the archives, so nothing else would notice', () => {
    const number = (version = '') => version.replace(/^\^/, '').split('.').reduce((sum, part) => sum * 1000 + Number(part), 0)
    const named = manifest('../../../examples/ui-page/web/package.json').dependencies?.['@agentum-cloud/z0-ui']
    expect(named).toMatch(/^\^\d+\.\d+\.\d+$/)
    expect(number(named)).toBeGreaterThanOrEqual(number(manifest('package.json').version))
  })

  it('come in under the pnpm settings of the package: a release age, and no install scripts', () => {
    const settings = read('pnpm-workspace.yaml')
    expect(settings).toMatch(/^minimumReleaseAge: [1-9]\d*$/m)
    expect(settings).toMatch(/^onlyBuiltDependencies: \[\]$/m)
    expect(settings).toMatch(/^strictDepBuilds: true$/m)
    // `pnpm add` writes an exact version; a run first checks the install matches the lockfile; the engine of package.json is enforced.
    expect(settings).toMatch(/^savePrefix: ''$/m)
    expect(settings).toMatch(/^verifyDepsBeforeRun: error$/m)
    expect(settings).toMatch(/^engineStrict: true$/m)
  })
})
