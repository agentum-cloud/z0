// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { type ComponentType, useEffect, useMemo, useState } from 'react'
import { ActionOutcomes } from './components/action-dialog'
import type { UIConfig } from './config'
import { t } from './i18n'
import { passHeldKeysOver } from './lib/held-keys'
import { passSecondPressOver } from './lib/second-press'
import { MeContext } from './logic/actors'
import { HypermediaContext, markedAs } from './logic/client'
import { PersonContext, dropDraftOfOthers } from './logic/drafts'
import { type Facts, FactsContext, closedAt, docsOf } from './logic/facts'
import { words } from './logic/fields'
import { applyMode, readMode, watchDevice } from './logic/mode'
import { namesOf, onesOf, saidOf, titlesOf } from './logic/names'
import { LoginContext } from './logic/step-up'
import { type Said, TitleContext } from './logic/title'
import { type Visit, visitOf } from './logic/visit'
import { RoutePage } from './pages/route-page'
import { viewsOf } from './registry'
import { PrefixContext, type Route, appPath, matchRoute, onPersonsStep, useLocation } from './router'
import { type Transport, createHypermedia, createTransport } from './sdk'
import type { Trail } from './shell/content'
import { cleanMenu, isCurrent } from './shell/menu'
import { Shell } from './shell/shell'

interface AppProps {
  config: UIConfig
  /** The screens of the application's own pages, by their paths. */
  pages?: Readonly<Record<string, ComponentType>>
  transport?: Transport | undefined
}

const NO_PAGES: Readonly<Record<string, ComponentType>> = {}

const linksOf = (links: UIConfig['closed'] = {}) => Object.entries(links).map(([resource, { path, label, signIn }]) => ({ resource, path, label, signIn }))

/**
 * The root of the app: the router reads the address, the shell draws the frame and the menu, the page of the route fills it. The client of the API
 * is made here, once, from `config.api`; a test gives the `transport` it wants.
 */
