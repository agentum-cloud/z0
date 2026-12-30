// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The page config: one JSON document the Go handler writes into `<script type="application/json" id="z0-ui">`. It is read once at boot
// and checked field by field, so a config the bundle does not understand stops here with the name of the field, not later in a screen.

/**
 * The version of the config this bundle reads; a page with another version is refused. It goes up when a bundle that is published already could not read the
 * config any more, or would read it wrongly; what is only new is optional here until then (`protocol` of config.go).
 */
export const PROTOCOL = 1

export interface GroupConfig {
  label: string
  members: string[]
  /** A form shows it closed. */
  folded?: boolean
}

export interface LinesConfig {
  edge: string
  columns: string[]
}

export interface ResourceConfig {
  /** Its list, which the menu may not have. */
  link: LinkConfig
  columns: string[]
  groups: GroupConfig[]
  lines: LinesConfig[]
  widgets: Record<string, string>
  hidden: boolean
  /** It is not the application's own: it stands with the system's. */
  system: boolean
  /** The tone of the values of an Enum, by the field and the value. */
  tones?: Record<string, Record<string, string>>
  /** What the form of a new record holds at first, by the field. */
  begins?: Record<string, string>
  /** What the application calls the making of one, and what came of it, with {name} where the record is named. */
  create?: CreateConfig
}

export interface CreateConfig {
  button: string
  done: string
}

export interface LinkConfig {
  path: string
  label: string
  /** What one record of the list is called in a sentence: "purchase order"; the empty text for a page, which is no list. */
  one: string
  /** The name of its icon among those of the config. This and the next two are of a link of the menu alone. */
  icon?: string
  /** The label of the entry that opens and has it, among the links of its group; those of one stand one after the other. */
  submenu?: string
  submenuIcon?: string
  /** Of a resource alone: it is of the module that signs people in, so an edge of it to a person makes it no list of people. */
  signIn?: boolean
  /** Of a list of the system alone: the resource it is of. */
  resource?: string
}

export interface MenuConfig {
  group: string
  /** The name of its icon: it is then an entry that opens. With the empty text it is a section under a heading, or, with no label either, links by themselves. */
  icon: string
  /** The group of what is not the application's own (core's, a module's): the shell draws it last and closed. */
  system: boolean
  links: LinkConfig[]
}

export interface UserConfig {
  /** Their id, as the records hold it (`created_by`). */
  id: string
  name: string
  detail?: string
  /** A digest of who it is, which every call sends back (logic/client.ts). */
  mark: string
  /** What the sign-in says they are: `person`, `agent`, `service`, or `unknown` where it does not say. */
  kind?: string
}

/** A page of the application that this person has. Its screen is the component that `start` was given under its path. */
export interface PageConfig {
  path: string
  title: string
}

export interface SlotConfig {
  name: string
  components: string[]
}

export interface ServerConfig {
  resource: string
  issuers: string[]
  mounted: boolean
  webKeys?: boolean
  keySession?: string
  activity?: boolean
  provider?: string
  scopes?: string[]
  scopeDescriptions?: string
}

function server(raw: unknown): ServerConfig {
  const value = object(raw, 'server')
  return {
    resource: text(value['resource'], 'server.resource'),
    issuers: texts(value['issuers'], 'server.issuers'),
    mounted: flag(value['mounted'], 'server.mounted'),
    ...(value['activity'] === undefined ? {} : { activity: flag(value['activity'], 'server.activity') }),
    ...(value['keySession'] === undefined ? {} : { keySession: text(value['keySession'], 'server.keySession') }),
    ...(value['webKeys'] === undefined ? {} : { webKeys: flag(value['webKeys'], 'server.webKeys') }),
    ...(value['provider'] === undefined ? {} : { provider: text(value['provider'], 'server.provider') }),
    ...(value['scopeDescriptions'] === '/_scope_descriptions' ? { scopeDescriptions: '/_scope_descriptions' } : {}),
    ...(value['scopes'] === undefined ? {} : { scopes: texts(value['scopes'], 'server.scopes') }),
  }
}

export interface UIConfig {
  server?: ServerConfig
  version: number
  /** What the application is called. */
  name: string
  /** The release of z0 that runs, as its repository names it: a tag or a commit. */
  release?: string
  /** The person of the session, in words for that person. */
  user: UserConfig
  /** Narrower than this many CSS pixels the menu is a sheet. */
  breakpoint: number
  prefix: string
  api: string
  /** The login of the application: `<login>?return=<a page>` signs in and comes back to that page. */
  login?: string
  /** A path of the application that a form is posted to, to sign out; absent when the application gave none. */
  logout?: string
  /** A path of the application with the person's own account; absent when the application gave none. */
  account?: string
  assets: string[]
  /** The application has no resource of its own. */
  empty: boolean
  /** Those this person may list, by name. */
  resources: Record<string, ResourceConfig>
  /** By name, the lists of the application that have no rule in force, for whoever may write one: they are in the menu, and nobody may open them yet. */
  closed?: Record<string, LinkConfig>
  /** By name, those that have one which does not let this person open them, for whoever may write one. The menu does not have them. */
  shut?: Record<string, LinkConfig>
  menus: MenuConfig[]
  /** The lists of the system that this person may open and that their menu does not have: links lead to them, and names are read from them. */
  lists?: LinkConfig[]
  /** The drawings of the icons the menus name, each the `d` of one path. */
  icons?: Record<string, string>
  pages: PageConfig[]
  /** The address the page was asked for is a page of the application that this person does not have: which, is not said. */
  refused?: boolean
  slots: SlotConfig[]
  labels: Record<string, string>
}

