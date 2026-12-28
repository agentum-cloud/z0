// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { describe, expect, it } from 'vitest'
import golden from '../../testdata/config.golden.json'
import before from '../../testdata/config.v0.7.0.json'
import paths from '../../testdata/paths.json'
import { ConfigError, PROTOCOL, type UIConfig, isAppPath, parseConfig, readConfig } from './config'

// The Go side pins the same file (testdata/config.golden.json): a field that one side adds or drops fails a gate on the other.
const typed = golden satisfies UIConfig
const source = JSON.stringify(typed)

/** The golden config with one change, as the text a page would carry. */
function changed(edit: (config: Record<string, unknown>) => void): string {
  const copy = JSON.parse(source) as Record<string, unknown>
  edit(copy)
  return JSON.stringify(copy)
}

describe('parseConfig', () => {
  it('takes a release for a tag or a commit, for it is put into addresses', () => {
    for (const release of ['v0.9.0', 'v0.10.0-rc.1', '0123456789ab']) expect(parseConfig(changed((c) => { c['release'] = release })).release).toBe(release)
    for (const release of ['', '../evil', 'main/x', 'a b', '"onclick']) expect(() => parseConfig(changed((c) => { c['release'] = release }))).toThrow(ConfigError)
  })

  it('reads the golden document whole', () => {
    expect(parseConfig(source)).toEqual(typed)
    expect(typed.version).toBe(PROTOCOL)
  })

  // An application may build with a release of the package that is not that of its Go module. The number did not go up since v0.7.0, so each reads the other's.
  it('reads the config of v0.7.0, and says nothing that the bundle of v0.7.0 could not read', () => {
    expect(parseConfig(JSON.stringify(before))).toEqual(before)
    /** What `value` lacks of what `was` had, or has as another kind: that bundle reads each member by its name, and passes over the others. */
    const lost = (was: unknown, value: unknown, at: string): string[] => {
      if (Array.isArray(was)) return Array.isArray(value) ? value.flatMap((one, i) => (was.length === 0 ? [] : lost(was[0], one, `${at}[${String(i)}]`))) : [at]
      if (typeof was === 'object' && was !== null) return typeof value === 'object' && value !== null && !Array.isArray(value) ? Object.entries(was).flatMap(([name, one]) => lost(one, (value as Record<string, unknown>)[name], `${at}.${name}`)) : [at]
      return typeof was === typeof value ? [] : [at]
    }
    expect(lost(before, typed, 'config')).toEqual([])
    expect(lost(before, { ...typed, menus: [{ group: 'Money', links: {} }] }, 'config')).toEqual(['config.menus[0].icon', 'config.menus[0].system', 'config.menus[0].links'])
  })

  it('takes a drawing that is a path, and nothing that could be more', () => {
    for (const bad of ['url(https://evil.example/x)', 'M0 0"/><script>', '#a', 'var(--x)', 3]) {
      expect(() => parseConfig(changed((c) => (c['icons'] = { cart: bad }))), String(bad)).toThrow(ConfigError)
    }
  })

  it('refuses a version this bundle does not read', () => {
    expect(() => parseConfig(changed((c) => (c['version'] = PROTOCOL + 1)))).toThrow(new ConfigError('version', '1', '2'))
    expect(() => parseConfig('{}')).toThrow(new ConfigError('version', '1'))
  })

  it('names the field that is wrong', () => {
    const cases: [string, (c: Record<string, unknown>) => void][] = [
      ['prefix', (c) => (c['prefix'] = 3)],
      ['assets[1]', (c) => (c['assets'] = ['/a', 4])],
      ['resources.purchase_order.hidden', (c) => (c['resources'] = { purchase_order: { ...typed.resources.purchase_order, hidden: 'no' } })],
      ['menus', (c) => (c['menus'] = {})],
      ['menus[0].icon', (c) => (c['menus'] = [{ group: '', links: [] }])],
      ['menus[0].system', (c) => (c['menus'] = [{ group: '', icon: '', links: [] }])],
      ['empty', (c) => delete c['empty']],
      ['resources.purchase_order.link.path', (c) => (c['resources'] = { purchase_order: { ...typed.resources.purchase_order, link: {} } })],
      ['menus[0].links[0].one', (c) => (c['menus'] = [{ group: '', icon: '', system: false, links: [{ path: '/orders', label: 'Orders' }] }])],
      ['name', (c) => delete c['name']],
      ['user.id', (c) => (c['user'] = {})],
      ['user.name', (c) => (c['user'] = { id: 'n-ada' })],
      ['user.mark', (c) => (c['user'] = { id: 'n-ada', name: 'Ada' })],
      ['breakpoint', (c) => (c['breakpoint'] = 0)],
      ['pages[0].title', (c) => (c['pages'] = [{ path: '/p' }])],
      ['pages[0].path', (c) => (c['pages'] = [{ path: '//evil.example', title: 't' }])],
      ['resources.purchase_order.groups[0].folded', (c) => (c['resources'] = { purchase_order: { ...typed.resources.purchase_order, groups: [{ label: 'a', members: [], folded: 1 }] } })],
      ['resources.purchase_order.begins.n', (c) => (c['resources'] = { purchase_order: { ...typed.resources.purchase_order, begins: { n: 1 } } })],
      ['labels.Header', (c) => (c['labels'] = { Header: 1 })],
    ]
    for (const [at, edit] of cases) {
      try {
        parseConfig(changed(edit))
        expect.unreachable(`${at} was accepted`)
      } catch (error) {
        if (!(error instanceof ConfigError)) throw error
        expect(error.at).toBe(at)
      }
    }
  })

  it('reads the sign-out path only when it is a path of the application, and does without it', () => {
    expect(parseConfig(source).logout).toBe('/end_session')
    expect('logout' in parseConfig(changed((c) => delete c['logout']))).toBe(false)
    expect(parseConfig(source).account).toBe('/account')
    expect('account' in parseConfig(changed((c) => delete c['account']))).toBe(false)
    expect(() => parseConfig(changed((c) => (c['account'] = 'javascript:alert(1)')))).toThrow(new ConfigError('account', 'a path of the application'))
    expect(parseConfig(source).login).toBe('/login')
    expect('login' in parseConfig(changed((c) => delete c['login']))).toBe(false)
    expect(() => parseConfig(changed((c) => (c['login'] = '//evil.example')))).toThrow(new ConfigError('login', 'a path of the application'))
    for (const bad of ['javascript:alert(1)', '//evil.example/x', 'https://evil.example', '/a b', '/a\\b', '/a"b', 'end_session', '', 3]) {
      expect(() => parseConfig(changed((c) => (c['logout'] = bad))), String(bad)).toThrow(new ConfigError('logout', 'a path of the application'))
    }
  })

  // The Go side reads the same file (ui_internal_test.go): a value one side takes and the other refuses fails a gate.
  it('takes for `prefix` and `logout` the paths Go takes, and refuses the ones Go refuses', () => {
    for (const ok of paths.clean) {
      expect(isAppPath(ok), ok).toBe(true)
      expect(parseConfig(changed((c) => (c['prefix'] = ok))).prefix, ok).toBe(ok)
      expect(parseConfig(changed((c) => (c['logout'] = ok))).logout, ok).toBe(ok)
    }
    for (const bad of paths.refused) {
      const shown = JSON.stringify(bad)
      expect(isAppPath(bad), shown).toBe(false)
      expect(() => parseConfig(changed((c) => (c['prefix'] = bad))), shown).toThrow(new ConfigError('prefix', 'a clean path of the application'))
      expect(() => parseConfig(changed((c) => (c['logout'] = bad))), shown).toThrow(new ConfigError('logout', 'a path of the application'))
    }
  })

  it('refuses text that is not an object', () => {
    for (const bad of ['', 'nope', '[]', 'null', '1']) expect(() => parseConfig(bad), bad).toThrow(ConfigError)
  })

  it('keeps its maps free of Object.prototype: a name the document does not have is absent, one it has is kept', () => {
    const config = parseConfig(
      changed((c) => {
        c['labels'] = JSON.parse('{"constructor":"C","__proto__":"P"}') as unknown
        c['resources'] = JSON.parse(JSON.stringify({ constructor: typed.resources.purchase_order })) as unknown
      }),
    )
    expect(config.labels['constructor']).toBe('C')
    expect(config.labels['__proto__']).toBe('P')
    expect(config.resources['constructor']?.columns).toEqual(typed.resources.purchase_order.columns)
    for (const name of ['toString', 'valueOf', 'hasOwnProperty']) {
      expect(config.labels[name], name).toBeUndefined()
      expect(config.resources[name], name).toBeUndefined()
    }
    const maps = [config.labels, config.resources, ...Object.values(parseConfig(source).resources).map((r) => r.widgets)]
    for (const map of maps) expect(Object.getPrototypeOf(map)).toBeNull()
  })
})

describe('readConfig', () => {
  it('reads the element the handler writes', () => {
    const element = document.createElement('script')
    element.type = 'application/json'
    element.id = 'z0-ui'
    element.textContent = source
    document.body.replaceChildren(element)
    expect(readConfig(document)).toEqual(typed)
  })

  it('refuses a page without it', () => {
    document.body.replaceChildren()
    expect(() => readConfig(document)).toThrow(ConfigError)
  })
})
