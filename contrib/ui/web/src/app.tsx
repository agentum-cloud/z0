// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { type ComponentType, useEffect, useMemo, useState } from 'react'
import { ActionOutcomes } from './components/action-dialog'
import type { MenuConfig, UIConfig } from './config'
import { t } from './i18n'
import { passHeldKeysOver } from './lib/held-keys'
import { passSecondPressOver } from './lib/second-press'
import { MeContext } from './logic/actors'
import { HypermediaContext, markedAs } from './logic/client'
import { PersonContext, dropDraftOfOthers } from './logic/drafts'
import { words } from './logic/fields'
import { onesOf, titlesOf } from './logic/names'
import { LoginContext } from './logic/step-up'
import { type Said, TitleContext } from './logic/title'
import { type Visit, visitOf } from './logic/visit'
import { RoutePage } from './pages/route-page'
import { viewsOf } from './registry'
import { PrefixContext, type Route, appPath, matchRoute, onPersonsStep, useLocation } from './router'
import { type Transport, createHypermedia, createTransport } from './sdk'
import type { Trail } from './shell/content'
import { cleanMenu } from './shell/menu'
import { Shell } from './shell/shell'

interface AppProps {
  config: UIConfig
  /** The screens of the application's own pages, by their paths. */
  pages?: Readonly<Record<string, ComponentType>>
  transport?: Transport | undefined
}

const NO_PAGES: Readonly<Record<string, ComponentType>> = {}

/**
 * The root of the app: the router reads the address, the shell draws the frame and the menu, the page of the route fills it. The client of the API
 * is made here, once, from `config.api`; a test gives the `transport` it wants.
 */
export function App({ config, pages = NO_PAGES, transport }: AppProps) {
  const menus = useMemo(() => cleanMenu(config.prefix, config.menus), [config.prefix, config.menus])
  /** The places of the menu that are lists; the others are pages of the application. */
  const lists = useMemo(() => menus.flatMap((menu) => menu.links).filter((link) => link.one !== ''), [menus])
  const hm = useMemo(() => {
    const client = createHypermedia(markedAs(config.user.mark, transport ?? createTransport({ baseUrl: config.api })))
    for (const { path, one, label } of lists) {
      onesOf(client).set(path, one)
      titlesOf(client).set(path, label)
    }
    return client
  }, [config.api, config.user.mark, transport, lists])
  const me = useMemo(() => ({ id: config.user.id, lists: new Set(lists.map((link) => link.path)) }), [config.user.id, lists])
  const address = useLocation().split('?', 1)[0] ?? ''
  const path = appPath(address, config.prefix)
  const [refused] = useState(() => (config.refused === true ? window.location.pathname : undefined))
  const route: Route = path === undefined ? { kind: 'missing' } : address === refused ? { kind: 'refused' } : matchRoute(path, config.pages.map((page) => page.path))
  const [said, setSaid] = useState<Said>()
  const linkOf = (plural: string) => lists.find((link) => link.path === `/${plural}`)
  /** What the menu calls a list, else its plural in words. */
  const listTitle = (plural: string): string => linkOf(plural)?.label ?? words(plural)
  const oneOf = (plural: string): string => linkOf(plural)?.one ?? t('form.one')
  const trail: Trail =
    route.kind === 'page' ? { title: config.pages.find((page) => page.path === route.path)?.title ?? '' } : trailOf(route, menus, listTitle, said?.at === address ? said.title : undefined, visitOf(hm).last)
  useEffect(() => {
    document.title = `${trail.title} · ${config.name}`
  }, [trail.title, config.name])
  useEffect(() => passHeldKeysOver(document), [])
  useEffect(() => passSecondPressOver(document, onPersonsStep), [])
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
                <Shell config={config} menus={menus} path={path ?? ''} place={placeOf(route, menus)} trail={trail}>
                  <RoutePage route={route} config={config} pages={pages} menus={menus} listTitle={listTitle} oneOf={oneOf} />
                  <ActionOutcomes />
                </Shell>
              </MeContext>
            </TitleContext>
          </LoginContext>
        </PersonContext>
      </HypermediaContext>
    </PrefixContext>
  )
}

/** Where the menu shows a record that is under another list than its own (registry.ts). */
function placeOf(route: Route, menus: readonly MenuConfig[]): string | undefined {
  const under = route.kind === 'record' ? viewsOf(route.plural, menus).under : undefined
  return route.kind === 'record' && under !== undefined ? `/${under}/${route.id}` : undefined
}

function trailOf(route: Exclude<Route, { kind: 'page' }>, menus: readonly MenuConfig[], listTitle: (plural: string) => string, record: string | undefined, last: Visit['last']): Trail {
  switch (route.kind) {
    case 'home':
      return { title: t('page.home') }
    case 'list':
      return { title: listTitle(route.plural) }
    case 'record':
    case 'new':
    case 'edit': {
      const { under = route.plural } = viewsOf(route.plural, menus)
      return { title: record ?? t(route.kind === 'new' ? 'form.new-short' : 'record.untitled'), parent: { path: `/${under}`, ...last.get(`/${under}`), title: listTitle(under) } }
    }
    case 'refused':
      return { title: t('page.refused') }
    default:
      return { title: t('page.missing') }
  }
}