/** The config is not what this bundle reads; `at` names the field, `found` is what the page says there when that is a word or a number. */
export class ConfigError extends Error {
  constructor(
    readonly at: string,
    readonly expected: string,
    readonly found?: string,
  ) {
    super(`the page config is not readable at ${at}: expected ${expected}`)
    this.name = 'ConfigError'
  }
}

/** A map keyed by names the document chose: with no prototype, so `constructor` or `toString` is absent unless the document has it. */
function table<T>(entries: Iterable<readonly [string, T]>): Record<string, T> {
  const map = Object.create(null) as Record<string, T>
  for (const [key, entry] of entries) map[key] = entry
  return map
}

function object(value: unknown, at: string): Record<string, unknown> {
  if (typeof value !== 'object' || value === null || Array.isArray(value)) throw new ConfigError(at, 'an object')
  return table(Object.entries(value))
}

function list<T>(value: unknown, at: string, item: (element: unknown, at: string) => T): T[] {
  if (!Array.isArray(value)) throw new ConfigError(at, 'an array')
  return (value as unknown[]).map((element, i) => item(element, `${at}[${String(i)}]`))
}

function text(value: unknown, at: string): string {
  if (typeof value !== 'string') throw new ConfigError(at, 'a string')
  return value
}

function flag(value: unknown, at: string): boolean {
  if (typeof value !== 'boolean') throw new ConfigError(at, 'a boolean')
  return value
}

