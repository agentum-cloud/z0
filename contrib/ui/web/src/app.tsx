// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useMemo, useState } from 'react'
import { ActionOutcomes } from './components/action-dialog'
import type { MenuConfig, UIConfig } from './config'
import { t } from './i18n'
import { passHeldKeysOver } from './lib/held-keys'
import { passSecondPressOver } from './lib/second-press'
import { MeContext } from './logic/actors'
import { HypermediaContext, markedAs } from './logic/client'
import { PersonContext, dropDraftOfOthers } from './logic/drafts'
import { words } from './logic/fields'
import { onesOf } from './logic/names'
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

/**
 * The root of the app: the router reads the address, the shell draws the frame and the menu, the page of the route fills it. The client of the API
 * is made here, once, from `config.api`; a test gives the `transport` it wants.
 */
export function App({ config, transport }: { config: UIConfig; transport?: Transport | undefined }) {
  const menus = useMemo(() => cleanMenu(config.prefix, config.menus), [config.prefix, config.menus])
  const hm = useMemo(() => {
    const client = createHypermedia(markedAs(config.user.mark, transport ?? createTransport({ baseUrl: config.api })))
    for (const { path, one } of menus.flatMap((menu) => menu.links)) onesOf(client).set(path, one)
    return client
  }, [config.api, config.user.mark, transport, menus])
  const me = useMemo(() => ({ id: config.user.id, lists: new Set(menus.flatMap((menu) => menu.links.map((link) => link.path))) }), [config.user.id, menus])
  const address = useLocation().split('?', 1)[0] ?? ''
  const path = appPath(address, config.prefix)
  const route = path === undefined ? ({ kind: 'missing' } as const) : matchRoute(path, config.pages.map((page) => page.path))
  const [said, setSaid] = useState<Said>()
  const linkOf = (plural: string) => menus.flatMap((menu) => menu.links).find((link) => link.path === `/${plural}`)
  /** What the menu calls a list, else its plural in words. */
  const listTitle = (plural: string): string => linkOf(plural)?.label ?? words(plural)
  const oneOf = (plural: string): string => linkOf(plural)?.one ?? t('form.one')
  const trail = trailOf(route, menus, listTitle, said?.at === address ? said.title : undefined, visitOf(hm).last)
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
                  <RoutePage route={route} config={config} menus={menus} listTitle={listTitle} oneOf={oneOf} />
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

function trailOf(route: Route, menus: readonly MenuConfig[], listTitle: (plural: string) => string, record: string | undefined, last: Visit['last']): Trail {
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
    default:
      return { title: t('page.missing') }
  }
}