export function App({ config, pages = NO_PAGES, transport }: AppProps) {
  const menus = useMemo(() => cleanMenu(config.prefix, config.menus), [config.prefix, config.menus])
  const facts = useMemo((): Facts => ({
    name: config.name,
    server: config.server,
    docs: docsOf(config.release),
    unknown: config.user.kind === 'unknown',
    own: Object.entries(config.resources).flatMap(([resource, { system, link }]) => (system ? [] : [{ resource, path: link.path, label: link.label, signIn: link.signIn }])),
    closed: linksOf(config.closed),
    shut: linksOf(config.shut),
    called: new Map([
      ...[...config.menus.flatMap(({ links }) => links), ...(config.lists ?? [])].flatMap((link) => (link.resource === undefined ? [] : [[link.resource, link] as const])),
      ...Object.entries({ ...config.closed, ...config.shut }),
      ...Object.entries(config.resources).map(([resource, { link }]) => [resource, link] as const),
    ]),
  }), [config.name, config.server, config.release, config.user.kind, config.menus, config.lists, config.resources, config.closed, config.shut])
  /** Every list this person may open: those of the menu, whose other places are pages of the application, and those that are left out of it. */
  const lists = useMemo(() => {
    const links = [...menus.flatMap((menu) => menu.links).filter((link) => link.one !== '' && closedAt(facts, link.path) === undefined), ...(config.lists ?? [])]
    return [...links, ...Object.values(config.resources).flatMap(({ link }) => (links.some(({ path }) => path === link.path) ? [] : [link]))]
  }, [menus, facts, config.resources, config.lists])
  const hm = useMemo(() => {
    const client = createHypermedia(markedAs(config.user.mark, transport ?? createTransport({ baseUrl: config.api })))
    namesOf(client).facts = facts
    for (const { path, one, label } of lists) {
      onesOf(client).set(path, one)
      titlesOf(client).set(path, label)
    }
    for (const said of Object.values(config.resources)) saidOf(client).set(said.link.path, said)
    return client
  }, [config.api, config.user.mark, transport, lists, config.resources, facts])
  const me = useMemo(() => ({ id: config.user.id, name: config.user.name, lists: new Set(lists.map((link) => link.path)) }), [config.user.id, config.user.name, lists])
  /** The paths of the lists that are the application's own, in the menu or not (registry.ts). */
  const own = useMemo(() => new Set([...menus.filter(({ system }) => !system).flatMap(({ links }) => links), ...Object.values(config.resources).flatMap(({ system, link }) => (system ? [] : [link]))].map(({ path }) => path)), [menus, config.resources])
  const address = useLocation().split('?', 1)[0] ?? ''
  const path = appPath(address, config.prefix)
  const [refused] = useState(() => (config.refused === true ? window.location.pathname : undefined))
  const route: Route = path === undefined ? { kind: 'missing' } : address === refused ? { kind: 'refused' } : matchRoute(path, config.pages.map((page) => page.path))
  const [said, setSaid] = useState<Said>()
  // A list that is left out of the menu, and its records, stand where the person came from: the lines of a quote under "Quotes".
  const at = placeOf(route, own) ?? path ?? ''
  const entry = menus.flatMap((menu) => menu.links).find((link) => isCurrent(link, at) !== undefined)?.path
  const [from, setFrom] = useState(entry)
  if (entry !== undefined && entry !== from) setFrom(entry)
  const isHidden = 'plural' in route && Object.values(config.resources).some(({ hidden, link }) => hidden && link.path === `/${route.plural}`)
  const place = isHidden && entry === undefined && from !== undefined ? `${from}/` : at
  const linkOf = (plural: string) => [...lists, ...Object.values(config.closed ?? {}), ...Object.values(config.shut ?? {})].find((link) => link.path === `/${plural}`)
  /** What the menu calls a list, else its plural in words. */
  const listTitle = (plural: string): string => linkOf(plural)?.label ?? words(plural)
  const oneOf = (plural: string): string => linkOf(plural)?.one ?? t('form.one')
  const trail: Trail =
    route.kind === 'page' ? { title: config.pages.find((page) => page.path === route.path)?.title ?? '' } : trailOf(route, own, listTitle, said?.at === address ? said.title : undefined, visitOf(hm).last)
  useEffect(() => {
    document.title = `${trail.title} · ${config.name}`
  }, [trail.title, config.name])
  useEffect(() => watchDevice(), [])
  useEffect(() => passHeldKeysOver(document), [])
  useEffect(() => passSecondPressOver(document, onPersonsStep), [])
  useEffect(() => {
    // the colours may have been chosen in another tab meanwhile
    const follow = () => {
      if (document.visibilityState === 'visible') applyMode(readMode())
    }
    document.addEventListener('visibilitychange', follow)
    return () => {
      document.removeEventListener('visibilitychange', follow)
    }
  }, [])
  useEffect(() => {
    dropDraftOfOthers(config.user.mark)
  }, [config.user.mark])

  return (
    <PrefixContext value={config.prefix}>
      <HypermediaContext value={hm}>
        <PersonContext value={config.user.mark}>
          <LoginContext value={config.login}>
            <TitleContext value={setSaid}>
              <MeContext value={me}>
                <FactsContext value={facts}>
                  <Shell config={config} menus={menus} path={path ?? ''} place={place} trail={trail}>
                    <RoutePage route={route} config={config} pages={pages} menus={menus} own={own} listTitle={listTitle} oneOf={oneOf} />
                    <ActionOutcomes />
                  </Shell>
                </FactsContext>
              </MeContext>
            </TitleContext>
          </LoginContext>
        </PersonContext>
      </HypermediaContext>
    </PrefixContext>
  )
}

/** Where the menu shows a record, or the page of a new one, that is under another list than its own (registry.ts). */
function placeOf(route: Route, own: ReadonlySet<string>): string | undefined {
  if (route.kind !== 'record' && route.kind !== 'new') return undefined
  const { under } = viewsOf(route.plural, own)
  return under === undefined ? undefined : `/${under}/${route.kind === 'new' ? 'new' : route.id}`
}

function trailOf(route: Exclude<Route, { kind: 'page' }>, own: ReadonlySet<string>, listTitle: (plural: string) => string, record: string | undefined, last: Visit['last']): Trail {
  switch (route.kind) {
    case 'home':
      return { title: t('page.home') }
    case 'list':
      return { title: listTitle(route.plural) }
    case 'record':
    case 'new':
    case 'edit':
    case 'try': {
      const { under = route.plural } = viewsOf(route.plural, own)
      return { title: record ?? t(route.kind === 'new' ? 'form.new-short' : 'record.untitled'), parent: { path: `/${under}`, ...last.get(`/${under}`), title: listTitle(under) } }
    }
    case 'refused':
      return { title: t('page.refused') }
    default:
      return { title: t('page.missing') }
  }
}