/** Slash-separated segments of the characters of a URL path segment (RFC 3986 pchar, no escape), the first `/` leading: no scheme, no host. */
const APP_PATH = /^\/[\w\-.~!$&'()*+,;=:@/]+$/

/**
 * A path of this application, the same text the Go side takes (`cleanPrefix`): it starts with `/`, is not `/`, has no empty segment (so no
 * `//host` and no trailing `/`) and no `.` or `..` segment. The prefix and the address of the sign-out page are such paths, never a scheme
 * or another host (`javascript:`, `//evil`).
 */
export function isAppPath(value: string): boolean {
  return APP_PATH.test(value) && value.slice(1).split('/').every((segment) => segment !== '' && segment !== '.' && segment !== '..')
}

/** A path of the application, or undefined when the config has none. */
function appPath(value: unknown, at: string): string | undefined {
  if (value === undefined || (typeof value === 'string' && isAppPath(value))) return value
  throw new ConfigError(at, 'a path of the application')
}

function texts(value: unknown, at: string): string[] {
  return list(value, at, text)
}

function textMap(value: unknown, at: string): Record<string, string> {
  return table(Object.entries(object(value, at)).map(([key, entry]) => [key, text(entry, `${at}.${key}`)] as const))
}

function group(value: unknown, at: string): GroupConfig {
  const o = object(value, at)
  return { label: text(o['label'], `${at}.label`), members: texts(o['members'], `${at}.members`), ...(o['folded'] === undefined ? {} : { folded: flag(o['folded'], `${at}.folded`) }) }
}

function lines(value: unknown, at: string): LinesConfig {
  const o = object(value, at)
  return { edge: text(o['edge'], `${at}.edge`), columns: texts(o['columns'], `${at}.columns`) }
}

function resource(value: unknown, at: string): ResourceConfig {
  const o = object(value, at)
  return {
    link: link(o['link'], `${at}.link`),
    columns: texts(o['columns'], `${at}.columns`),
    groups: list(o['groups'], `${at}.groups`, group),
    lines: list(o['lines'], `${at}.lines`, lines),
    widgets: textMap(o['widgets'], `${at}.widgets`),
    hidden: flag(o['hidden'], `${at}.hidden`),
    system: flag(o['system'], `${at}.system`),
    ...(o['tones'] === undefined ? {} : { tones: table(Object.entries(object(o['tones'], `${at}.tones`)).map(([name, entry]) => [name, textMap(entry, `${at}.tones.${name}`)] as const)) }),
    ...(o['begins'] === undefined ? {} : { begins: textMap(o['begins'], `${at}.begins`) }),
    ...(o['create'] === undefined ? {} : { create: creation(o['create'], `${at}.create`) }),
  }
}

function creation(value: unknown, at: string): CreateConfig {
  const o = object(value, at)
  return { button: text(o['button'], `${at}.button`), done: text(o['done'], `${at}.done`) }
}

function link(value: unknown, at: string): LinkConfig {
  const o = object(value, at)
  const more = (['icon', 'submenu', 'submenuIcon', 'resource'] as const).flatMap((name) => (o[name] === undefined ? [] : [[name, text(o[name], `${at}.${name}`)] as const]))
  return { path: text(o['path'], `${at}.path`), label: text(o['label'], `${at}.label`), one: text(o['one'], `${at}.one`), ...Object.fromEntries(more), ...(o['signIn'] === undefined ? {} : { signIn: flag(o['signIn'], `${at}.signIn`) }) }
}

const links = (value: unknown, at: string): Record<string, LinkConfig> => table(Object.entries(object(value, at)).map(([name, entry]) => [name, link(entry, `${at}.${name}`)] as const))

/** It is a part of an address of the documents, and nothing else. */
function release(value: unknown): string {
  const name = text(value, 'release')
  if (!/^[\w.-]+$/.test(name)) throw new ConfigError('release', 'a tag or a commit')
  return name
}

/** The commands and the numbers of a path: a drawing is no markup, and names no address. */
const PATH = /^[MmLlHhVvCcSsQqTtAaZz\d\s.,-]*$/

function drawings(value: unknown, at: string): Record<string, string> {
  const all = textMap(value, at)
  for (const [name, d] of Object.entries(all)) if (!PATH.test(d)) throw new ConfigError(`${at}.${name}`, 'a path')
  return all
}

function menu(value: unknown, at: string): MenuConfig {
  const o = object(value, at)
  return { group: text(o['group'], `${at}.group`), icon: text(o['icon'], `${at}.icon`), system: flag(o['system'], `${at}.system`), links: list(o['links'], `${at}.links`, link) }
}

function user(value: unknown, at: string): UserConfig {
  const o = object(value, at)
  const { detail, kind } = o
  return {
    id: text(o['id'], `${at}.id`),
    name: text(o['name'], `${at}.name`),
    ...(detail === undefined ? {} : { detail: text(detail, `${at}.detail`) }),
    mark: text(o['mark'], `${at}.mark`),
    ...(kind === undefined ? {} : { kind: text(kind, `${at}.kind`) }),
  }
}

function width(value: unknown, at: string): number {
  if (typeof value !== 'number' || !(value > 0)) throw new ConfigError(at, 'a width in pixels')
  return value
}

function page(value: unknown, at: string): PageConfig {
  const o = object(value, at)
  const path = appPath(o['path'], `${at}.path`)
  if (path === undefined) throw new ConfigError(`${at}.path`, 'a path of the application')
  return { path, title: text(o['title'], `${at}.title`) }
}

function slot(value: unknown, at: string): SlotConfig {
  const o = object(value, at)
  return { name: text(o['name'], `${at}.name`), components: texts(o['components'], `${at}.components`) }
}

/** Reads and checks the config document; throws a `ConfigError` naming the first field that is not what the bundle reads. */
export function parseConfig(source: string): UIConfig {
  let value: unknown
  try {
    value = JSON.parse(source)
  } catch {
    throw new ConfigError('the document', 'JSON')
  }
  const o = object(value, 'the document')
  const version = o['version']
  if (version !== PROTOCOL) throw new ConfigError('version', String(PROTOCOL), typeof version === 'string' || typeof version === 'number' ? String(version) : undefined)
  const login = appPath(o['login'], 'login')
  const logout = appPath(o['logout'], 'logout')
  const account = appPath(o['account'], 'account')
  const prefix = text(o['prefix'], 'prefix')
  if (!isAppPath(prefix)) throw new ConfigError('prefix', 'a clean path of the application')
  return {
    version,
    name: text(o['name'], 'name'),
    ...(o['server'] === undefined ? {} : { server: server(o['server']) }),
    ...(o['release'] === undefined ? {} : { release: release(o['release']) }),
    user: user(o['user'], 'user'),
    breakpoint: width(o['breakpoint'], 'breakpoint'),
    prefix,
    api: text(o['api'], 'api'),
    ...(login === undefined ? {} : { login }),
    ...(logout === undefined ? {} : { logout }),
    ...(account === undefined ? {} : { account }),
    assets: texts(o['assets'], 'assets'),
    empty: flag(o['empty'], 'empty'),
    resources: table(Object.entries(object(o['resources'], 'resources')).map(([name, entry]) => [name, resource(entry, `resources.${name}`)] as const)),
    ...(o['closed'] === undefined ? {} : { closed: links(o['closed'], 'closed') }),
    ...(o['shut'] === undefined ? {} : { shut: links(o['shut'], 'shut') }),
    menus: list(o['menus'], 'menus', menu),
    ...(o['lists'] === undefined ? {} : { lists: list(o['lists'], 'lists', link) }),
    ...(o['icons'] === undefined ? {} : { icons: drawings(o['icons'], 'icons') }),
    pages: list(o['pages'], 'pages', page),
    ...(o['refused'] === undefined ? {} : { refused: flag(o['refused'], 'refused') }),
    slots: list(o['slots'], 'slots', slot),
    labels: textMap(o['labels'], 'labels'),
  }
}

/** The config the Go handler wrote into the page. */
export function readConfig(doc: Document): UIConfig {
  const element = doc.getElementById('z0-ui')
  if (element === null) throw new ConfigError('the element #z0-ui', 'present')
  return parseConfig(element.textContent)
}
